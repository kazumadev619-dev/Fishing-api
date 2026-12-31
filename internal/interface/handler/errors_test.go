package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/kazumadev619-dev/fishing-api/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace"
)

// エラーの3分類：上流の失敗は 502、上流のタイムアウトは 504、DB の接続の失敗は 503。
// どれでもなければ false を返し、呼び出し側が 500 にする。
func TestRespondClassifiedError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	upstream := func(kind domain.UpstreamErrorKind, status int, retryable bool) error {
		// ハンドラにはユースケースで包まれて届く
		return fmt.Errorf("fetching: %w", &domain.UpstreamError{Kind: kind, StatusCode: status, Retryable: retryable, Err: errors.New("upstream body secret")})
	}
	tests := []struct {
		name       string
		err        error
		wantOK     bool
		wantStatus int
		wantBody   string
	}{
		{
			"タイムアウトは 504", upstream(domain.UpstreamTimeout, 0, true), true, 504,
			`{"error":"通信がタイムアウトしました。インターネット接続を確認して、もう一度お試しください。","code":"TIMEOUT","retryable":true}`,
		},
		{
			"上流の 5xx は 502", upstream(domain.UpstreamServerError, 503, true), true, 502,
			`{"error":"サーバーで問題が発生しました。サポートに連絡してください。","code":"SERVER_ERROR","retryable":true}`,
		},
		{
			"上流の 4xx も 502", upstream(domain.UpstreamClientError, 401, false), true, 502,
			`{"error":"一時的に利用できません。時間をおいて再度お試しください。","code":"CLIENT_ERROR","retryable":false}`,
		},
		{
			"上流の 429 も 502", upstream(domain.UpstreamRateLimited, 429, false), true, 502,
			`{"error":"API の使用制限に達しました。数分後にお試しください。","code":"RATE_LIMITED","retryable":false}`,
		},
		{
			"通信エラーは 502", upstream(domain.UpstreamNetworkError, 0, true), true, 502,
			`{"error":"ネットワーク接続を確認してください。","code":"NETWORK_ERROR","retryable":true}`,
		},
		{
			"DB の接続の失敗は 503", fmt.Errorf("finding: %w", domain.ErrDBUnavailable), true, 503,
			`{"error":"一時的に利用できません。時間をおいて再度お試しください。","code":"DB_UNAVAILABLE"}`,
		},
		{"想定外は扱わない", errors.New("boom"), false, 0, ``},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", nil)

			ok := respondClassifiedError(c, tt.err, nil)

			require.Equal(t, tt.wantOK, ok)
			if !ok {
				assert.False(t, c.Writer.Written())
				return
			}
			assert.Equal(t, tt.wantStatus, w.Code)
			assert.JSONEq(t, tt.wantBody, w.Body.String())
			assert.NotContains(t, w.Body.String(), "secret", "上流の本文を応答に出さない")
		})
	}
}

func TestRespondClassifiedError_ExtraFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", nil)

	respondClassifiedError(c, &domain.UpstreamError{Kind: domain.UpstreamServerError}, gin.H{"success": false})

	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, false, body["success"])
	assert.Equal(t, "SERVER_ERROR", body["code"])
}

