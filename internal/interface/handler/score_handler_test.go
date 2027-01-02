package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kazumadev619-dev/fishing-api/internal/domain"
	"github.com/kazumadev619-dev/fishing-api/internal/domain/entity"
	"github.com/kazumadev619-dev/fishing-api/internal/usecase/score"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

type MockScoreUsecase struct{ mock.Mock }

func (m *MockScoreUsecase) GetScore(ctx context.Context, q score.Query) (*score.Result, error) {
	args := m.Called(ctx, q)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*score.Result), args.Error(1)
}

func serveScores(uc ScoreFetcher, url string) *httptest.ResponseRecorder {
	return serveScoresContext(context.Background(), uc, url)
}

func serveScoresContext(ctx context.Context, uc ScoreFetcher, url string) *httptest.ResponseRecorder {
	gin.SetMode(gin.TestMode)
	sh := NewScoreHandler(uc)
	sh.now = testNow
	r := gin.New()
	RegisterOpenAPI(r, nil, nil, sh, nil, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodGet, url, nil))
	return w
}

func sampleScore() *score.Result {
	name, age := "中潮", "17.8"
	return &score.Result{
		Score: &entity.FishingScore{
			Score: 85, Rank: entity.ScoreRankExcellent,
			Components:     entity.ScoreComponents{Tide: 34.5, Weather: 26, Time: 25},
			Explanation:    "絶好調！",
			BestComponent:  entity.ScoreComponentTide,
			WorstComponent: entity.ScoreComponentTime,
			TideName:       &name, MoonAge: &age,
			CalculatedAt: time.Date(2026, 11, 27, 6, 30, 0, 123_000_000, time.UTC),
		},
		FromCache: true,
	}
}

const scoresURL = "/api/scores?lat=35.6762&lon=139.6503&prefectureCode=13&portCode=2&date=2026-11-27"

func TestScoreHandler_Get_ResponseShape(t *testing.T) {
	m := &MockScoreUsecase{}
	m.On("GetScore", mock.Anything, score.Query{Lat: 35.6762, Lon: 139.6503, PrefectureCode: "13", PortCode: "2", Date: "2026-11-27", Now: testNow()}).
		Return(sampleScore(), nil)

	w := serveScores(m, scoresURL)

	m.AssertExpectations(t)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "private, max-age=1800", w.Header().Get("Cache-Control"))
	assert.Equal(t, "false", w.Header().Get("X-From-Cache"))
	assert.Regexp(t, regexp.MustCompile(`^scores;dur=\d+\.\d$`), w.Header().Get("Server-Timing"))
	assert.JSONEq(t, `{
		"score": {
			"score": 85, "rank": "excellent",
			"components": {"tide": 34.5, "weather": 26, "time": 25},
			"explanation": "絶好調！", "bestComponent": "tide", "worstComponent": "time",
			"tideName": "中潮", "moonAge": "17.8", "calculatedAt": "2026-11-27T06:30:00.123Z"
		},
		"fromCache": true
	}`, w.Body.String())
}

func TestScoreHandler_Get_Headers(t *testing.T) {
	tests := []struct {
		name       string
		query      string
		cacheHit   bool
		wantCC     string
		wantFromXC string
	}{
		{"キャッシュから", "", true, "private, max-age=1800", "true"},
		{"skipCache=true", "&skipCache=true", false, "no-store", "false"},
		{"skipCache=1 は true ではない", "&skipCache=1", false, "private, max-age=1800", "false"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := sampleScore()
			res.CacheHit = tt.cacheHit
			m := &MockScoreUsecase{}
			m.On("GetScore", mock.Anything, mock.MatchedBy(func(q score.Query) bool {
				return q.SkipCache == (tt.query == "&skipCache=true")
			})).Return(res, nil)

			w := serveScores(m, scoresURL+tt.query)

			m.AssertExpectations(t)
			require.Equal(t, http.StatusOK, w.Code)
			assert.Equal(t, tt.wantCC, w.Header().Get("Cache-Control"))
			assert.Equal(t, tt.wantFromXC, w.Header().Get("X-From-Cache"))
		})
	}
}

