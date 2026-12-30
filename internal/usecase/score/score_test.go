package score

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kazumadev619-dev/fishing-api/internal/domain"
	"github.com/kazumadev619-dev/fishing-api/internal/domain/entity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 上流の代わり。呼び出し回数と、受け取った ctx の期限を覚える。
// block が nil でなければ、閉じられるか ctx が終わるまで待つ。
type fakeWeather struct {
	calls    atomic.Int32
	block    chan struct{}
	delay    time.Duration
	err      error
	deadline atomic.Bool // 受け取った ctx に期限があったか
	done     atomic.Bool // 最後まで走ったか
}

func (f *fakeWeather) GetCurrent(ctx context.Context, _, _ float64, units string) (*entity.WeatherData, bool, error) {
	f.calls.Add(1)
	_, ok := ctx.Deadline()
	f.deadline.Store(ok)
	defer f.done.Store(true)
	if err := wait(ctx, f.block, f.delay); err != nil {
		return nil, false, err
	}
	if f.err != nil {
		return nil, false, f.err
	}
	return weatherOf(3.2, "Clouds", 1013), true, nil
}

type fakeTide struct {
	calls    atomic.Int32
	block    chan struct{}
	delay    time.Duration
	err      error
	deadline atomic.Bool
	done     atomic.Bool
}

func (f *fakeTide) GetTideData(ctx context.Context, _, _, _, rng string) (*entity.TideData, bool, error) {
	f.calls.Add(1)
	_, ok := ctx.Deadline()
	f.deadline.Store(ok)
	defer f.done.Store(true)
	if err := wait(ctx, f.block, f.delay); err != nil {
		return nil, false, err
	}
	if f.err != nil {
		return nil, false, f.err
	}
	return tideOf("07:26", "00:13", 197.7, -14.2), false, nil
}

func wait(ctx context.Context, block chan struct{}, delay time.Duration) error {
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

type memCache struct {
	mu sync.Mutex
	m  map[string][]byte
}

func newMemCache() *memCache { return &memCache{m: map[string][]byte{}} }

func (c *memCache) Get(_ context.Context, k string) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.m[k], nil
}

func (c *memCache) Set(_ context.Context, k string, v []byte, _ time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[k] = v
	return nil
}

func newUC(w *fakeWeather, td *fakeTide, c Cache, timeout time.Duration) *ScoreUsecase {
	u := NewScoreUsecase(w, td, c)
	u.timeout = timeout // テストでは期限を差し替える
	return u
}

var today = Query{Lat: 35.6762, Lon: 139.6503, PrefectureCode: "13", PortCode: "2", Date: "2026-11-27", Now: at(6, 30)}

func TestGetScore_ConcurrentRequestsCallUpstreamOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, td := &fakeWeather{block: make(chan struct{})}, &fakeTide{block: make(chan struct{})}
		u := newUC(w, td, newMemCache(), time.Minute)

		const n = 20
		results := make([]*Result, n)
		errs := make([]error, n)
		var wg sync.WaitGroup
		for i := range n {
			wg.Go(func() { results[i], errs[i] = u.GetScore(t.Context(), today) })
		}
		synctest.Wait() // 全員が待ちに入るまで
		close(w.block)
		close(td.block)
		wg.Wait()

		assert.EqualValues(t, 1, w.calls.Load(), "天気は1回")
		assert.EqualValues(t, 1, td.calls.Load(), "潮汐は1回")
		for i := range n {
			require.NoError(t, errs[i])
			assert.Equal(t, 85, results[i].Score.Score)
		}
	})
}

func TestGetScore_DifferentKeysAreNotMerged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, td := &fakeWeather{delay: time.Second}, &fakeTide{delay: time.Second}
		u := newUC(w, td, newMemCache(), time.Minute)
		other := today
		other.PortCode = "3"

		var wg sync.WaitGroup
		wg.Go(func() { _, _ = u.GetScore(t.Context(), today) })
		wg.Go(func() { _, _ = u.GetScore(t.Context(), other) })
		wg.Wait()

		assert.EqualValues(t, 2, w.calls.Load())
	})
}

func TestGetScore_FirstCallerCancelDoesNotFailOthers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, td := &fakeWeather{delay: time.Second}, &fakeTide{delay: time.Second}
		u := newUC(w, td, newMemCache(), time.Minute)

		first, cancel := context.WithCancel(t.Context())
		var wg sync.WaitGroup
		var firstErr, secondErr error
		var second *Result
		wg.Go(func() { _, firstErr = u.GetScore(first, today) })
		synctest.Wait()
		wg.Go(func() { second, secondErr = u.GetScore(t.Context(), today) })
		synctest.Wait()
		cancel()
		wg.Wait()

		require.ErrorIs(t, firstErr, context.Canceled)
		require.NoError(t, secondErr)
		assert.Equal(t, 85, second.Score.Score)
		assert.EqualValues(t, 1, w.calls.Load())
	})
}

func TestGetScore_DeadlineExceededIsUpstreamTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, td := &fakeWeather{block: make(chan struct{})}, &fakeTide{block: make(chan struct{})}
		u := newUC(w, td, newMemCache(), 5*time.Second)

		_, err := u.GetScore(t.Context(), today)

		var ue *domain.UpstreamError
		require.ErrorAs(t, err, &ue)
		assert.Equal(t, domain.UpstreamTimeout, ue.Kind)
		assert.True(t, ue.Retryable)
		assert.True(t, w.deadline.Load(), "期限が天気の呼び出しまで渡る")
		assert.True(t, td.deadline.Load(), "期限が潮汐の呼び出しまで渡る")
		synctest.Wait() // 計算の goroutine も期限で終わる
		assert.True(t, w.done.Load())
		assert.True(t, td.done.Load())
	})
}

func TestGetScore_CallerDeadlineShorterThanTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, td := &fakeWeather{block: make(chan struct{})}, &fakeTide{block: make(chan struct{})}
		u := newUC(w, td, newMemCache(), time.Minute)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()

		_, err := u.GetScore(ctx, today)

		var ue *domain.UpstreamError
		require.ErrorAs(t, err, &ue)
		assert.Equal(t, domain.UpstreamTimeout, ue.Kind)
		// 待っている側が諦めても計算は残りの要求のために続くので、終わらせてから抜ける
		close(w.block)
		close(td.block)
		synctest.Wait()
	})
}

func TestGetScore_PartialFailures(t *testing.T) {
	weatherErr := &domain.UpstreamError{Kind: domain.UpstreamServerError, StatusCode: 500}
	tideErr := &domain.UpstreamError{Kind: domain.UpstreamRateLimited, StatusCode: 429}
	tests := []struct {
		name       string
		wErr, tErr error
		want       error
	}{
		{"天気だけ失敗は天気の失敗", weatherErr, nil, weatherErr},
		{"潮汐だけ失敗は潮汐の失敗", nil, tideErr, tideErr},
		{"両方失敗は天気の失敗", weatherErr, tideErr, weatherErr},
		{"天気の応答の形が違えば点数も失敗", domain.ErrUpstreamInvalidShape, nil, domain.ErrUpstreamInvalidShape},
		{"潮汐の応答の形が違えば点数も失敗", nil, domain.ErrUpstreamInvalidShape, domain.ErrUpstreamInvalidShape},
		{"存在しない港は点数も失敗", nil, domain.ErrUnknownPort, domain.ErrUnknownPort},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				// 失敗する側が先に終わり、成功する（または遅く失敗する）側を待つことを確かめる
				w, td := &fakeWeather{err: tt.wErr, delay: 10 * time.Second}, &fakeTide{err: tt.tErr}
				if tt.tErr != nil && tt.wErr != nil {
					td.delay = 20 * time.Second // 両方失敗は、潮汐が遅くても天気を理由にする
				}
				if tt.wErr != nil && tt.tErr == nil {
					w.delay = 0
					td.delay = 10 * time.Second
				}
				cache := newMemCache()
				u := newUC(w, td, cache, time.Minute)

				_, err := u.GetScore(t.Context(), today)

				require.Error(t, err)
				assert.Same(t, tt.want, errors.Unwrap(err))
				assert.True(t, w.done.Load(), "天気の完了まで待つ")
				assert.True(t, td.done.Load(), "潮汐の完了まで待つ")
				assert.Empty(t, cache.m, "失敗はスコアのキャッシュに載せない")
			})
		})
	}
}

