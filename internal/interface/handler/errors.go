package handler

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kazumadev619-dev/fishing-api/internal/domain"
	"github.com/kazumadev619-dev/fishing-api/internal/interface/openapi"
)

// 利用者向けの固定文言。Next の getErrorMessage（src/lib/apiErrorUtils.ts）と同じ。
var upstreamMessages = map[domain.UpstreamErrorKind]string{
	domain.UpstreamTimeout:      "通信がタイムアウトしました。インターネット接続を確認して、もう一度お試しください。",
	domain.UpstreamRateLimited:  "API の使用制限に達しました。数分後にお試しください。",
	domain.UpstreamServerError:  "サーバーで問題が発生しました。サポートに連絡してください。",
	domain.UpstreamClientError:  "一時的に利用できません。時間をおいて再度お試しください。",
	domain.UpstreamNetworkError: "ネットワーク接続を確認してください。",
}

// classifyError は、上流の失敗と DB の接続の失敗（ADR-014 の分類②と③）を HTTP ステータスと ErrorResponse に分類する。
// 上流の失敗は 502、上流のタイムアウトは 504、上流の回数の上限と DB の接続の失敗は 503、
// 上流に API キーや送り方を断られたときは 500（ADR-014 の4節）。
// 分類できないエラーは ok=false を返す。
func classifyError(ctx context.Context, path string, err error) (status int, resp openapi.ErrorResponse, ok bool) {
	var ue *domain.UpstreamError
	switch {
	case errors.As(err, &ue):
		slog.ErrorContext(ctx, "API request failed",
			"path", path, "errorType", ue.Kind, "statusCode", ue.StatusCode, "retryable", ue.Retryable, "error", err)
		switch ue.Kind {
		case domain.UpstreamTimeout:
			status = http.StatusGatewayTimeout
		case domain.UpstreamRateLimited:
			status = http.StatusServiceUnavailable
		case domain.UpstreamClientError:
			status = http.StatusInternalServerError
		default:
			status = http.StatusBadGateway
		}
		code := openapi.ErrorCode(ue.Kind)
		retryable := ue.Retryable
		return status, openapi.ErrorResponse{
			Error:     upstreamMessages[ue.Kind],
			Code:      &code,
			Retryable: &retryable,
		}, true
	case errors.Is(err, domain.ErrDBUnavailable):
		slog.ErrorContext(ctx, "Database request failed", "path", path, "error", err)
		code := openapi.DBUNAVAILABLE
		return http.StatusServiceUnavailable, openapi.ErrorResponse{
			Error: "一時的に利用できません。時間をおいて再度お試しください。",
			Code:  &code,
		}, true
	}
	return 0, openapi.ErrorResponse{}, false
}

// statusClientClosedRequest は、利用者が取り消した要求の印。HTTP の標準には無い番号で、Nginx などの慣例にならう。
// 相手はもう接続を切っているので、応答としては届かない。api/openapi.yaml にも書かない。
const statusClientClosedRequest = 499

// clientCanceled は、利用者が取り消した要求かを判定し、そうなら INFO で1行だけ残す（ADR-014 の1節）。
// 失敗ではないので、エラーを分類する前に呼び、true なら canceledResponse を返す。
// 要求の ctx とエラーの両方を見る。片方だけだと、取り消しと同時に起きた本来の失敗や、内側だけの取り消しを隠す。
func clientCanceled(ctx context.Context, path string, err error) bool {
	if !errors.Is(ctx.Err(), context.Canceled) || !errors.Is(err, context.Canceled) {
		return false
	}
	slog.InfoContext(ctx, "Request canceled by client", "path", path, "status", statusClientClosedRequest)
	return true
}

// canceledResponse は、取り消した要求の応答。アクセスログとスパンに 499 を残すために書く。本文は無い。
type canceledResponse struct{}

func (canceledResponse) write(w http.ResponseWriter) error {
	w.WriteHeader(statusClientClosedRequest)
	return nil
}

func (r canceledResponse) VisitGetWeatherResponse(w http.ResponseWriter) error { return r.write(w) }

func (r canceledResponse) VisitGetTideResponse(w http.ResponseWriter) error { return r.write(w) }

func (r canceledResponse) VisitGetScoresResponse(w http.ResponseWriter) error { return r.write(w) }

func (r canceledResponse) VisitGetPortsResponse(w http.ResponseWriter) error { return r.write(w) }

func (r canceledResponse) VisitSearchLocationsResponse(w http.ResponseWriter) error {
	return r.write(w)
}

// respondClassifiedError は、classifyError が分類した上流と DB の接続の失敗を応答にする（favorites など OpenAPI 未移行のハンドラ向け）。
// extra は応答に足す項目（weather の success: false など）。分類できないエラーは何も書かずに false を返す。
func respondClassifiedError(c *gin.Context, err error, extra gin.H) bool {
	status, resp, ok := classifyError(c.Request.Context(), c.FullPath(), err)
	if !ok {
		return false
	}
	if len(extra) == 0 || status == http.StatusServiceUnavailable {
		c.JSON(status, resp)
		return true
	}
	body := gin.H{"error": resp.Error}
	maps.Copy(body, extra)
	if resp.Code != nil {
		body["code"] = *resp.Code
	}
	if resp.Retryable != nil {
		body["retryable"] = *resp.Retryable
	}
	c.JSON(status, body)
	return true
}

// isoTime は JavaScript の Date#toJSON と同じ形（UTC、ミリ秒まで）にする。
func isoTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z07:00")
}
