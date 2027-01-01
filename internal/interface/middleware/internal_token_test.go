package middleware

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testInternalSecret = "test-internal-token-secret-32byte"

func TestInternalToken(t *testing.T) {
	userID := uuid.New()
	now := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC) // synctest の中の時刻はここで止まる
	claims := func(mod func(jwt.MapClaims)) jwt.MapClaims {
		c := jwt.MapClaims{
			"iss": "fishing-app",
			"aud": "fishing-api",
			"sub": userID.String(),
			"iat": now.Unix(),
			"exp": now.Add(time.Minute).Unix(),
		}
		if mod != nil {
			mod(c)
		}
		return c
	}
	sign := func(method jwt.SigningMethod, key any, c jwt.MapClaims) string {
		s, err := jwt.NewWithClaims(method, c).SignedString(key)
		require.NoError(t, err)
		return s
	}
	hs256 := func(mod func(jwt.MapClaims)) string {
		return sign(jwt.SigningMethodHS256, []byte(testInternalSecret), claims(mod))
	}
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	tests := []struct {
		name  string
		token string
		want  int
		// reason は 401 のときにログへ出る理由。
		reason string
	}{
		{name: "正しいトークン", token: hs256(nil), want: http.StatusOK},
		{name: "ヘッダー無し", token: "", want: http.StatusUnauthorized, reason: "missing_token"},
		{name: "JWT でない", token: "not-a-jwt", want: http.StatusUnauthorized, reason: "malformed"},
		{
			name:  "署名の誤り",
			token: sign(jwt.SigningMethodHS256, []byte("another-secret-another-secret-32b"), claims(nil)),
			want:  http.StatusUnauthorized, reason: "bad_signature_or_alg",
		},
		// 時計ずれの余裕は5秒。ちょうど5秒過ぎたら断る。
		{
			name:  "期限切れ",
			token: hs256(func(c jwt.MapClaims) { c["exp"] = now.Add(-5 * time.Second).Unix() }),
			want:  http.StatusUnauthorized, reason: "expired",
		},
		{
			name:  "期限切れでも時計ずれの余裕の内",
			token: hs256(func(c jwt.MapClaims) { c["exp"] = now.Add(-4 * time.Second).Unix() }),
			want:  http.StatusOK,
		},
		{name: "nbf が1分先", token: hs256(func(c jwt.MapClaims) { c["nbf"] = now.Add(time.Minute).Unix() }), want: http.StatusUnauthorized, reason: "not_valid_yet"},
		{name: "exp 無し", token: hs256(func(c jwt.MapClaims) { delete(c, "exp") }), want: http.StatusUnauthorized, reason: "missing_claim"},
		{name: "aud の誤り", token: hs256(func(c jwt.MapClaims) { c["aud"] = "other" }), want: http.StatusUnauthorized, reason: "bad_audience"},
		{name: "aud 無し", token: hs256(func(c jwt.MapClaims) { delete(c, "aud") }), want: http.StatusUnauthorized, reason: "missing_claim"},
		{name: "iss の誤り", token: hs256(func(c jwt.MapClaims) { c["iss"] = "other" }), want: http.StatusUnauthorized, reason: "bad_issuer"},
		{name: "iss 無し", token: hs256(func(c jwt.MapClaims) { delete(c, "iss") }), want: http.StatusUnauthorized, reason: "missing_claim"},
		{name: "sub が空", token: hs256(func(c jwt.MapClaims) { c["sub"] = "" }), want: http.StatusUnauthorized, reason: "bad_subject"},
		{name: "sub 無し", token: hs256(func(c jwt.MapClaims) { delete(c, "sub") }), want: http.StatusUnauthorized, reason: "bad_subject"},
		{name: "sub が UUID でない", token: hs256(func(c jwt.MapClaims) { c["sub"] = "abc" }), want: http.StatusUnauthorized, reason: "bad_subject"},
		{
			name:  "alg none",
			token: sign(jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, claims(nil)),
			want:  http.StatusUnauthorized, reason: "bad_signature_or_alg",
		},
		{name: "alg RS256", token: sign(jwt.SigningMethodRS256, rsaKey, claims(nil)), want: http.StatusUnauthorized, reason: "bad_signature_or_alg"},
		{
			name:  "alg HS512（同じ鍵）",
			token: sign(jwt.SigningMethodHS512, []byte(testInternalSecret), claims(nil)),
			want:  http.StatusUnauthorized, reason: "bad_signature_or_alg",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			r := gin.New()
			r.Use(InternalToken(testInternalSecret))
			r.GET("/relay", func(c *gin.Context) {
				assert.Equal(t, userID, c.MustGet("userID"))
				// gin.Recovery のダンプに残らないように、検証後はヘッダーを消す。
				assert.Empty(t, c.GetHeader(InternalTokenHeader))
				c.Status(http.StatusOK)
			})

			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/relay", nil)
			if tt.token != "" {
				req.Header.Set("X-Internal-Token", tt.token)
			}
			var logs bytes.Buffer
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(prev) })

			rec := httptest.NewRecorder()
			synctest.Test(t, func(*testing.T) { r.ServeHTTP(rec, req) })

			assert.Equal(t, tt.want, rec.Code)
			assert.Empty(t, req.Header.Get("X-Internal-Token"))
			if tt.want == http.StatusUnauthorized {
				assert.JSONEq(t, `{"error":"invalid or missing internal token","code":"UNAUTHORIZED","status":401}`, rec.Body.String())
				assert.Contains(t, logs.String(), `"reason":"`+tt.reason+`"`)
			} else {
				assert.Empty(t, logs.String())
			}
			// トークン（の各部分）と鍵はログに出さない。
			assert.NotContains(t, logs.String(), testInternalSecret)
			for _, part := range strings.Split(tt.token, ".") {
				if part != "" {
					assert.NotContains(t, logs.String(), part)
				}
			}
		})
	}
}
