package score

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"

	"github.com/kazumadev619-dev/fishing-api/internal/domain"
	"github.com/kazumadev619-dev/fishing-api/internal/domain/entity"
	"github.com/kazumadev619-dev/fishing-api/pkg/validator"
)

// WeatherSource は現在の天気を取る。weather.WeatherUsecase が満たす。
type WeatherSource interface {
	GetCurrent(ctx context.Context, lat, lon float64, units string) (*entity.WeatherData, bool, error)
}

// TideSource は港の潮汐を取る。tide.TideUsecase が満たす。
type TideSource interface {
	GetTideData(ctx context.Context, prefCode, portCode, date, tideRange string) (*entity.TideData, bool, error)
}

// Cache はキャッシュストアのインターフェース。
type Cache interface {
	Get(ctx context.Context, key string) ([]byte, error)
	Set(ctx context.Context, key string, value []byte, ttl time.Duration) error
}

const (
	scoreTTL = 30 * time.Minute
	// scoreSlot は今日のスコアのキャッシュを切る時間の幅。scoreTTL に揃える（Next の SCORE_SLOT_MINUTES）。
	scoreSlot = 30
	// 天気は metric（風速が m/s）、潮汐は week で取る。Next の computeScore と同じ。
	weatherUnits = "metric"
	tideRange    = "week"
)

// Query は /api/scores の入力。値の形はハンドラが確かめ済みとする。
type Query struct {
	Lat, Lon       float64
	PrefectureCode string
	PortCode       string
	Date           string // YYYY-MM-DD（JST）
	SkipCache      bool
	Now            time.Time // 要求を受けた時刻。Date を補い、範囲を確かめたのと同じ値
}

// Result はスコアと、キャッシュの状態。
type Result struct {
	Score *entity.FishingScore
	// FromCache は天気と潮汐がどちらもキャッシュから来たか。スコアのキャッシュに入った時点の値（Next の fromCache）。
	FromCache bool
	// CacheHit はスコアそのものをキャッシュから返したか（X-From-Cache）。
	CacheHit bool
}

// ScoreUsecase は天気と潮汐を並べて取り、釣りやすさスコアを返す。
// 同じキーの要求は1回にまとめ、期限は上流の呼び出しまで渡す。
type ScoreUsecase struct {
	weather WeatherSource
	tide    TideSource
	cache   Cache
	timeout time.Duration
	group   singleflight.Group
}

// NewScoreUsecase は ScoreUsecase を生成する。1回の要求に domain.UpstreamRequestTimeout の期限を掛け、超えたら UpstreamTimeout にする。
func NewScoreUsecase(w WeatherSource, t TideSource, cache Cache) *ScoreUsecase {
	return &ScoreUsecase{weather: w, tide: t, cache: cache, timeout: domain.UpstreamRequestTimeout}
}

type cachedScore struct {
	Score     *entity.FishingScore
	FromCache bool
}

// GetScore はスコアを返す。キャッシュに無ければ、同じキーの進行中の計算に相乗りする。
func (u *ScoreUsecase) GetScore(ctx context.Context, q Query) (*Result, error) {
	ctx, cancel := context.WithTimeout(ctx, u.timeout)
	defer cancel()

	scoreTime, slot, err := resolveScoreTime(q.Date, q.Now)
	if err != nil {
		return nil, err
	}
	key := cacheKey(q, slot)

	if !q.SkipCache {
		if c := u.readCache(ctx, key); c != nil {
			return &Result{Score: c.Score, FromCache: c.FromCache, CacheHit: true}, nil
		}
	}

	flightKey := key
	if q.SkipCache {
		flightKey = "skip:" + key // キャッシュを読む要求と混ぜない
	}
	// 計算は、最初の要求が取り消されても残りの要求のために続ける。期限だけ掛け直す。
	ch := u.group.DoChan(flightKey, func() (any, error) {
		cctx, ccancel := context.WithTimeout(context.WithoutCancel(ctx), u.timeout)
		defer ccancel()
		return u.compute(cctx, q, scoreTime, key)
	})

	select {
	case <-ctx.Done():
		return nil, asTimeout(ctx.Err())
	case r := <-ch:
		if r.Err != nil {
			return nil, asTimeout(r.Err)
		}
		res, _ := r.Val.(*Result)
		return res, nil
	}
}

