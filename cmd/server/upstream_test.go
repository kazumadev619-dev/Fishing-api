package main

import (
	"cmp"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kazumadev619-dev/fishing-api/config"
	"github.com/kazumadev619-dev/fishing-api/internal/infrastructure/cache"
)

// guardedTransport は送り先と API キーを記録し、allow のほかには送らず 400（やり直しの無い失敗）を返す。
// 接続先の差し替えが壊れても、テストが本物の外部サービスにつながらないようにする。
type guardedTransport struct {
	base  http.RoundTripper
	allow string
	sent  []string
}

func (g *guardedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	origin, q := r.URL.Scheme+"://"+r.URL.Host, r.URL.Query()
	g.sent = append(g.sent, origin+r.URL.Path+" "+q.Get("appid")+q.Get("key"))
	if origin == g.allow {
		return g.base.RoundTrip(r)
	}
	return &http.Response{StatusCode: http.StatusBadRequest, Body: io.NopCloser(strings.NewReader("{}")), Request: r}, nil
}

// 環境変数からルーターまでを通し、天気・潮汐・地図の要求がどこへ、どのキーで送られるかを確かめる。
func TestUpstreamBaseURL(t *testing.T) {
	const testdata = "../../internal/infrastructure/external/testdata/"
	stub := http.NewServeMux()
	serve := func(path, file string) {
		stub.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, testdata+file) })
	}
	serve("/data/2.5/weather", "owm_current.json")
	serve("/data/2.5/forecast", "owm_forecast.json")
	serve("/api/get_tide.php", "tide736_week.json")
	stub.HandleFunc("/maps/api/geocode/json", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"status":"ZERO_RESULTS","results":[]}`)
	})
	srv := httptest.NewServer(stub)
	t.Cleanup(srv.Close)

	routes := []struct{ name, target, production, path, key string }{
		{"天気", "/api/weather?lat=35&lon=139&type=current", "https://api.openweathermap.org", "/data/2.5/weather", "test-openweather"},
		{"天気の予報", "/api/weather?lat=35&lon=139&type=forecast", "https://api.openweathermap.org", "/data/2.5/forecast", "test-openweather"},
		{"潮汐", "/api/conditions/tide?prefectureCode=13&portCode=2", "https://tide736.net", "/api/get_tide.php", ""},
		{"地図", "/api/locations/search?q=shizuoka", "https://maps.googleapis.com", "/maps/api/geocode/json", "test-google-maps"},
	}
	for _, tt := range []struct{ name, baseURL string }{
		{"未設定なら本番の URL", ""}, // config は空と未設定を区別しない
		{"設定するとスタブに届く", srv.URL},
	} {
		t.Run(tt.name, func(t *testing.T) {
			setRunEnv(t, "postgres://unused", "0")
			t.Setenv("UPSTREAM_BASE_URL", tt.baseURL)
			guard := &guardedTransport{base: http.DefaultTransport, allow: tt.baseURL}
			http.DefaultTransport = guard
			t.Cleanup(func() { http.DefaultTransport = guard.base })

			cfg, err := config.Load()
			require.NoError(t, err)
			cacheClient, err := cache.NewCacheClient(t.Context(), cfg.Redis.URL)
			require.NoError(t, err)
			r, err := newRouter(cfg, nil, cacheClient)
			require.NoError(t, err)
			token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
				"iss": "fishing-app", "aud": "fishing-api", "sub": uuid.NewString(), "exp": time.Now().Add(time.Minute).Unix(),
			}).SignedString([]byte(cfg.InternalToken.Secret))
			require.NoError(t, err)

			for _, route := range routes {
				t.Run(route.name, func(t *testing.T) {
					guard.sent = nil
					req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, route.target, nil)
					req.Header.Set("X-Internal-Token", token)
					w := httptest.NewRecorder()
					r.ServeHTTP(w, req)

					assert.Equal(t, []string{cmp.Or(tt.baseURL, route.production) + route.path + " " + route.key}, guard.sent)
					if tt.baseURL != "" {
						assert.Equal(t, http.StatusOK, w.Code)
					}
				})
			}
		})
	}
}

func TestRun_StopsWithNonLoopbackUpstream(t *testing.T) {
	setRunEnv(t, "postgres://test:test@"+closedAddr+"/testdb?sslmode=disable", "0")
	t.Setenv("UPSTREAM_BASE_URL", "http://localhost.example.com")

	assert.ErrorContains(t, run(), "loading config: UPSTREAM_BASE_URL must be")
}