// 両方失敗すると応答の理由は天気になるので、潮汐の失敗をここで残さないと、どこにも出ない。
func TestGetScore_両方失敗なら潮汐の失敗もログに残す(t *testing.T) {
	weatherErr := &domain.UpstreamError{Kind: domain.UpstreamServerError, StatusCode: 500}
	upstream := func(kind domain.UpstreamErrorKind, status int) error {
		return &domain.UpstreamError{Kind: kind, StatusCode: status, Err: errors.New("tide-detail")}
	}
	for _, tt := range []struct {
		name       string
		wErr, tErr error
		want       map[string]any // ログの errorType と statusCode。nil ならログを出さない
	}{
		{"回数の上限", weatherErr, upstream(domain.UpstreamRateLimited, 429), map[string]any{"errorType": "RATE_LIMITED", "statusCode": 429.0}},
		{"断られた", weatherErr, upstream(domain.UpstreamClientError, 403), map[string]any{"errorType": "CLIENT_ERROR", "statusCode": 403.0}},
		{"応答の形が違う", weatherErr, fmt.Errorf("%w: tide-detail", domain.ErrUpstreamInvalidShape), map[string]any{}},
		{"存在しない港は利用者が直せる", weatherErr, fmt.Errorf("tide: %w", domain.ErrUnknownPort), nil},
		{"天気だけの失敗", weatherErr, nil, nil},
		{"潮汐だけの失敗はハンドラが残す", nil, upstream(domain.UpstreamRateLimited, 429), nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			logs := &bytes.Buffer{}
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(logs, nil)))
			t.Cleanup(func() { slog.SetDefault(prev) })

			_, err := newUC(&fakeWeather{err: tt.wErr}, &fakeTide{err: tt.tErr}, newMemCache(), time.Minute).GetScore(t.Context(), today)

			require.Error(t, err)
			if tt.want == nil {
				assert.Empty(t, logs.String())
				return
			}
			var line map[string]any
			require.NoError(t, json.Unmarshal(logs.Bytes(), &line), "ログは1行だけ")
			assert.Equal(t, "ERROR", line["level"])
			assert.Contains(t, line["error"], "tide-detail")
			for _, k := range []string{"level", "error", "time", "msg"} {
				delete(line, k)
			}
			assert.Equal(t, tt.want, line)
		})
	}
}

func TestGetScore_BothFailedDoesNotCancelOther(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// 天気が先に失敗しても、潮汐の呼び出しは取り消されず最後まで走る
		w, td := &fakeWeather{err: errors.New("boom")}, &fakeTide{delay: 5 * time.Second}
		u := newUC(w, td, newMemCache(), time.Minute)

		_, err := u.GetScore(t.Context(), today)

		require.Error(t, err)
		assert.True(t, td.done.Load())
	})
}

func TestGetScore_Cache(t *testing.T) {
	t.Run("2回目はキャッシュ", func(t *testing.T) {
		w, td := &fakeWeather{}, &fakeTide{}
		u := newUC(w, td, newMemCache(), time.Minute)

		first, err := u.GetScore(t.Context(), today)
		require.NoError(t, err)
		second, err := u.GetScore(t.Context(), today)
		require.NoError(t, err)

		assert.False(t, first.CacheHit)
		assert.False(t, first.FromCache, "潮汐が上流から来たので false")
		assert.True(t, second.CacheHit)
		assert.False(t, second.FromCache, "保存した時点の値")
		assert.Equal(t, first.Score.Score, second.Score.Score)
		assert.True(t, first.Score.CalculatedAt.Equal(second.Score.CalculatedAt))
		assert.EqualValues(t, 1, w.calls.Load())
		assert.EqualValues(t, 1, td.calls.Load())
	})

	t.Run("skipCache は読まず書かない", func(t *testing.T) {
		w, td := &fakeWeather{}, &fakeTide{}
		cache := newMemCache()
		u := newUC(w, td, cache, time.Minute)
		q := today
		q.SkipCache = true

		for range 2 {
			res, err := u.GetScore(t.Context(), q)
			require.NoError(t, err)
			assert.False(t, res.CacheHit)
		}

		assert.EqualValues(t, 2, w.calls.Load())
		assert.Empty(t, cache.m)
	})

	t.Run("壊れたキャッシュは無視して計算する", func(t *testing.T) {
		w, td := &fakeWeather{}, &fakeTide{}
		cache := newMemCache()
		u := newUC(w, td, cache, time.Minute)
		cache.m["score:35.68:139.65:13:2:2026-11-27:06:30"] = []byte("{")

		res, err := u.GetScore(t.Context(), today)

		require.NoError(t, err)
		assert.False(t, res.CacheHit)
	})

	t.Run("今日は 30 分の枠でキーを切る", func(t *testing.T) {
		cache := newMemCache()
		u := newUC(&fakeWeather{}, &fakeTide{}, cache, time.Minute)

		_, err := u.GetScore(t.Context(), today)
		require.NoError(t, err)

		assert.Contains(t, cache.m, "score:35.68:139.65:13:2:2026-11-27:06:30")
	})
}