// 上流の JSON の形が違うときは、4つのルート（天気は現在と予報）とも分類できない失敗の 500 にする（ADR-014 の4節）。
// 内部の文は応答に出さず、ERROR のログを1行だけ残す。
func TestRoutes_上流の応答の形が違うと500(t *testing.T) {
	invalid := fmt.Errorf("fetching: %w: missing internal-detail", domain.ErrUpstreamInvalidShape)
	tests := []struct {
		name     string
		serve    func(t *testing.T) *httptest.ResponseRecorder
		wantBody string
	}{
		{"天気", func(t *testing.T) *httptest.ResponseRecorder {
			m := &MockWeatherUsecase{}
			m.On("GetCurrent", mock.Anything, 35.0, 139.0, "metric").Return(nil, false, invalid)
			w := serveWeather(m, "/api/weather?lat=35&lon=139")
			m.AssertExpectations(t)
			return w
		}, `{"success":false,"error":"天気データの取得中にエラーが発生しました","code":"INTERNAL_ERROR"}`},
		{"予報", func(t *testing.T) *httptest.ResponseRecorder {
			m := &MockWeatherUsecase{}
			m.On("GetForecast", mock.Anything, 35.0, 139.0, "metric").Return(nil, false, invalid)
			w := serveWeather(m, "/api/weather?lat=35&lon=139&type=forecast")
			m.AssertExpectations(t)
			return w
		}, `{"success":false,"error":"天気データの取得中にエラーが発生しました","code":"INTERNAL_ERROR"}`},
		{"潮汐", func(t *testing.T) *httptest.ResponseRecorder {
			m := &MockTideUsecase{}
			m.On("GetTideData", mock.Anything, "13", "2", "2026-11-27", "week").Return(nil, false, invalid)
			w := serveTide(m, "/api/conditions/tide?prefectureCode=13&portCode=2&date=2026-11-27")
			m.AssertExpectations(t)
			return w
		}, `{"error":"Failed to fetch tide data","status":500}`},
		{"地図", func(t *testing.T) *httptest.ResponseRecorder {
			return serveSearch(t, &stubSearcher{err: invalid}, "?q=tokyo")
		}, `{"error":"Failed to search locations","status":500}`},
		{"点数", func(t *testing.T) *httptest.ResponseRecorder {
			m := &MockScoreUsecase{}
			m.On("GetScore", mock.Anything, mock.Anything).Return(nil, invalid)
			w := serveScores(m, scoresURL)
			m.AssertExpectations(t)
			return w
		}, `{"error":"Failed to calculate fishing score"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logs := &bytes.Buffer{}
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(logs, nil)))
			t.Cleanup(func() { slog.SetDefault(prev) })

			w := tt.serve(t)

			assert.Equal(t, http.StatusInternalServerError, w.Code)
			assert.JSONEq(t, tt.wantBody, w.Body.String())
			assert.Equal(t, 1, strings.Count(logs.String(), `"level":"ERROR"`))
			assert.Contains(t, logs.String(), "internal-detail", "原因はログに残す")
		})
	}
}

// 存在しない港は利用者が直せる失敗なので、422 の problem+json を返し、ログは INFO にする（ADR-014 の①）。
func TestRoutes_存在しない港は422(t *testing.T) {
	unknown := fmt.Errorf("internal-detail: %w", domain.ErrUnknownPort)
	tests := []struct {
		name  string
		serve func(t *testing.T) *httptest.ResponseRecorder
	}{
		{"潮汐", func(t *testing.T) *httptest.ResponseRecorder {
			m := &MockTideUsecase{}
			m.On("GetTideData", mock.Anything, "13", "2", "2026-11-27", "week").Return(nil, false, unknown)
			w := serveTide(m, "/api/conditions/tide?prefectureCode=13&portCode=2&date=2026-11-27")
			m.AssertExpectations(t)
			return w
		}},
		{"点数", func(t *testing.T) *httptest.ResponseRecorder {
			m := &MockScoreUsecase{}
			m.On("GetScore", mock.Anything, mock.Anything).Return(nil, unknown)
			w := serveScores(m, scoresURL)
			m.AssertExpectations(t)
			return w
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logs := &bytes.Buffer{}
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(logs, nil)))
			t.Cleanup(func() { slog.SetDefault(prev) })

			w := tt.serve(t)

			assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
			assert.Equal(t, "application/problem+json", w.Header().Get("Content-Type"))
			var body map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
			instance, _ := body["instance"].(string)
			assert.Regexp(t, `^/errors/[0-9a-f]{32}$`, instance)
			delete(body, "instance")
			assert.Equal(t, map[string]any{
				"type": "/problems/validation", "title": "Validation Failed", "status": float64(422),
				"errors": []any{map[string]any{"parameter": "portCode", "detail": "潮汐のサービスに無い港"}},
			}, body)
			assert.NotContains(t, logs.String(), `"level":"ERROR"`)
			assert.Equal(t, 1, strings.Count(logs.String(), `"level":"INFO"`))
			assert.Contains(t, logs.String(), instance, "番号からログを引ける")
		})
	}
}

// instance は要求の trace_id にする（gin.Context を包んだ ctx を渡すと、無関係な乱数になる）。
func TestRoutes_存在しない港のinstanceはtrace_id(t *testing.T) {
	traceID := trace.TraceID{1, 2, 3}
	ctx := trace.ContextWithSpanContext(t.Context(),
		trace.NewSpanContext(trace.SpanContextConfig{TraceID: traceID, SpanID: trace.SpanID{1}}))
	tide := &MockTideUsecase{}
	tide.On("GetTideData", mock.Anything, "13", "2", "2026-11-27", "week").Return(nil, false, domain.ErrUnknownPort)
	scores := &MockScoreUsecase{}
	scores.On("GetScore", mock.Anything, mock.Anything).Return(nil, domain.ErrUnknownPort)

	for name, w := range map[string]*httptest.ResponseRecorder{
		"潮汐": serveTideContext(ctx, tide, testNow, "/api/conditions/tide?prefectureCode=13&portCode=2&date=2026-11-27"),
		"点数": serveScoresContext(ctx, scores, scoresURL),
	} {
		t.Run(name, func(t *testing.T) {
			assert.Contains(t, w.Body.String(), `"instance":"/errors/`+traceID.String()+`"`)
		})
	}
	tide.AssertExpectations(t)
	scores.AssertExpectations(t)
}
