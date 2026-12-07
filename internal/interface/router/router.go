package router

import (
	"log/slog"
	"net/http"
	"runtime/debug"

	"github.com/gin-gonic/gin"
	"github.com/kazumadev619-dev/fishing-api/internal/interface/handler"
	"github.com/kazumadev619-dev/fishing-api/internal/interface/middleware"
	jwtutil "github.com/kazumadev619-dev/fishing-api/pkg/jwtutil"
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

func New(handlers *Handlers, jwtManager *jwtutil.Manager, internalTokenSecret string) *gin.Engine {
	r := gin.New()
	r.Use(middleware.Tracing()...)
	// クエリには verify-email の token などが入るので、ログにはパスまでしか出さない。
	r.Use(gin.LoggerWithConfig(gin.LoggerConfig{SkipQueryString: true}))
	// gin.Recovery は要求行をクエリごとダンプするので、出力先を nil にして自分で出す。
	r.Use(gin.CustomRecoveryWithWriter(nil, logPanic))
	// 末尾スラッシュの転送は、デバッグモードで転送先の URL をクエリごと出す。
	r.RedirectTrailingSlash = false

	r.GET("/health", handler.HealthCheck)
	// weather・tide・scores・ports は Next が中継するルート。内部トークンはクエリの検証より先に確かめる。
	relay := r.Group("", middleware.InternalToken(internalTokenSecret))
	handler.RegisterOpenAPI(relay, handlers.Weather, handlers.Tide, handlers.Score, handlers.Port)

	api := r.Group("/api")
	{
		authGroup := api.Group("/auth")
		{
			authGroup.POST("/register", handlers.Auth.Register)
			authGroup.POST("/login", handlers.Auth.Login)
			authGroup.POST("/refresh", handlers.Auth.RefreshToken)
			authGroup.GET("/verify-email", handlers.Auth.VerifyEmail)
		}

		api.GET("/locations/search", handlers.Location.Search)

		protected := api.Group("").Use(middleware.JWTAuth(jwtManager))
		{
			protected.GET("/favorites", handlers.Favorite.GetList)
			protected.POST("/favorites", handlers.Favorite.Add)
			protected.DELETE("/favorites/:id", handlers.Favorite.Delete)
		}
	}

	return r
}
