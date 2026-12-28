package external

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/synctest"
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
	assert.NotContains(t, err.Error(), "%!w")
	assert.Contains(t, err.Error(), "status 503", "直前の失敗が分かる")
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
	td := newTideClientWithHTTPClient(srv.URL, srv.Client())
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

func TestWithJitter_基準より短い側にも長い側にも出る(t *testing.T) {
	d := 500 * time.Millisecond
	var shorter, longer bool
	for range 1000 {
		got := withJitter(d)
		require.GreaterOrEqual(t, got, 400*time.Millisecond)
		require.LessOrEqual(t, got, 600*time.Millisecond)
		shorter = shorter || got < d
		longer = longer || got > d
	}
	assert.True(t, shorter, "短い側")
	assert.True(t, longer, "長い側")
}

// 本物の待ち時間（0.2秒・0.5秒）を、偽の時計で測る。ばらつき込みで、基準の ±20% に収まる。
func TestGetJSON_待ちは基準の20パーセントの範囲(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var times []time.Time
		c := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			times = append(times, time.Now())
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: http.NoBody, Header: http.Header{}}, nil
		})}

		require.Error(t, newFetcher(c).getJSON(t.Context(), "http://upstream.invalid/", &struct{}{}))

		require.Len(t, times, domain.UpstreamMaxAttempts)
		for i, base := range []time.Duration{domain.UpstreamFirstBackoff, domain.UpstreamSecondBackoff} {
			gap := times[i+1].Sub(times[i])
			assert.GreaterOrEqual(t, gap, base*8/10, "待ち %d の下限", i+1)
			assert.LessOrEqual(t, gap, base*12/10, "待ち %d の上限", i+1)
		}
	})
}

// 途中の回で全体の期限が切れても、時間切れのエラーは1段だけ。
func TestGetJSON_途中の回で全体の期限が切れても二重に包まない(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		})}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second) // 1回の期限（3秒）より先に来る
		defer cancel()

		err := newFetcher(c).getJSON(ctx, "http://upstream.invalid/", &struct{}{})

		var ue *domain.UpstreamError
		require.ErrorAs(t, err, &ue)
		assert.Equal(t, domain.UpstreamTimeout, ue.Kind)
		assert.False(t, errors.As(ue.Err, new(*domain.UpstreamError)), "二重: %v", err)
	})
}

// 失敗の直後に取り消され、残り時間が待ち時間より短くても、時間切れ（504）にしない。
func TestGetJSON_失敗の直後の取り消しは残り時間が短くても時間切れにしない(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond) // 最初の待ち（0.2秒±20%）より短い
		defer cancel()
		c := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			cancel()
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: http.NoBody, Header: http.Header{}}, nil
		})}

		err := newFetcher(c).getJSON(ctx, "http://upstream.invalid/", &struct{}{})

		assert.ErrorIs(t, err, context.Canceled)
		assert.False(t, errors.As(err, new(*domain.UpstreamError)), "%v", err)
	})
}
