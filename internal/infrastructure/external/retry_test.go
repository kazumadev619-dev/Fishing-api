package external

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kazumadev619-dev/fishing-api/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 上流のステータスごとに、エラーの種別・リトライの有無・呼ばれた回数を確かめる。
// やり直すのは 500・502・503・504。408・429・501・505 とほかの 4xx は対象外（ADR-014 の5節）。
func TestGetJSON_StatusClassification(t *testing.T) {
	tests := []struct {
		status        int
		wantKind      domain.UpstreamErrorKind
		wantRetryable bool
		wantCalls     int32
	}{
		{http.StatusRequestTimeout, domain.UpstreamServerError, false, 1},
		{http.StatusInternalServerError, domain.UpstreamServerError, true, 3},
		{http.StatusBadGateway, domain.UpstreamServerError, true, 3},
		{http.StatusServiceUnavailable, domain.UpstreamServerError, true, 3},
		{http.StatusGatewayTimeout, domain.UpstreamServerError, true, 3},
		{http.StatusTooManyRequests, domain.UpstreamRateLimited, false, 1},
		{http.StatusNotImplemented, domain.UpstreamServerError, false, 1},
		{http.StatusHTTPVersionNotSupported, domain.UpstreamServerError, false, 1},
		{http.StatusNotFound, domain.UpstreamClientError, false, 1},
		{http.StatusUnauthorized, domain.UpstreamClientError, false, 1},
		{http.StatusBadRequest, domain.UpstreamClientError, false, 1},
		{http.StatusFound, domain.UpstreamClientError, false, 1}, // Location が無く、転送されずに返ったもの
	}
	for _, tt := range tests {
		t.Run(http.StatusText(tt.status), func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.WriteHeader(tt.status)
			}))
			defer srv.Close()

			var out map[string]any
			err := fastFetcher(srv.Client()).getJSON(t.Context(), srv.URL, &out)

			var ue *domain.UpstreamError
			require.ErrorAs(t, err, &ue)
			assert.Equal(t, tt.wantKind, ue.Kind)
			assert.Equal(t, tt.status, ue.StatusCode)
			assert.Equal(t, tt.wantRetryable, ue.Retryable)
			assert.Equal(t, tt.wantCalls, calls.Load())
		})
	}
}

func TestGetJSON_SucceedsAfterRetry(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	var out struct{ OK bool }
	require.NoError(t, fastFetcher(srv.Client()).getJSON(t.Context(), srv.URL, &out))
	assert.True(t, out.OK)
	assert.Equal(t, int32(3), calls.Load())
}

// 1回ごとの期限を過ぎたらタイムアウトとして扱い、リトライする。全部だめなら TIMEOUT。
func TestGetJSON_PerAttemptTimeout(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		<-r.Context().Done()
	}))
	defer srv.Close()

	f := fastFetcher(srv.Client())
	f.attemptTimeout = 20 * time.Millisecond
	err := f.getJSON(t.Context(), srv.URL, &struct{}{})

	var ue *domain.UpstreamError
	require.ErrorAs(t, err, &ue)
	assert.Equal(t, domain.UpstreamTimeout, ue.Kind)
	assert.True(t, ue.Retryable)
	assert.Equal(t, int32(3), calls.Load())
}

// 1回ごとの期限で、最初の試みが遅くても2回目で取れる（全体に1つの期限を掛けていた頃はここで失敗した）。
func TestGetJSON_SlowFirstAttemptThenSuccess(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			<-r.Context().Done()
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	f := fastFetcher(srv.Client())
	f.attemptTimeout = 50 * time.Millisecond
	require.NoError(t, f.getJSON(t.Context(), srv.URL, &struct{}{}))
	assert.Equal(t, int32(2), calls.Load())
}

func TestGetJSON_NetworkErrorIsRetried(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := srv.URL
	srv.Close() // 繋がらない宛先にする

	err := fastFetcher(http.DefaultClient).getJSON(t.Context(), url, &struct{}{})

	var ue *domain.UpstreamError
	require.ErrorAs(t, err, &ue)
	assert.Equal(t, domain.UpstreamNetworkError, ue.Kind)
	assert.True(t, ue.Retryable)
}

// 呼び出し元が取り消したら、リトライせずに context のエラーを返す（上流の失敗ではない）。
func TestGetJSON_CallerCanceled(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := fastFetcher(srv.Client()).getJSON(ctx, srv.URL, &struct{}{})

	assert.ErrorIs(t, err, context.Canceled)
	var ue *domain.UpstreamError
	assert.False(t, errors.As(err, &ue))
	assert.Equal(t, int32(0), calls.Load())
}

func TestGetJSON_InvalidJSONIsServerError(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`<html>`))
	}))
	defer srv.Close()

	err := fastFetcher(srv.Client()).getJSON(t.Context(), srv.URL, &struct{}{})

	var ue *domain.UpstreamError
	require.ErrorAs(t, err, &ue)
	assert.Equal(t, domain.UpstreamServerError, ue.Kind)
	assert.Equal(t, int32(1), calls.Load(), "読めない応答はやり直さない")
}

var fastDelays = [domain.UpstreamMaxAttempts - 1]time.Duration{time.Millisecond, time.Millisecond}

