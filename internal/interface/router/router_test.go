package router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/kazumadev619-dev/fishing-api/internal/interface/handler"
	jwtutil "github.com/kazumadev619-dev/fishing-api/pkg/jwtutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testInternalSecret = "test-internal-token-secret-32byte"

// buildRouter はルート登録の検証用に最小構成のルーターを組み立てる。
// 各ハンドラーは usecase に依存せずルート登録のみ検証するため nil 依存で生成する。
func buildRouter(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	handlers := &Handlers{
		Auth:     handler.NewAuthHandler(nil),
		Weather:  handler.NewWeatherHandler(nil),
		Tide:     handler.NewTideHandler(nil),
		Score:    handler.NewScoreHandler(nil),
		Port:     handler.NewPortHandler(nil),
		Location: handler.NewLocationHandler(nil),
		Favorite: handler.NewFavoriteHandler(nil),
	}
	jwtManager := jwtutil.NewManager("access-secret", "refresh-secret")
	r, err := New(handlers, jwtManager, testInternalSecret)
	require.NoError(t, err)
	return r
}

func TestNew_RegistersAllRoutes(t *testing.T) {
	r := buildRouter(t)

	got := make(map[string]bool)
	for _, ri := range r.Routes() {
		got[ri.Method+" "+ri.Path] = true
	}

	want := []string{
		"GET /health",
		"GET /api/weather",
		"GET /api/conditions/tide",
		"GET /api/scores",
		"GET /api/ports",
		"GET /api/locations/search",
	}
	for _, route := range want {
		assert.True(t, got[route], "route %q should be registered", route)
	}
	assert.Len(t, r.Routes(), len(want), "登録ルート数が想定と一致すること")
}

func TestNew_HealthEndpoint(t *testing.T) {
	r := buildRouter(t)

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/health", nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

// 中継ルートは、クエリの 400 より先に 401 を返す。
func TestNew_RelayRoutesRequireInternalToken(t *testing.T) {
	valid, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{
		Issuer:    "fishing-app",
		Audience:  jwt.ClaimStrings{"fishing-api"},
		Subject:   uuid.NewString(),
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Minute)),
		IssuedAt:  jwt.NewNumericDate(time.Now()),
	}).SignedString([]byte(testInternalSecret))
	require.NoError(t, err)

	tests := []struct {
		name  string
		url   string
		token string
		want  int
	}{
		{name: "weather: トークンが無ければ 401", url: "/api/weather?lat=35.68&lon=139.69", want: http.StatusUnauthorized},
		{name: "weather: クエリ欠落より先に 401", url: "/api/weather", want: http.StatusUnauthorized},
		{name: "tide: クエリ欠落の 400 より先に 401", url: "/api/conditions/tide", want: http.StatusUnauthorized},
		{name: "tide: 形の誤りの 400 より先に 401", url: "/api/conditions/tide?prefectureCode=x&portCode=2", want: http.StatusUnauthorized},
		{name: "tide: 日付の範囲の 400 より先に 401", url: "/api/conditions/tide?prefectureCode=13&portCode=2&date=2000-01-01", want: http.StatusUnauthorized},
		{name: "scores: 日付の範囲の 400 より先に 401", url: "/api/scores?lat=35&lon=139&prefectureCode=13&portCode=2&date=2000-01-01", want: http.StatusUnauthorized},
		{name: "scores: 番号の形の 400 より先に 401", url: "/api/scores?lat=35&lon=139&prefectureCode=02&portCode=2", want: http.StatusUnauthorized},
		{name: "search: トークンが無ければ 401", url: "/api/locations/search?q=ab", want: http.StatusUnauthorized},
		{name: "ports: トークンが無ければ 401", url: "/api/ports", want: http.StatusUnauthorized},
		{name: "weather: 正しいトークンならハンドラに届く", url: "/api/weather", token: valid, want: http.StatusBadRequest},
		{name: "tide: 正しいトークンならハンドラに届く", url: "/api/conditions/tide", token: valid, want: http.StatusBadRequest},
	}

	r := buildRouter(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, tt.url, nil)
			if tt.token != "" {
				req.Header.Set("X-Internal-Token", tt.token)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			assert.Equal(t, tt.want, w.Code, "body: %s", w.Body.String())
		})
	}
}
