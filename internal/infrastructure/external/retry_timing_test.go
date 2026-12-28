package external

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kazumadev619-dev/fishing-api/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// block は、要求が取り消されるまで返らないサーバー。
func block(calls *atomic.Int32) http.HandlerFunc {
	return func(_ http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		<-r.Context().Done()
	}
}

func TestNewFetcher_ADR014の値(t *testing.T) {
	f := newFetcher(http.DefaultClient)
	assert.Equal(t, 3*time.Second, f.attemptTimeout)
	assert.Equal(t, [2]time.Duration{200 * time.Millisecond, 500 * time.Millisecond}, f.delays)
	assert.Equal(t, 3, domain.UpstreamMaxAttempts)
	assert.Equal(t, 10*time.Second, domain.UpstreamRequestTimeout)
}

func TestWithJitter_間隔の20パーセントの範囲(t *testing.T) {
	d := 500 * time.Millisecond
	first := withJitter(d)
	varied := false
	for range 1000 {
		got := withJitter(d)
		assert.GreaterOrEqual(t, got, 400*time.Millisecond)
		assert.LessOrEqual(t, got, 600*time.Millisecond)
		varied = varied || got != first
	}
	assert.True(t, varied, "ばらつきが付く")
}

// 待ち時間は、決めた間隔（のばらつきの下限）より短くならない。上限は測らない（遅い CI で落ちないため）。
func TestGetJSON_間隔を空けてやり直す(t *testing.T) {
	var mu sync.Mutex
	var times []time.Time
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		times = append(times, time.Now())
		mu.Unlock()
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	f := fastFetcher(srv.Client())
	f.delays = [2]time.Duration{50 * time.Millisecond, 125 * time.Millisecond}
	require.Error(t, f.getJSON(t.Context(), srv.URL, &struct{}{}))

	require.Len(t, times, 3)
	assert.GreaterOrEqual(t, times[1].Sub(times[0]), 40*time.Millisecond)
	assert.GreaterOrEqual(t, times[2].Sub(times[1]), 100*time.Millisecond)
}

// 本文がゆっくり届いても、1回の期限（本文の読み取りを含む）で切ってやり直す。
func TestGetJSON_本文が遅くても1回の期限で切る(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"a":`))
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()

	f := fastFetcher(srv.Client())
	f.attemptTimeout = 30 * time.Millisecond
	err := f.getJSON(t.Context(), srv.URL, &struct{}{})

	var ue *domain.UpstreamError
	require.ErrorAs(t, err, &ue)
	assert.Equal(t, domain.UpstreamTimeout, ue.Kind)
	assert.Equal(t, int32(3), calls.Load())
}

// 全体の期限が先に来たら、残りの回数を使わずに時間切れにする。
func TestGetJSON_全体の期限が回数より先に効く(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(block(&calls))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Millisecond)
	defer cancel()
	f := fastFetcher(srv.Client()) // 1回の期限（2秒）より全体が短い
	start := time.Now()
	err := f.getJSON(ctx, srv.URL, &struct{}{})
	assert.Less(t, time.Since(start), time.Second, "1回の期限まで待たずに返る")

	var ue *domain.UpstreamError
	require.ErrorAs(t, err, &ue)
	assert.Equal(t, domain.UpstreamTimeout, ue.Kind)
	assert.Equal(t, int32(1), calls.Load())
}

// 次の待ちが残り時間より長いなら、待たずに時間切れにする。
func TestGetJSON_残り時間より長く待つなら待たない(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	f := fastFetcher(srv.Client())
	f.delays = [2]time.Duration{time.Hour, time.Hour}
	start := time.Now()
	err := f.getJSON(ctx, srv.URL, &struct{}{})

	var ue *domain.UpstreamError
	require.ErrorAs(t, err, &ue)
	assert.Equal(t, domain.UpstreamTimeout, ue.Kind)
	assert.Equal(t, int32(1), calls.Load())
	assert.Less(t, time.Since(start), time.Second, "期限まで待たずに返る")
}

// 取り消しは、待っている間でも、すぐ止めてやり直さない。時間切れには変えない。
func TestGetJSON_待っている間の取り消し(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(30*time.Millisecond, cancel)
	f := fastFetcher(srv.Client())
	f.delays = [2]time.Duration{time.Hour, time.Hour}
	err := f.getJSON(ctx, srv.URL, &struct{}{})

	assert.ErrorIs(t, err, context.Canceled)
	var ue *domain.UpstreamError
	assert.False(t, errors.As(err, &ue))
	assert.Equal(t, int32(1), calls.Load())
}

// 取り消しは、要求の途中でも 504 にならない。
func TestGetJSON_要求中の取り消し(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(block(&calls))
	defer srv.Close()

	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(30*time.Millisecond, cancel)
	err := fastFetcher(srv.Client()).getJSON(ctx, srv.URL, &struct{}{})

	assert.ErrorIs(t, err, context.Canceled)
	var ue *domain.UpstreamError
	assert.False(t, errors.As(err, &ue))
	assert.Equal(t, int32(1), calls.Load())
}

// どの外部サービスのクライアントでも、全体の期限切れは時間切れ（504）になる。
func TestClients_全体の期限切れは時間切れになる(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(block(&calls))
	defer srv.Close()

	w := newWeatherClientWithHTTPClient("k", srv.URL, srv.Client())
	td := NewTideClient()
	td.baseURL, td.fetch = srv.URL, newFetcher(srv.Client())
	m := newMapsClientWithHTTPClient("k", srv.URL, srv.Client())
	calls2 := map[string]func(context.Context) error{
		"current":  func(c context.Context) error { _, err := w.FetchCurrent(c, 35, 139, "metric"); return err },
		"forecast": func(c context.Context) error { _, err := w.FetchForecast(c, 35, 139, "metric"); return err },
		"tide": func(c context.Context) error {
			_, err := td.FetchTideData(c, "13", "TK", "2026-12-28", "week")
			return err
		},
		"maps": func(c context.Context) error { _, err := m.SearchLocations(c, "東京", 1); return err },
	}
	for name, call := range calls2 {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
			defer cancel()
			var ue *domain.UpstreamError
			require.ErrorAs(t, call(ctx), &ue)
			assert.Equal(t, domain.UpstreamTimeout, ue.Kind)
		})
	}
}
