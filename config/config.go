package config

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"strings"
)

type Config struct {
	Server   ServerConfig
	Database DatabaseConfig
	Redis    RedisConfig
	JWT      JWTConfig
	External ExternalConfig
	Email    EmailConfig

	InternalToken InternalTokenConfig
}

type ServerConfig struct {
	Port       string
	AppBaseURL string
}

type DatabaseConfig struct {
	URL string
}

type RedisConfig struct {
	URL string
}

type JWTConfig struct {
	AccessSecret  string
	RefreshSecret string
}

// InternalTokenConfig は Next から Go を呼ぶための内部トークンの設定（ADR 0006）。
type InternalTokenConfig struct {
	Secret string
}

// HS256 の鍵は出力長（32 バイト）以上にする（RFC 7518 3.2）。
const minInternalTokenSecretBytes = 32

type ExternalConfig struct {
	OpenWeatherAPIKey string
	GoogleMapsAPIKey  string
	// UpstreamBaseURL は天気・潮汐・地図の接続先をまとめて差し替える（E2E のスタブ用）。空なら本番の URL を使う。
	UpstreamBaseURL string
}

type EmailConfig struct {
	ResendAPIKey string
	FromAddress  string
}

func Load() (*Config, error) {
	cfg := &Config{
		Server: ServerConfig{
			Port:       getEnv("PORT", "8080"),
			AppBaseURL: getEnv("APP_BASE_URL", "http://localhost:3000"),
		},
		Database: DatabaseConfig{
			URL: os.Getenv("DATABASE_URL"),
		},
		Redis: RedisConfig{
			URL: getEnv("REDIS_URL", "redis://localhost:6379"),
		},
		JWT: JWTConfig{
			AccessSecret:  os.Getenv("JWT_ACCESS_SECRET"),
			RefreshSecret: os.Getenv("JWT_REFRESH_SECRET"),
		},
		External: ExternalConfig{
			OpenWeatherAPIKey: os.Getenv("OPENWEATHER_API_KEY"),
			GoogleMapsAPIKey:  os.Getenv("GOOGLE_MAPS_API_KEY"),
			UpstreamBaseURL:   os.Getenv("UPSTREAM_BASE_URL"),
		},
		Email: EmailConfig{
			ResendAPIKey: os.Getenv("RESEND_API_KEY"),
			FromAddress:  getEnv("EMAIL_FROM", "noreply@fishing-app.com"),
		},
		InternalToken: InternalTokenConfig{
			Secret: os.Getenv("INTERNAL_TOKEN_SECRET"),
		},
	}

	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func (c *Config) validate() error {
	required := []struct {
		key string
		val string
	}{
		{"DATABASE_URL", c.Database.URL},
		{"JWT_ACCESS_SECRET", c.JWT.AccessSecret},
		{"JWT_REFRESH_SECRET", c.JWT.RefreshSecret},
		{"INTERNAL_TOKEN_SECRET", c.InternalToken.Secret},
		{"OPENWEATHER_API_KEY", c.External.OpenWeatherAPIKey},
		{"GOOGLE_MAPS_API_KEY", c.External.GoogleMapsAPIKey},
	}
	for _, r := range required {
		if strings.TrimSpace(r.val) == "" {
			return fmt.Errorf("required environment variable not set: %s", r.key)
		}
	}
	if len(c.InternalToken.Secret) < minInternalTokenSecretBytes {
		return fmt.Errorf("INTERNAL_TOKEN_SECRET must be at least %d bytes", minInternalTokenSecretBytes)
	}
	if c.External.UpstreamBaseURL != "" && !isLoopbackBaseURL(c.External.UpstreamBaseURL) {
		// 値には userinfo（パスワード）が入りうるので、エラーに含めない。
		return errors.New("UPSTREAM_BASE_URL must be http://<host>[:<port>] with a loopback host (127.0.0.0/8, [::1] or localhost)")
	}
	return nil
}

// isLoopbackBaseURL は raw が http://ホスト[:ポート] だけの形で、ホストが loopback かを返す。
// 本番で誤って設定されても、API キーをよそに送らないため。
func isLoopbackBaseURL(raw string) bool {
	u, err := url.Parse(raw)
	// 組み立て直して比べ、userinfo・パス・クエリなど余分なものが付いた値をまとめて断る。
	if err != nil || raw != "http://"+u.Host {
		return false
	}
	if u.Hostname() == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(u.Hostname())
	return err == nil && ip.IsLoopback()
}

func getEnv(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}