func TestGetScore_OtherDayUses9amJST(t *testing.T) {
	cache := newMemCache()
	u := newUC(&fakeWeather{}, &fakeTide{}, cache, time.Minute)
	q := today
	q.Date = "2026-11-28"

	res, err := u.GetScore(t.Context(), q)

	require.NoError(t, err)
	assert.True(t, res.Score.CalculatedAt.Equal(time.Date(2026, 11, 28, 9, 0, 0, 0, jst)))
	assert.Contains(t, cache.m, "score:35.68:139.65:13:2:2026-11-28", "枠は付けない")
}

func TestGetScore_InvalidDate(t *testing.T) {
	u := newUC(&fakeWeather{}, &fakeTide{}, newMemCache(), time.Minute)
	q := today
	q.Date = "2026-02-30"

	_, err := u.GetScore(t.Context(), q)

	require.Error(t, err)
}

func TestAsTimeout(t *testing.T) {
	up := &domain.UpstreamError{Kind: domain.UpstreamClientError}
	other := errors.New("boom")
	assert.Same(t, up, asTimeout(up))
	assert.Same(t, other, asTimeout(other))
	var ue *domain.UpstreamError
	require.ErrorAs(t, asTimeout(context.DeadlineExceeded), &ue)
	assert.Equal(t, domain.UpstreamTimeout, ue.Kind)
	// 上流のエラーに期限切れが入っていても、分類済みならそのまま
	wrapped := &domain.UpstreamError{Kind: domain.UpstreamNetworkError, Err: context.DeadlineExceeded}
	assert.Same(t, wrapped, asTimeout(wrapped))
}

// 天気と潮汐を並べて取るとき、2つは同じ期限を分け合う。超えたら 504 にする時間切れになる。
func TestGetScore_並列の取得が同じ期限を分け合う(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, td := &deadlineWeather{}, &deadlineTide{}
		u := NewScoreUsecase(w, td, newMemCache())
		start := time.Now()

		_, err := u.GetScore(t.Context(), today)
		synctest.Wait() // 取得の goroutine が終わるまで待つ

		var ue *domain.UpstreamError
		require.ErrorAs(t, err, &ue)
		assert.Equal(t, domain.UpstreamTimeout, ue.Kind)
		assert.Equal(t, start.Add(domain.UpstreamRequestTimeout), w.deadline)
		assert.Equal(t, w.deadline, td.deadline, "同じ ctx の期限")
	})
}

type deadlineWeather struct{ deadline time.Time }

func (f *deadlineWeather) GetCurrent(ctx context.Context, _, _ float64, _ string) (*entity.WeatherData, bool, error) {
	f.deadline, _ = ctx.Deadline()
	<-ctx.Done()
	return nil, false, ctx.Err()
}

type deadlineTide struct{ deadline time.Time }

func (f *deadlineTide) GetTideData(ctx context.Context, _, _, _, _ string) (*entity.TideData, bool, error) {
	f.deadline, _ = ctx.Deadline()
	<-ctx.Done()
	return nil, false, ctx.Err()
}

// slowCache は読み取りに4秒かかるキャッシュ。
type slowCache struct{ Cache }

func (c slowCache) Get(ctx context.Context, k string) ([]byte, error) {
	time.Sleep(4 * time.Second)
	return c.Cache.Get(ctx, k)
}

// 待つ側の10秒は、キャッシュの読み取りから数える。計算に掛け直す10秒（14秒目まで）を待たない。
func TestGetScore_待つ側は要求の開始から10秒で時間切れを返す(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := NewScoreUsecase(&deadlineWeather{}, &deadlineTide{}, slowCache{newMemCache()})
		start := time.Now()

		_, err := u.GetScore(t.Context(), today)
		elapsed := time.Since(start)
		time.Sleep(domain.UpstreamRequestTimeout) // 続く計算が、自分の期限で終わるまで
		synctest.Wait()

		var ue *domain.UpstreamError
		require.ErrorAs(t, err, &ue)
		assert.Equal(t, domain.UpstreamTimeout, ue.Kind)
		assert.Equal(t, 10*time.Second, elapsed)
	})
}

// 利用者が取り消した要求は、時間切れ（504）にしない。
func TestGetScore_取り消しは時間切れにならない(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := NewScoreUsecase(&deadlineWeather{}, &deadlineTide{}, newMemCache())
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(time.Second, cancel)

		_, err := u.GetScore(ctx, today)
		time.Sleep(domain.UpstreamRequestTimeout) // 取り消しても続く計算が、自分の期限で終わるまで
		synctest.Wait()

		require.ErrorIs(t, err, context.Canceled)
		var ue *domain.UpstreamError
		assert.False(t, errors.As(err, &ue))
	})
}
