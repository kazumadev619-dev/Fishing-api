package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kazumadev619-dev/fishing-api/config"
)

func newTestRouter(t *testing.T) *gin.Engine {
	t.Helper()
	cfg := &config.Config{}
	cfg.InternalToken.Secret = "test-internal-token-secret-32bytes"
	r, err := newRouter(cfg, nil, nil)
	require.NoError(t, err)
	return r
}

// /health のほかは、どのルートも InternalToken が 401 を返す。
func TestNewRouter_RoutesRequireInternalToken(t *testing.T) {
	r := newTestRouter(t)
	param := regexp.MustCompile(`[:*][^/]+`)

	checked := 0
	for _, route := range r.Routes() {
		if route.Method == http.MethodGet && route.Path == "/health" {
			continue
		}
		checked++
		t.Run(route.Method+" "+route.Path, func(t *testing.T) {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), route.Method, param.ReplaceAllString(route.Path, "__test_param__"), nil))

			assert.Equal(t, http.StatusUnauthorized, w.Code)
			// JWTAuth の 401 と区別する。
			assert.Contains(t, w.Body.String(), "invalid or missing internal token")
		})
	}
	require.NotZero(t, checked, "確かめるルートがない")
}

// ADR 0006 のとおり、次のルートはまだ使わないので登録しない。
// /api/favorites は段6（#30）で Next と同じ入出力に作り直すまで、/api/auth/* は段9（#33）で作り直すまで。
func TestNewRouter_DeferredRoutesAreNotRegistered(t *testing.T) {
	r := newTestRouter(t)
	for _, tt := range []struct{ method, path string }{
		{http.MethodPost, "/api/auth/login"},
		{http.MethodGet, "/api/favorites"},
	} {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), tt.method, tt.path, nil))

			assert.Equal(t, http.StatusNotFound, w.Code)
		})
	}
}

func TestNewRouter_AccessLogUsesRemoteAddr(t *testing.T) {
	var logs bytes.Buffer
	out := gin.DefaultWriter
	t.Cleanup(func() { gin.DefaultWriter = out })
	gin.DefaultWriter = &logs

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/health", nil)
	req.RemoteAddr = "192.0.2.10:1234"
	req.Header.Set("X-Forwarded-For", "198.51.100.20")
	newTestRouter(t).ServeHTTP(httptest.NewRecorder(), req)

	assert.Regexp(t, `\| +192\.0\.2\.10 \|.*"/health"`, logs.String())
	assert.NotContains(t, logs.String(), "198.51.100.20")
}