// compute は天気と潮汐を並べて取り、スコアを計算してキャッシュに書く。
// Next の Promise.allSettled と同じく、片方が失敗しても、もう片方の完了まで待つ（成功した側は各キャッシュに載る）。
// 失敗の理由は、天気が失敗していれば天気、そうでなければ潮汐にする。
func (u *ScoreUsecase) compute(ctx context.Context, q Query, scoreTime time.Time, key string) (*Result, error) {
	var (
		g                   errgroup.Group // WithContext にしない: 片方の失敗でもう片方を取り消さない
		w                   *entity.WeatherData
		t                   *entity.TideData
		wCached, tCached    bool
		weatherErr, tideErr error
	)
	g.Go(func() error {
		w, wCached, weatherErr = u.weather.GetCurrent(ctx, q.Lat, q.Lon, weatherUnits)
		return nil
	})
	g.Go(func() error {
		t, tCached, tideErr = u.tide.GetTideData(ctx, q.PrefectureCode, q.PortCode, q.Date, tideRange)
		return nil
	})
	g.Wait() //nolint:errcheck,gosec // 各 goroutine は error を返さず、失敗は変数に持つ

	if weatherErr != nil {
		logHiddenTideError(ctx, tideErr)
		return nil, fmt.Errorf("getting weather for score: %w", weatherErr)
	}
	if tideErr != nil {
		return nil, fmt.Errorf("getting tide for score: %w", tideErr)
	}

	res := &Result{Score: Calculate(t, w, scoreTime), FromCache: wCached && tCached}
	if !q.SkipCache {
		if b, err := json.Marshal(cachedScore{Score: res.Score, FromCache: res.FromCache}); err == nil {
			u.cache.Set(ctx, key, b, scoreTTL) //nolint:errcheck,gosec // キャッシュへの書き込みの失敗は応答に影響しない
		}
	}
	return res, nil
}

// logHiddenTideError は、天気も失敗したときに潮汐の失敗をログに残す。応答とハンドラのログの理由は天気だけになるため。
// 存在しない港は利用者が直せる失敗なので、ERROR にしない。
func logHiddenTideError(ctx context.Context, err error) {
	if err == nil || errors.Is(err, domain.ErrUnknownPort) {
		return
	}
	attrs := []any{"error", err}
	var ue *domain.UpstreamError
	if errors.As(err, &ue) {
		attrs = append(attrs, "errorType", ue.Kind, "statusCode", ue.StatusCode)
	}
	slog.ErrorContext(ctx, "Tide request also failed", attrs...)
}

func (u *ScoreUsecase) readCache(ctx context.Context, key string) *cachedScore {
	b, _ := u.cache.Get(ctx, key) //nolint:errcheck // cache miss is acceptable
	if b == nil {
		return nil
	}
	var c cachedScore
	if err := json.Unmarshal(b, &c); err != nil || c.Score == nil {
		return nil
	}
	return &c
}

// asTimeout は期限切れを、ハンドラが 504 にする UpstreamError にする。ほかのエラーはそのまま返す。
func asTimeout(err error) error {
	var ue *domain.UpstreamError
	if errors.As(err, &ue) || !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return &domain.UpstreamError{Kind: domain.UpstreamTimeout, Retryable: true, Err: err}
}

// resolveScoreTime はスコアの基準時刻と、キャッシュキーに足す時間枠を決める（Next の resolveScoreTime）。
// 今日（JST）なら現在時刻で、30 分の枠を足す。今日より後は、その日の JST 9:00（new Date('YYYY-MM-DD') は UTC 0 時）で、枠は無い。
func resolveScoreTime(date string, now time.Time) (time.Time, string, error) {
	jn := now.In(jst)
	if date == jn.Format("2006-01-02") {
		return now, fmt.Sprintf("%02d:%02d", jn.Hour(), jn.Minute()/scoreSlot*scoreSlot), nil
	}
	t, err := time.Parse("2006-01-02", date)
	if err != nil {
		return time.Time{}, "", fmt.Errorf("parsing score date %q: %w", date, err)
	}
	return t, "", nil
}

// cacheKey の座標は小数 2 桁（約 1km）に丸める。天気がその精度でキャッシュされ、細かく切っても中身が変わらないため。
func cacheKey(q Query, slot string) string {
	key := fmt.Sprintf("score:%.2f:%.2f:%s:%s:%s",
		validator.RoundCoordinate(q.Lat, 2), validator.RoundCoordinate(q.Lon, 2), q.PrefectureCode, q.PortCode, q.Date)
	if slot != "" {
		key += ":" + slot
	}
	return key
}
