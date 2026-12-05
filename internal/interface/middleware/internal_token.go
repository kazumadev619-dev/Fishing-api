package middleware

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

// InternalTokenHeader は Next が内部トークンを入れるヘッダー。
// ユーザー用の JWTAuth（Authorization: Bearer）と取り違えないように分ける。
const InternalTokenHeader = "X-Internal-Token"

// internalTokenLeeway は Next と Go の時計ずれを許す幅。
const internalTokenLeeway = 5 * time.Second

// InternalToken は Next（BFF）が署名した短命の内部トークンを検証し、
// user.id（sub）を "userID" として gin.Context に入れる（ADR 0006）。
func InternalToken(secret string) gin.HandlerFunc {
	key := []byte(secret)
	parser := jwt.NewParser(
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer("fishing-app"),
		jwt.WithAudience("fishing-api"),
		jwt.WithExpirationRequired(),
		jwt.WithLeeway(internalTokenLeeway),
	)

	return func(c *gin.Context) {
		token := c.GetHeader(InternalTokenHeader)
		var claims jwt.RegisteredClaims
		_, err := parser.ParseWithClaims(token, &claims,
			func(*jwt.Token) (any, error) { return key, nil })
		// gin.Recovery は Authorization 以外のヘッダーを伏せずにダンプするので、読んだら消す。
		c.Request.Header.Del(InternalTokenHeader)

		var userID uuid.UUID
		if err == nil {
			userID, err = uuid.Parse(claims.Subject) // 空の sub もここで弾く（users.id は UUID）
		}
		if err != nil {
			slog.WarnContext(c.Request.Context(), "internal token rejected",
				"path", c.FullPath(), "reason", internalTokenRejectReason(token, err))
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

// internalTokenRejectReason はログに出す固定の理由を返す。
// err の文言はトークン由来の値（alg など）を含むことがあるので、そのまま出さない。
func internalTokenRejectReason(token string, err error) string {
	switch {
	case token == "":
		return "missing_token"
	case errors.Is(err, jwt.ErrTokenMalformed):
		return "malformed"
	case errors.Is(err, jwt.ErrTokenSignatureInvalid), errors.Is(err, jwt.ErrTokenUnverifiable):
		return "bad_signature_or_alg"
	case errors.Is(err, jwt.ErrTokenRequiredClaimMissing):
		return "missing_claim"
	case errors.Is(err, jwt.ErrTokenExpired):
		return "expired"
	case errors.Is(err, jwt.ErrTokenNotValidYet):
		return "not_valid_yet"
	case errors.Is(err, jwt.ErrTokenInvalidAudience):
		return "bad_audience"
	case errors.Is(err, jwt.ErrTokenInvalidIssuer):
		return "bad_issuer"
	case errors.Is(err, jwt.ErrTokenInvalidClaims):
		return "invalid_claims"
	default:
		// 署名と claims は通り、sub が UUID でない。
		return "bad_subject"
	}
}
