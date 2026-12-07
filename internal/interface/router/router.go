package router

import (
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

func New(handlers *Handlers, jwtManager *jwtutil.Manager, internalTokenSecret string) *gin.Engine {
	r := gin.New()
	r.Use(middleware.Tracing()...)
	r.Use(gin.Logger())
	r.Use(gin.Recovery())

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
