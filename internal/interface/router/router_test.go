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
func buildRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	handlers := &Handlers{
		Auth:     handler.NewAuthHandler(nil),
		Weather:  handler.NewWeatherHandler(nil, false),
		Tide:     handler.NewTideHandler(nil),
		Score:    handler.NewScoreHandler(nil, false),
		Port:     handler.NewPortHandler(nil),
		Location: handler.NewLocationHandler(nil, false),
		Favorite: handler.NewFavoriteHandler(nil),
	}
	jwtManager := jwtutil.NewManager("access-secret", "refresh-secret")
	return New(handlers, jwtManager, testInternalSecret)
}

func TestNew_RegistersAllRoutes(t *testing.T) {
	r := buildRouter()

	got := make(map[string]bool)
	for _, ri := range r.Routes() {
		got[ri.Method+" "+ri.Path] = true
	}

	want := []string{
		"GET /health",
		"POST /api/auth/register",
		"POST /api/auth/login",
		"POST /api/auth/refresh",
		"GET /api/auth/verify-email",
		"GET /api/weather",
		"GET /api/conditions/tide",
		"GET /api/scores",
		"GET /api/ports",
		"GET /api/locations/search",
		"GET /api/favorites",
		"POST /api/favorites",
		"DELETE /api/favorites/:id",
	}
	for _, route := range want {
		assert.True(t, got[route], "route %q should be registered", route)
	}
	assert.Len(t, r.Routes(), len(want), "登録ルート数が想定と一致すること")
}

func TestNew_HealthEndpoint(t *testing.T) {
	r := buildRouter()

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/health", nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestNew_ProtectedRouteRequiresAuth(t *testing.T) {
	r := buildRouter()

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/favorites", nil)
	r.ServeHTTP(w, req)

	// JWT ミドルウェアがトークン無しのリクエストを 401 で弾くこと
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

// 中継ルートは、クエリの 400 や API キー未設定の 503 より先に 401 を返す。
// buildRouter の weather は API キー未設定なので、トークンが正しければ 503 になる。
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
		{name: "weather: API キー未設定の 503 より先に 401", url: "/api/weather?lat=35.68&lon=139.69", want: http.StatusUnauthorized},
		{name: "weather: クエリ欠落より先に 401", url: "/api/weather", want: http.StatusUnauthorized},
		{name: "tide: クエリ欠落の 400 より先に 401", url: "/api/conditions/tide", want: http.StatusUnauthorized},
		{name: "tide: 形の誤りの 400 より先に 401", url: "/api/conditions/tide?prefectureCode=x&portCode=2", want: http.StatusUnauthorized},
		{name: "search: 未設定の 503 より先に 401", url: "/api/locations/search?q=ab", want: http.StatusUnauthorized},
		{name: "ports: トークンが無ければ 401", url: "/api/ports", want: http.StatusUnauthorized},
		{name: "weather: 正しいトークンならハンドラに届く", url: "/api/weather", token: valid, want: http.StatusServiceUnavailable},
		{name: "tide: 正しいトークンならハンドラに届く", url: "/api/conditions/tide", token: valid, want: http.StatusBadRequest},
	}

	r := buildRouter()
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