// fastFetcher はテスト用に待ち時間を縮めた fetcher を返す。
func fastFetcher(c *http.Client) *fetcher {
	return &fetcher{client: c, attemptTimeout: 2 * time.Second, delays: fastDelays, maxBody: maxResponseBody}
}

// 2xx 以外の本文の先頭は、原因を追えるよう UpstreamError.Err に残す（ログ用。応答には出ない）。長い本文は切る。
func TestGetJSON_KeepsErrorBodyPrefix(t *testing.T) {
	long := strings.Repeat("x", 2000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"cod":401,"message":"Invalid API key."}` + long))
	}))
	defer srv.Close()

	err := fastFetcher(srv.Client()).getJSON(t.Context(), srv.URL, &struct{}{})

	var ue *domain.UpstreamError
	require.ErrorAs(t, err, &ue)
	assert.Contains(t, ue.Err.Error(), `"message":"Invalid API key."`)
	assert.Less(t, len(ue.Err.Error()), 700)
}

// 本文は上限ちょうどまで読む。超えたら、やり直さずに失敗にする。大きさは gzip を展開したあとで数える。
func TestGetJSON_ResponseBodyLimit(t *testing.T) {
	const plain = `{"ok":true}`
	padded := `{"ok":true,"pad":"` + strings.Repeat("x", 1000) + `"}`
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, err := zw.Write([]byte(padded))
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	require.Less(t, gz.Len(), 200)

	tests := map[string]struct {
		body     string
		encoding string
		maxBody  int
		wantErr  bool
	}{
		"at limit":        {body: plain, maxBody: len(plain)},
		"over limit":      {body: plain, maxBody: len(plain) - 1, wantErr: true},
		"gzip at limit":   {body: gz.String(), encoding: "gzip", maxBody: len(padded)},
		"gzip over limit": {body: gz.String(), encoding: "gzip", maxBody: len(padded) - 1, wantErr: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if tt.encoding != "" {
					w.Header().Set("Content-Encoding", tt.encoding)
				}
				_, _ = w.Write([]byte(tt.body))
				if tt.wantErr && tt.encoding == "" {
					_ = http.NewResponseController(w).Flush()
					<-r.Context().Done() // 本文の終わりを待たずに返ることを確かめる
				}
			}))
			defer srv.Close()

			f := fastFetcher(srv.Client())
			f.maxBody = int64(tt.maxBody)
			var out struct{ OK bool }
			err := f.getJSON(t.Context(), srv.URL, &out)

			assert.Equal(t, int32(1), calls.Load())
			if !tt.wantErr {
				require.NoError(t, err)
				assert.True(t, out.OK)
				return
			}
			var ue *domain.UpstreamError
			require.ErrorAs(t, err, &ue)
			assert.Equal(t, domain.UpstreamServerError, ue.Kind)
			assert.Equal(t, http.StatusBadGateway, ue.StatusCode)
			assert.False(t, ue.Retryable)
		})
	}
}

// 2xx 以外は、本文が上限を超えてもステータスで分類する（503 は今までどおりやり直す）。本文の終わりは待たない。
// キーがログに残す長さの境目にかかっても、断片をエラー文に残さない。
func TestGetJSON_ErrorBodyOverLimit(t *testing.T) {
	const limit = 2 * maxErrorBody
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(strings.Repeat(".", maxErrorBody-len(sentinel)/2) + r.URL.Query().Get("appid") + strings.Repeat(".", limit)))
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()

	f := fastFetcher(srv.Client())
	f.maxBody = limit
	err := f.getJSON(t.Context(), srv.URL+"?appid="+sentinel, &struct{}{})

	var ue *domain.UpstreamError
	require.ErrorAs(t, err, &ue)
	assert.Equal(t, domain.UpstreamServerError, ue.Kind)
	assert.Equal(t, http.StatusServiceUnavailable, ue.StatusCode)
	assert.True(t, ue.Retryable)
	assert.Equal(t, int32(3), calls.Load())
	assert.Contains(t, err.Error(), "...")
	assert.NotContains(t, err.Error(), sentinel[:4])
}

// gzip の本文が終わらなくても、展開後の大きさが上限を超えたら返り、本文を閉じてスパンを終える。
func TestGetJSON_OverLimitClosesBody(t *testing.T) {
	rec, _ := record(t)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Encoding", "gzip")
		zw := gzip.NewWriter(w)
		_, _ = zw.Write([]byte(strings.Repeat("x", 1000)))
		_ = zw.Flush() // Close しないので gzip の終わりは届かないが、ここまでの分は展開できる
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()

	f := newFetcher(srv.Client())
	f.attemptTimeout, f.delays, f.maxBody = 2*time.Second, fastDelays, 100
	err := f.getJSON(t.Context(), srv.URL, &struct{}{})

	require.ErrorContains(t, err, "exceeds 100 bytes")
	assert.Equal(t, int32(1), calls.Load())
	assert.Len(t, rec.Ended(), 1)
}

func TestClients_DefaultResponseBodyLimit(t *testing.T) {
	for name, f := range map[string]*fetcher{
		"weather": NewWeatherClient(sentinel, "").fetch,
		"tide":    NewTideClient("").fetch,
		"maps":    NewMapsClient(sentinel, "").fetch,
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, int64(maxResponseBody), f.maxBody)
		})
	}
}
