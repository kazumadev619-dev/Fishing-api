package location

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	"github.com/kazumadev619-dev/fishing-api/internal/domain/entity"
)

// MapsAPI は外部地図APIクライアントのインターフェース。
// infrastructure/external/ の実装が満たすこと。
type MapsAPI interface {
	SearchLocations(ctx context.Context, query string, limit int) ([]*entity.LocationSearchResult, error)
}

// Cache はキャッシュストアのインターフェース。
// infrastructure/cache/ の実装が満たすこと。
type Cache interface {
	Get(ctx context.Context, key string) ([]byte, error)
	Set(ctx context.Context, key string, value []byte, ttl time.Duration) error
}

const locationCacheTTL = time.Hour

// LocationUsecase は場所検索のビジネスロジックを担う。
// Redisキャッシュを使い、キャッシュミス時のみ外部APIを呼び出す。
type LocationUsecase struct {
	mapsAPI MapsAPI
	cache   Cache
}

// NewLocationUsecase は LocationUsecase を生成する。
func NewLocationUsecase(mapsAPI MapsAPI, cache Cache) *LocationUsecase {
	return &LocationUsecase{mapsAPI: mapsAPI, cache: cache}
}

// Search は日本に絞って場所を検索し、結果と、キャッシュから返したかを返す。
// 語の作り方は Next の src/lib/locationService.ts と同じ。
func (u *LocationUsecase) Search(ctx context.Context, query string, limit int) ([]*entity.LocationSearchResult, bool, error) {
	scoped := strings.TrimFunc(query, isJSSpace)
	// Next はここで例外を投げて 500 にする。呼び出し元は長さを確かめ済みなので、空白で水増しした語だけが来る。
	if len(utf16.Encode([]rune(scoped))) < 2 {
		return nil, false, errors.New("search query is too short after trimming")
	}
	if !strings.Contains(strings.ToLower(scoped), "japan") && !strings.Contains(scoped, "日本") {
		scoped += ", Japan"
	}
	// 検索語をキーに入れない（Redis のエラー文や MONITOR に出さない）。
	key := fmt.Sprintf("location:limit:%d:query:%x", limit, sha256.Sum256([]byte(scoped)))

	cached, _ := u.cache.Get(ctx, key) //nolint:errcheck // cache miss is acceptable
	if cached != nil {
		var results []*entity.LocationSearchResult
		if err := json.Unmarshal(cached, &results); err == nil {
			return results, true, nil
		}
	}

	results, err := u.mapsAPI.SearchLocations(ctx, scoped, limit)
	if err != nil {
		return nil, false, fmt.Errorf("searching locations: %w", err)
	}

	if b, err := json.Marshal(results); err == nil {
		u.cache.Set(ctx, key, b, locationCacheTTL) //nolint:errcheck,gosec // キャッシュへの書き込みの失敗は応答に影響しない
	}

	return results, false, nil
}

// isJSSpace は JavaScript の trim が除く文字かを返す（unicode.IsSpace とは U+0085 と U+FEFF が違う）。
func isJSSpace(r rune) bool {
	return unicode.Is(unicode.Zs, r) || strings.ContainsRune("\t\n\v\f\r\u2028\u2029\uFEFF", r)
}
