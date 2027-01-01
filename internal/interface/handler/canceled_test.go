package handler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kazumadev619-dev/fishing-api/internal/domain"
	"github.com/kazumadev619-dev/fishing-api/internal/domain/entity"
	"github.com/kazumadev619-dev/fishing-api/internal/usecase/score"
	"github.com/stretchr/testify/assert"
)

// captureLogs は slog の既定の出力先を、テストの間だけバッファにする。
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	logs := &bytes.Buffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return logs
}

// 要求の ctx とエラーの両方が取り消しのときだけ、分類から外す。全ルートの 499 は cmd/server のテストで確かめる。
func TestClientCanceled(t *testing.T) {
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	expired, cancelExpired := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancelExpired()
	ctxs := map[string]context.Context{"live": t.Context(), "canceled": canceled, "expired": expired}
	upstream := &domain.UpstreamError{Kind: domain.UpstreamServerError, StatusCode: 500, Err: errors.New("boom")}

	for _, tt := range []struct {
		name string
		ctx  string
		err  error
		want bool
	}{
		{"両方が取り消し", "canceled", context.Canceled, true},
		{"包まれた取り消し", "canceled", fmt.Errorf("fetching: %w", fmt.Errorf("upstream: %w", context.Canceled)), true},
		{"DB に繋ぐ途中の取り消し", "canceled", fmt.Errorf("%w: %w", domain.ErrDBUnavailable, context.Canceled), true},
		{"要求は生きていて、内側だけが取り消された", "live", context.Canceled, false},
		{"取り消しと同時に、外部サービスが失敗していた", "canceled", upstream, false},
		{"全体の時間切れ", "expired", &domain.UpstreamError{Kind: domain.UpstreamTimeout, Err: context.DeadlineExceeded}, false},
		{"時間切れのあとの、内側の取り消し", "expired", context.Canceled, false},
		{"取り消したが、間に合って成功した", "canceled", nil, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			logs := captureLogs(t)

			assert.Equal(t, tt.want, clientCanceled(ctxs[tt.ctx], "/api/ports", tt.err))

			if tt.want {
				assert.Equal(t, 1, strings.Count(logs.String(), "\n"), "ログは1行だけ")
			} else {
				assert.Empty(t, logs.String())
			}
		})
	}
}

// slowSource は、天気と潮汐の代わり。1秒かけて、err か成功を返す。
type slowSource struct{ err error }

func (s slowSource) GetCurrent(context.Context, float64, float64, string) (*entity.WeatherData, bool, error) {
	time.Sleep(time.Second)
	return &entity.WeatherData{}, false, s.err
}

func (s slowSource) GetTideData(context.Context, string, string, string, string) (*entity.TideData, bool, error) {
	time.Sleep(time.Second)
	return &entity.TideData{}, false, nil
}

// 点数は、同じ条件の要求が1つの計算を分け合う。取り消した要求だけを外し、残りの要求の結果と失敗の記録は変えない。
func TestScores_相乗りの片方だけを取り消す(t *testing.T) {
	for _, tt := range []struct {
		name       string
		weatherErr error
		wantStatus int
		wantErrors int // ERROR のログの行数
	}{
		{"計算は成功", nil, http.StatusOK, 0},
		{"計算は失敗", &domain.UpstreamError{Kind: domain.UpstreamServerError, StatusCode: 500}, http.StatusBadGateway, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			logs := captureLogs(t)
			synctest.Test(t, func(t *testing.T) {
				uc := score.NewScoreUsecase(slowSource{tt.weatherErr}, slowSource{}, noCache{})
				first, cancel := context.WithCancel(t.Context())
				defer cancel()

				var canceled, other *httptest.ResponseRecorder
				var wg sync.WaitGroup
				wg.Go(func() { canceled = serveScoresContext(first, uc, scoresURL) })
				synctest.Wait()
				wg.Go(func() { other = serveScoresContext(t.Context(), uc, scoresURL) })
				synctest.Wait()
				cancel()
				wg.Wait()

				assert.Equal(t, statusClientClosedRequest, canceled.Code)
				assert.Empty(t, canceled.Body.String())
				assert.Equal(t, tt.wantStatus, other.Code)
			})
			assert.Equal(t, 1, strings.Count(logs.String(), `"level":"INFO"`))
			assert.Equal(t, tt.wantErrors, strings.Count(logs.String(), `"level":"ERROR"`))
		})
	}
}
