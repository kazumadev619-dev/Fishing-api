package external

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/kazumadev619-dev/fishing-api/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 回数の上限とキーの拒否は、どのサービスでもやり直さない。
// エラー文（ログに出る）からサービスとステータスが分かり、上流が本文にキーを書き戻してもキーは出ない。
func TestClients_回数の上限とキーの拒否(t *testing.T) {
	services := []struct {
		name  string
		fetch func(t *testing.T, srv *httptest.Server) error
	}{
		{"openweathermap current", func(t *testing.T, srv *httptest.Server) error {
			_, err := newWeatherClientWithHTTPClient(sentinel, srv.URL, srv.Client()).FetchCurrent(t.Context(), 35, 139, "metric")
			return err
		}},
		{"openweathermap forecast", func(t *testing.T, srv *httptest.Server) error {
			_, err := newWeatherClientWithHTTPClient(sentinel, srv.URL, srv.Client()).FetchForecast(t.Context(), 35, 139, "metric")
			return err
		}},
		{"tide736", func(t *testing.T, srv *httptest.Server) error {
			_, err := newTideClientWithHTTPClient(srv.URL, srv.Client()).FetchTideData(t.Context(), "13", "2", "2026-11-27", "week")
			return err
		}},
		{"maps API", func(t *testing.T, srv *httptest.Server) error {
			_, err := newMapsClientWithHTTPClient(sentinel, srv.URL, srv.Client()).SearchLocations(t.Context(), "静岡", 10)
			return err
		}},
	}
	kinds := []struct {
		status int
		kind   domain.UpstreamErrorKind
	}{
		{http.StatusTooManyRequests, domain.UpstreamRateLimited},
		{http.StatusUnauthorized, domain.UpstreamClientError},
		{http.StatusForbidden, domain.UpstreamClientError},
	}
	for _, s := range services {
		for _, k := range kinds {
			t.Run(s.name+" "+strconv.Itoa(k.status), func(t *testing.T) {
				var calls atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					calls.Add(1)
					w.WriteHeader(k.status)
					_, _ = w.Write([]byte(`{"message":"key ` + sentinel + ` was refused"}`))
				}))
				defer srv.Close()

				err := s.fetch(t, srv)

				var ue *domain.UpstreamError
				require.ErrorAs(t, err, &ue)
				assert.Equal(t, k.kind, ue.Kind)
				assert.Equal(t, k.status, ue.StatusCode)
				assert.False(t, ue.Retryable)
				assert.Equal(t, int32(1), calls.Load())
				assert.ErrorContains(t, err, s.name+": ")
				if s.name != "tide736" { // 潮汐のサービスはキーを使わない
					assert.NotContains(t, err.Error(), sentinel)
				}
			})
		}
	}
}
