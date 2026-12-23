package router

import (
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kazumadev619-dev/fishing-api/internal/interface/handler"
	"github.com/kazumadev619-dev/fishing-api/internal/interface/middleware"
	jwtutil "github.com/kazumadev619-dev/fishing-api/pkg/jwtutil"
	"go.opentelemetry.io/otel/trace"
)

type Handlers struct {
	Auth     *handler.AuthHandler
	Weather  *handler.WeatherHandler
	Tide     *handler.TideHandler
	Score    *handler.ScoreHandler
	Port     *handler.PortHandler
	Location *handler.LocationHandler
	Favorite *handler.FavoriteHandler
}

func logPanic(c *gin.Context, rec any) {
	slog.ErrorContext(c.Request.Context(), "panic recovered",
		"method", c.Request.Method, "path", c.Request.URL.Path, "panic", rec, "stack", string(debug.Stack()))
	c.AbortWithStatus(http.StatusInternalServerError)
}

// accessLog は gin の既定のアクセスログ（defaultLogFormatter は非公開なので写し）の行末に、trace_id を足す。
// トレースが無効なら、行は既定と同じ。
// shortcut: gin の既定の形式が変わっても追従しない。gin が接尾辞を足す口を出したら写しをやめる。
func accessLog(p gin.LogFormatterParams) string {
	var statusColor, methodColor, resetColor, latencyColor string
	if p.IsOutputColor() {
		statusColor, methodColor, resetColor, latencyColor = p.StatusCodeColor(), p.MethodColor(), p.ResetColor(), p.LatencyColor()
	}
	switch {
	case p.Latency > time.Minute:
		p.Latency = p.Latency.Truncate(10 * time.Second)
	case p.Latency > time.Second:
		p.Latency = p.Latency.Truncate(10 * time.Millisecond)
	case p.Latency > time.Millisecond:
		p.Latency = p.Latency.Truncate(10 * time.Microsecond)
	}
	var traceID string
	if sc := trace.SpanContextFromContext(p.Request.Context()); sc.IsValid() {
		traceID = " trace_id=" + sc.TraceID().String()
	}
	// ErrorMessage は自分の改行で終わるので、trace_id はその前に置く。
	return fmt.Sprintf("[GIN] %v |%s %3d %s|%s %8v %s| %15s |%s %-7s %s %#v%s\n%s",
		p.TimeStamp.Format("2006/01/02 - 15:04:05"),
		statusColor, p.StatusCode, resetColor,
		latencyColor, p.Latency, resetColor,
		p.ClientIP,
		methodColor, p.Method, resetColor,
		p.Path,
		traceID,
		p.ErrorMessage,
	)
}

func New(handlers *Handlers, jwtManager *jwtutil.Manager, internalTokenSecret string) (*gin.Engine, error) {
	r := gin.New()
	// アクセスログの送信元を、常に接続元の IP にする。
	if err := r.SetTrustedProxies(nil); err != nil {
		return nil, fmt.Errorf("setting trusted proxies: %w", err)
	}
	r.Use(middleware.Tracing()...)
	// クエリには地点の検索語などが入るので、ログにはパスまでしか出さない。
	r.Use(gin.LoggerWithConfig(gin.LoggerConfig{SkipQueryString: true, Formatter: accessLog}))
	// gin.Recovery は要求行をクエリごとダンプするので、出力先を nil にして自分で出す。
	r.Use(gin.CustomRecoveryWithWriter(nil, logPanic))
	// 末尾スラッシュの転送は、デバッグモードで転送先の URL をクエリごと出す。
	r.RedirectTrailingSlash = false

	r.GET("/health", handler.HealthCheck)
	// weather・tide・scores・ports・locations/search は Next が中継するルート。内部トークンはクエリの検証より先に確かめる。
	relay := r.Group("", middleware.InternalToken(internalTokenSecret))
	handler.RegisterOpenAPI(relay, handlers.Weather, handlers.Tide, handlers.Score, handlers.Port, handlers.Location)

	// ADR 0006 のとおり、次のルートはまだ使わないので登録しない。
	// /api/favorites は段6（#30）で Next と同じ入出力に作り直すまで、/api/auth/* は段9（#33）で作り直すまで。
	return r, nil
}
