package middleware

import (
	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin"
)

const rawQueryKey = "tracing.rawQuery"

// Tracing は otelgin でサーバーのスパンを作る。
// otelgin は url.query を記録する（verify-email の token も載る）ので、クエリを外して渡し、直後に戻す。
func Tracing() []gin.HandlerFunc {
	hide := func(c *gin.Context) {
		c.Set(rawQueryKey, c.Request.URL.RawQuery)
		setRawQuery(c, "")
	}
	restore := func(c *gin.Context) { setRawQuery(c, c.GetString(rawQueryKey)) }
	return []gin.HandlerFunc{hide, otelgin.Middleware("fishing-api"), restore}
}

// setRawQuery は元の URL を書き換えず、複製に差し替える。
func setRawQuery(c *gin.Context, q string) {
	r := c.Request.Clone(c.Request.Context())
	r.URL.RawQuery = q
	c.Request = r
}
