package main

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/kazumadev619-dev/fishing-api/config"
	"github.com/kazumadev619-dev/fishing-api/internal/infrastructure/cache"
	infradb "github.com/kazumadev619-dev/fishing-api/internal/infrastructure/db"
	"github.com/kazumadev619-dev/fishing-api/internal/infrastructure/email"
	"github.com/kazumadev619-dev/fishing-api/internal/infrastructure/external"
	"github.com/kazumadev619-dev/fishing-api/internal/interface/handler"
	"github.com/kazumadev619-dev/fishing-api/internal/interface/router"
	"github.com/kazumadev619-dev/fishing-api/internal/usecase/auth"
	"github.com/kazumadev619-dev/fishing-api/internal/usecase/favorite"
	"github.com/kazumadev619-dev/fishing-api/internal/usecase/location"
	"github.com/kazumadev619-dev/fishing-api/internal/usecase/port"
	"github.com/kazumadev619-dev/fishing-api/internal/usecase/score"
	"github.com/kazumadev619-dev/fishing-api/internal/usecase/tide"
	"github.com/kazumadev619-dev/fishing-api/internal/usecase/weather"
	"github.com/kazumadev619-dev/fishing-api/pkg/jwtutil"
)

// scoreTimeout は /api/scores 1件に掛ける期限。上流の1回 10 秒・リトライ 3 回（外部クライアント）より長く、超えたら 504 にする。
const scoreTimeout = 45 * time.Second

// jwtManagerAdapter は *jwtutil.Manager を auth.JWTManager インターフェースに適合させる
type jwtManagerAdapter struct{ m *jwtutil.Manager }

func (a *jwtManagerAdapter) GenerateAccessToken(userID uuid.UUID) (string, error) {
	token, err := a.m.GenerateAccessToken(userID)
	if err != nil {
		return "", fmt.Errorf("adapter: generate access token: %w", err)
	}
	return token, nil
}

func (a *jwtManagerAdapter) GenerateRefreshToken(userID uuid.UUID) (string, error) {
	token, err := a.m.GenerateRefreshToken(userID)
	if err != nil {
		return "", fmt.Errorf("adapter: generate refresh token: %w", err)
	}
	return token, nil
}

func (a *jwtManagerAdapter) ValidateRefreshToken(tokenStr string) (uuid.UUID, error) {
	claims, err := a.m.ValidateRefreshToken(tokenStr)
	if err != nil {
		return uuid.Nil, fmt.Errorf("validating refresh token: %w", err)
	}
	return claims.UserID, nil
}

func main() {
	logger := slog.New(traceHandler{slog.NewJSONHandler(os.Stdout, nil)})
	slog.SetDefault(logger)

	if err := run(); err != nil {
		slog.Error("server fatal error", "error", err)
		os.Exit(1)
	}
}

// newRouter は依存を組み立てて、ルーターを返す。
func newRouter(cfg *config.Config, db *sql.DB, cacheClient *cache.CacheClient) (*gin.Engine, error) {
	// JWT
	jwtManager := jwtutil.NewManager(cfg.JWT.AccessSecret, cfg.JWT.RefreshSecret)

	// Repositories
	userRepo := infradb.NewUserRepository(db)
	tokenRepo := infradb.NewVerificationTokenRepository(db)
	favoriteRepo := infradb.NewFavoriteRepository(db)
	portRepo := infradb.NewPortRepository(db)

	// External clients
	weatherClient := external.NewWeatherClient(cfg.External.OpenWeatherAPIKey)
	tideClient := external.NewTideClient()
	mapsClient := external.NewMapsClient(cfg.External.GoogleMapsAPIKey)
	emailClient := email.NewEmailClient(cfg.Email.ResendAPIKey, cfg.Email.FromAddress)

	// Usecases
	authUC := auth.NewAuthUsecase(userRepo, tokenRepo, emailClient, &jwtManagerAdapter{m: jwtManager}, cfg.Server.AppBaseURL)
	weatherUC := weather.NewWeatherUsecase(weatherClient, cacheClient)
	tideUC := tide.NewTideUsecase(tideClient, cacheClient)
	scoreUC := score.NewScoreUsecase(weatherUC, tideUC, cacheClient, scoreTimeout)
	locationUC := location.NewLocationUsecase(mapsClient, cacheClient)
	portUC := port.NewPortUsecase(portRepo)
	favoriteUC := favorite.NewFavoriteUsecase(favoriteRepo)

	// Handlers
	handlers := &router.Handlers{
		Auth:     handler.NewAuthHandler(authUC),
		Weather:  handler.NewWeatherHandler(weatherUC, cfg.External.OpenWeatherAPIKey != ""),
		Tide:     handler.NewTideHandler(tideUC),
		Score:    handler.NewScoreHandler(scoreUC, cfg.External.OpenWeatherAPIKey != ""),
		Port:     handler.NewPortHandler(portUC),
		Location: handler.NewLocationHandler(locationUC, cfg.External.GoogleMapsAPIKey != ""),
		Favorite: handler.NewFavoriteHandler(favoriteUC),
	}

	r, err := router.New(handlers, jwtManager, cfg.InternalToken.Secret)
	if err != nil {
		return nil, fmt.Errorf("building router: %w", err)
	}
	return r, nil
}

func closeDB(db *sql.DB) {
	if err := db.Close(); err != nil {
		slog.Error("failed to close db", "error", err)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("loading config: %w", err)
	}

	// SIGTERM（k8s のロールアウト）か SIGINT で ctx を取り消す。
	// 取り消したら通知を解除し、2 回目のシグナルではすぐ終了できるようにする。
	ctx, stop := signal.NotifyContext(context.Background(),
		os.Interrupt, syscall.SIGTERM)
	defer stop()
	context.AfterFunc(ctx, stop)

	shutdownTelemetry, err := setupTelemetry(ctx)
	if err != nil {
		return fmt.Errorf("setting up telemetry: %w", err)
	}
	defer flushTelemetry(ctx, shutdownTelemetry)

	pool, err := infradb.NewPool(ctx, cfg.Database.URL)
	if err != nil {
		return fmt.Errorf("connecting to database: %w", err)
	}
	defer pool.Close()

	db := stdlib.OpenDBFromPool(pool)
	defer closeDB(db)

	cacheClient, err := cache.NewCacheClient(ctx, cfg.Redis.URL)
	if err != nil {
		return fmt.Errorf("creating redis client: %w", err)
	}

	r, err := newRouter(cfg, db, cacheClient)
	if err != nil {
		return fmt.Errorf("creating router: %w", err)
	}

	srv := newServer(":"+cfg.Server.Port, r)
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", srv.Addr)
	if err != nil {
		return fmt.Errorf("listening on %s: %w", srv.Addr, err)
	}

	slog.Info("server starting", "port", cfg.Server.Port)
	if err := serve(ctx, srv, ln, shutdownTimeout); err != nil {
		return fmt.Errorf("running server: %w", err)
	}
	slog.Info("server stopped")
	return nil
}
