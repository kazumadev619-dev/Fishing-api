package location

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/kazumadev619-dev/fishing-api/internal/domain/entity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubMaps struct {
	results []*entity.LocationSearchResult
	err     error
	queries []string
}

func (s *stubMaps) SearchLocations(_ context.Context, query string, _ int) ([]*entity.LocationSearchResult, error) {
	s.queries = append(s.queries, query)
	return s.results, s.err
}

type memCache struct {
	data map[string][]byte
	ttls map[string]time.Duration
}

func newMemCache() *memCache {
	return &memCache{data: map[string][]byte{}, ttls: map[string]time.Duration{}}
}

func (c *memCache) Get(_ context.Context, key string) ([]byte, error) { return c.data[key], nil }

func (c *memCache) Set(_ context.Context, key string, value []byte, ttl time.Duration) error {
	c.data[key], c.ttls[key] = value, ttl
	return nil
}

// 上流に送る語は Next の src/lib/locationService.ts と同じ形。キャッシュのキーは語をハッシュにする。
func TestSearch_ScopesQueryToJapan(t *testing.T) {
	tests := []struct{ query, want string }{
		{"東京湾", "東京湾, Japan"},
		{"\u3000東京湾\uFEFF ", "東京湾, Japan"},
		{"Osaka JAPAN", "Osaka JAPAN"},
		{"日本橋", "日本橋"},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			maps, cache := &stubMaps{}, newMemCache()
			_, _, err := NewLocationUsecase(maps, cache).Search(context.Background(), tt.query, 10)
			require.NoError(t, err)
			assert.Equal(t, []string{tt.want}, maps.queries)
			key := fmt.Sprintf("location:limit:10:query:%x", sha256.Sum256([]byte(tt.want)))
			assert.Equal(t, map[string]time.Duration{key: time.Hour}, cache.ttls)
		})
	}
}

func TestSearch_SecondCallIsFromCache(t *testing.T) {
	maps := &stubMaps{results: []*entity.LocationSearchResult{{PlaceID: "p1", FormattedAddress: "東京湾"}}}
	uc := NewLocationUsecase(maps, newMemCache())

	first, fromCache, err := uc.Search(context.Background(), "東京湾", 3)
	require.NoError(t, err)
	assert.False(t, fromCache)

	second, fromCache, err := uc.Search(context.Background(), "東京湾", 3)
	require.NoError(t, err)
	assert.True(t, fromCache)
	assert.Equal(t, first, second)
	assert.Len(t, maps.queries, 1)
}

func TestSearch_Errors(t *testing.T) {
	boom := errors.New("boom")
	cache := newMemCache()
	_, _, err := NewLocationUsecase(&stubMaps{err: boom}, cache).Search(context.Background(), "東京湾", 10)
	require.ErrorIs(t, err, boom)
	assert.Empty(t, cache.data, "失敗はキャッシュに書かない")

	// 前後の空白を除くと2文字に満たない語は、上流に送らず失敗にする。
	maps := &stubMaps{}
	_, _, err = NewLocationUsecase(maps, cache).Search(context.Background(), " 海 ", 10)
	require.Error(t, err)
	assert.Empty(t, maps.queries)
}

func TestSearch_ErrorOmitsSearchTerm(t *testing.T) {
	upstream := errors.New("upstream down")

	_, _, err := NewLocationUsecase(&stubMaps{err: upstream}, newMemCache()).Search(context.Background(), "dummyplace", 10)

	require.ErrorIs(t, err, upstream)
	assert.NotContains(t, err.Error(), "dummyplace")
}
