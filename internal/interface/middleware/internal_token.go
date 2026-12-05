package middleware

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

// InternalTokenHeader は Next が内部トークンを入れるヘッダー。
// ユーザー用の JWTAuth（Authorization: Bearer）と取り違えないように分ける。
const InternalTokenHeader = "X-Internal-Token"

// InternalToken は Next（BFF）が署名した短命の内部トークンを検証し、
// user.id（sub）を "userID" として gin.Context に入れる（ADR 0006）。
func InternalToken(secret string) gin.HandlerFunc {
	key := []byte(secret)
	parser := jwt.NewParser(
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer("fishing-app"),
		jwt.WithAudience("fishing-api"),
		jwt.WithExpirationRequired(),
	)

	return func(c *gin.Context) {
		var claims jwt.RegisteredClaims
		_, err := parser.ParseWithClaims(c.GetHeader(InternalTokenHeader), &claims,
			func(*jwt.Token) (any, error) { return key, nil })
		// gin.Recovery は Authorization 以外のヘッダーを伏せずにダンプするので、読んだら消す。
		c.Request.Header.Del(InternalTokenHeader)

		var userID uuid.UUID
		if err == nil {
			userID, err = uuid.Parse(claims.Subject) // 空の sub もここで弾く（users.id は UUID）
		}
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"error":  "invalid or missing internal token",
				"code":   "UNAUTHORIZED",
				"status": http.StatusUnauthorized,
			})
			return
		}

		c.Set("userID", userID)
		c.Next()
	}
}
