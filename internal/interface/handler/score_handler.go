package handler

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kazumadev619-dev/fishing-api/internal/interface/openapi"
	"github.com/kazumadev619-dev/fishing-api/internal/usecase/score"
	"github.com/kazumadev619-dev/fishing-api/pkg/validator"
)

type ScoreFetcher interface {
	GetScore(ctx context.Context, q score.Query) (*score.Result, error)
}

type ScoreHandler struct {
	usecase       ScoreFetcher
	apiConfigured bool // OpenWeatherMap のキーが設定されているか
}

func NewScoreHandler(uc ScoreFetcher, apiConfigured bool) *ScoreHandler {
	return &ScoreHandler{usecase: uc, apiConfigured: apiConfigured}
}

func scoresBadRequest(msg string) openapi.GetScores400JSONResponse {
	return openapi.GetScores400JSONResponse{ErrorJSONResponse: openapi.ErrorJSONResponse{Error: msg}}
}

func notConfiguredScores(ctx context.Context) openapi.GetScores503JSONResponse {
	slog.ErrorContext(ctx, "OPENWEATHER_API_KEY is not configured")
	code := openapi.APINOTCONFIGURED
	status := http.StatusServiceUnavailable
	return openapi.GetScores503JSONResponse{Error: "Weather API is not configured", Code: &code, Status: &status}
}

// scoresDate は date の既定値（JST の今日）を入れる。空は省略と同じ（Next の get('date') || 今日）。
func scoresDate(date string) string {
	if date == "" {
		return time.Now().In(jst).Format("2006-01-02")
	}
	return date
}

// scoresQueryError は prefectureCode・portCode・date を、Next と同じ順と文言で確かめる。正しければ空文字。
func scoresQueryError(prefCode, portCode, date string) string {
	switch {
	case prefCode == "" || portCode == "":
		return "Missing required parameters: prefectureCode, portCode"
	case !prefCodeRegex.MatchString(prefCode):
		return "Invalid prefectureCode format"
	case !portCodeRegex.MatchString(portCode):
		return "Invalid portCode format"
	case !isValidDate(date):
		return "Invalid date. Use an existing date in YYYY-MM-DD format"
	}
	return ""
}

func (h *ScoreHandler) GetScores(ctx context.Context, req openapi.GetScoresRequestObject) (openapi.GetScoresResponseObject, error) {
	reqCtx, path := requestContext(ctx)

	// Next と同じく、クエリの検証より前に確かめる。
	if !h.apiConfigured {
		return notConfiguredScores(reqCtx), nil
	}

	p := req.Params
	if err := validator.ValidateCoordinates(p.Lat, p.Lon); err != nil {
		return scoresBadRequest(err.Error()), nil
	}
	date := ""
	if p.Date != nil {
		date = *p.Date
	}
	date = scoresDate(date)
	if msg := scoresQueryError(p.PrefectureCode, p.PortCode, date); msg != "" {
		return scoresBadRequest(msg), nil
	}
	skipCache := p.SkipCache != nil && *p.SkipCache == "true"

	res, err := h.usecase.GetScore(reqCtx, score.Query{
		Lat: p.Lat, Lon: p.Lon, PrefectureCode: p.PrefectureCode, PortCode: p.PortCode, Date: date, SkipCache: skipCache,
	})
	if err != nil {
		return h.handleError(reqCtx, path, err), nil
	}

	// private にする。認証が要るルートなので、共有キャッシュに保存させない（Next と同じ）。
	headers := openapi.GetScores200ResponseHeaders{CacheControl: "private, max-age=1800", XFromCache: boolString(res.CacheHit)}
	if skipCache {
		headers.CacheControl = "no-store"
	}
	return openapi.GetScores200JSONResponse{
		Body:    openapi.ScoringResponse{Score: toFishingScore(res), FromCache: res.FromCache},
		Headers: headers,
	}, nil
}

func (h *ScoreHandler) handleError(ctx context.Context, path string, err error) openapi.GetScoresResponseObject {
	if status, resp, ok := classifyError(ctx, path, err); ok {
		switch status {
		case http.StatusServiceUnavailable:
			return openapi.GetScores503JSONResponse(resp)
		case http.StatusGatewayTimeout:
			return openapi.GetScores504JSONResponse(resp)
		default:
			return openapi.GetScores502JSONResponse(resp)
		}
	}
	slog.ErrorContext(ctx, "Scores API error", "error", err)
	return openapi.GetScores500JSONResponse{Error: "Failed to calculate fishing score"}
}

func boolString(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func toFishingScore(r *score.Result) openapi.FishingScore {
	s := r.Score
	return openapi.FishingScore{
		Score:          s.Score,
		Rank:           openapi.FishingScoreRank(s.Rank),
		Components:     openapi.ScoreComponents{Tide: s.Components.Tide, Weather: s.Components.Weather, Time: s.Components.Time},
		Explanation:    s.Explanation,
		BestComponent:  openapi.ScoreComponentName(s.BestComponent),
		WorstComponent: openapi.ScoreComponentName(s.WorstComponent),
		TideName:       s.TideName,
		MoonAge:        s.MoonAge,
		CalculatedAt:   isoTime(s.CalculatedAt),
	}
}

// Server-Timing を付けるパスと、その名前（Next の withServerTiming と同じ）。
var serverTimingNames = map[string]string{"/api/scores": "scores", "/api/locations/search": "locations-search"}

// serverTiming は応答に Server-Timing（名前;dur=ミリ秒）を足す。
// ヘッダーは本文より前に書く必要があるので、WriteHeader の直前に足す。
func serverTiming(c *gin.Context) {
	name, ok := serverTimingNames[c.FullPath()]
	if !ok {
		return
	}
	c.Writer = &timingWriter{ResponseWriter: c.Writer, name: name, start: time.Now()}
}

type timingWriter struct {
	gin.ResponseWriter
	name  string
	start time.Time
}

// gin の WriteHeader はステータスを覚えるだけで、書き出しは WriteHeaderNow が行う。
func (w *timingWriter) WriteHeaderNow() {
	if !w.Written() {
		ms := strconv.FormatFloat(float64(time.Since(w.start))/float64(time.Millisecond), 'f', 1, 64)
		w.Header().Add("Server-Timing", w.name+";dur="+ms)
	}
	w.ResponseWriter.WriteHeaderNow()
}

func (w *timingWriter) Write(b []byte) (int, error) {
	w.WriteHeaderNow()
	return w.ResponseWriter.Write(b) //nolint:wrapcheck // ResponseWriter の委譲
}

func (w *timingWriter) WriteString(s string) (int, error) {
	w.WriteHeaderNow()
	return w.ResponseWriter.WriteString(s) //nolint:wrapcheck // ResponseWriter の委譲
}