func TestScoreHandler_Get_OmitsTideNameWhenAbsent(t *testing.T) {
	res := sampleScore()
	res.Score.TideName, res.Score.MoonAge = nil, nil
	m := &MockScoreUsecase{}
	m.On("GetScore", mock.Anything, mock.Anything).Return(res, nil)

	w := serveScores(m, scoresURL)

	m.AssertExpectations(t)
	var body struct {
		Score map[string]any `json:"score"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.NotContains(t, body.Score, "tideName")
	assert.NotContains(t, body.Score, "moonAge")
}

func TestScoreHandler_Get_DefaultsDateToTodayJST(t *testing.T) {
	m := &MockScoreUsecase{}
	m.On("GetScore", mock.Anything, mock.MatchedBy(func(q score.Query) bool { return q.Date == "2026-11-27" })).Return(sampleScore(), nil)

	assert.Equal(t, http.StatusOK, serveScores(m, "/api/scores?lat=35&lon=139&prefectureCode=13&portCode=2").Code)
	assert.Equal(t, http.StatusOK, serveScores(m, "/api/scores?lat=35&lon=139&prefectureCode=13&portCode=2&date=").Code)
	m.AssertExpectations(t)
}

// 評価の順は Next と同じ: 座標 → 港の有無 → それぞれの形 → 日付。
func TestScoreHandler_Get_BadRequest(t *testing.T) {
	tests := []struct {
		name string
		url  string
		want string
	}{
		{"lat の範囲", "/api/scores?lat=999&lon=139&prefectureCode=13&portCode=2", "lat must be between -90 and 90"},
		{"lon の範囲", "/api/scores?lat=35&lon=999&prefectureCode=13&portCode=2", "lon must be between -180 and 180"},
		{"lat が数でない（生成ラッパー）", "/api/scores?lat=abc&lon=139&prefectureCode=13&portCode=2", "invalid lat: strconv.ParseFloat: parsing \"abc\": invalid syntax"},
		{"lat がない", "/api/scores?lon=139&prefectureCode=13&portCode=2", "lat and lon are required"},
		{"prefectureCode がない", "/api/scores?lat=35&lon=139&portCode=2", "Missing required parameters: prefectureCode, portCode"},
		{"portCode がない", "/api/scores?lat=35&lon=139&prefectureCode=13", "Missing required parameters: prefectureCode, portCode"},
		{"prefectureCode の形", "/api/scores?lat=35&lon=139&prefectureCode=abc&portCode=2", "Invalid prefectureCode format"},
		{"portCode の形", "/api/scores?lat=35&lon=139&prefectureCode=13&portCode=a-b", "Invalid portCode format"},
		{"date の形", "/api/scores?lat=35&lon=139&prefectureCode=13&portCode=2&date=2026-02-30", "Invalid date. Use an existing date in YYYY-MM-DD format"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &MockScoreUsecase{}

			w := serveScores(m, tt.url)

			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			var body map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
			assert.Equal(t, tt.want, body["error"])
			assert.NotEmpty(t, w.Header().Get("Server-Timing"), "エラー応答にも付く")
			m.AssertNotCalled(t, "GetScore", mock.Anything, mock.Anything)
			m.AssertExpectations(t)
		})
	}
}

func TestScoreHandler_Get_Errors(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		wantCode int
		wantBody map[string]any
	}{
		{"タイムアウトは 504", &domain.UpstreamError{Kind: domain.UpstreamTimeout, Retryable: true}, http.StatusGatewayTimeout, map[string]any{"code": "TIMEOUT", "retryable": true}},
		{"上流の失敗は 502", &domain.UpstreamError{Kind: domain.UpstreamServerError, StatusCode: 500}, http.StatusBadGateway, map[string]any{"code": "SERVER_ERROR"}},
		{"DB は 503", domain.ErrDBUnavailable, http.StatusServiceUnavailable, map[string]any{"code": "DB_UNAVAILABLE"}},
		{"分類できないものは 500", errors.New("boom"), http.StatusInternalServerError, map[string]any{"error": "Failed to calculate fishing score"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &MockScoreUsecase{}
			m.On("GetScore", mock.Anything, mock.Anything).Return(nil, tt.err)

			w := serveScores(m, scoresURL)

			m.AssertExpectations(t)
			require.Equal(t, tt.wantCode, w.Code, w.Body.String())
			var body map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
			for k, v := range tt.wantBody {
				assert.Equal(t, v, body[k])
			}
			assert.NotEmpty(t, w.Header().Get("Server-Timing"))
		})
	}
}

type hangingWeather struct{ sawDeadline atomic.Bool }

func (h *hangingWeather) GetCurrent(ctx context.Context, _, _ float64, _ string) (*entity.WeatherData, bool, error) {
	_, ok := ctx.Deadline()
	h.sawDeadline.Store(ok)
	<-ctx.Done()
	return nil, false, ctx.Err()
}

type hangingTide struct{}

func (hangingTide) GetTideData(ctx context.Context, _, _, _, _ string) (*entity.TideData, bool, error) {
	<-ctx.Done()
	return nil, false, ctx.Err()
}

type noCache struct{}

func (noCache) Get(context.Context, string) ([]byte, error)              { return nil, nil }
func (noCache) Set(context.Context, string, []byte, time.Duration) error { return nil }

// 要求の期限が切れると、待つ側が 504 を返す。計算には別に10秒の期限が掛かる。ハンドラから usecase、上流の代わりまで通す。
func TestScoreHandler_Get_DeadlineExceededReturns504(t *testing.T) {
	hw := &hangingWeather{}
	uc := score.NewScoreUsecase(hw, hangingTide{}, noCache{})
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond) // 本来の10秒を待たないように、要求の側を短くする
	defer cancel()

	w := serveScoresContext(ctx, uc, "/api/scores?lat=35&lon=139&prefectureCode=13&portCode=2&date=2026-11-27")

	require.Equal(t, http.StatusGatewayTimeout, w.Code, w.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "TIMEOUT", body["code"])
	assert.True(t, hw.sawDeadline.Load())
}

type okWeather struct{}

func (okWeather) GetCurrent(context.Context, float64, float64, string) (*entity.WeatherData, bool, error) {
	return &entity.WeatherData{}, false, nil
}

// 日付・基準時刻・キャッシュの枠は、ハンドラが1回だけ読んだ時刻から決める。usecase まで通して確かめる。
func TestScoreParams_ScoreTimeUsesRequestClock(t *testing.T) {
	tests := []struct{ name, query, want string }{
		{"省略（今日）は、日付を補ったときの時刻", params(), "2026-10-11T14:59:59.999Z"},
		{"今日より後は JST 9:00", params("date", "2026-10-18"), "2026-10-18T00:00:00.000Z"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sh := NewScoreHandler(score.NewScoreUsecase(okWeather{}, &paramsSpy{}, noCache{}))
			sh.now = clockAt(t, "2026-10-11T23:59:59.999+09:00")
			gin.SetMode(gin.TestMode)
			r := gin.New()
			RegisterOpenAPI(r, nil, nil, sh, nil, nil)
			w := httptest.NewRecorder()

			r.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, paramRoutes[1].base+tt.query, nil))

			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), `"calculatedAt":"`+tt.want+`"`)
		})
	}
}
