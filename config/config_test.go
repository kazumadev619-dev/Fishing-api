package config

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 32 バイトちょうど（下限）のテスト用の値。
const testInternalSecret = "test-internal-token-secret-32byt"

// setRequiredEnv は必須の環境変数をすべてダミーの値にする。
func setRequiredEnv(t *testing.T) {
	t.Helper()
	t.Setenv("DATABASE_URL", "postgres://localhost/fishing")
	t.Setenv("JWT_ACCESS_SECRET", "access-secret")
	t.Setenv("JWT_REFRESH_SECRET", "refresh-secret")
	t.Setenv("INTERNAL_TOKEN_SECRET", testInternalSecret)
	t.Setenv("OPENWEATHER_API_KEY", "test-openweather")
	t.Setenv("GOOGLE_MAPS_API_KEY", "test-google-maps")
}

func TestLoad_Success(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("RESEND_API_KEY", "") // メールを送るルートは登録していないので、無くても起動する

	cfg, err := Load()
	require.NoError(t, err)
	assert.Equal(t, "8080", cfg.Server.Port)
	assert.Equal(t, "postgres://localhost/fishing", cfg.Database.URL)
	assert.Equal(t, "redis://localhost:6379", cfg.Redis.URL)
	assert.Equal(t, testInternalSecret, cfg.InternalToken.Secret)
	assert.Equal(t, "test-openweather", cfg.External.OpenWeatherAPIKey)
	assert.Equal(t, "test-google-maps", cfg.External.GoogleMapsAPIKey)
}

func TestLoad_MissingRequired(t *testing.T) {
	keys := []string{
		"DATABASE_URL", "JWT_ACCESS_SECRET", "JWT_REFRESH_SECRET",
		"INTERNAL_TOKEN_SECRET", "OPENWEATHER_API_KEY", "GOOGLE_MAPS_API_KEY",
	}
	cases := []struct {
		name string
		set  func(t *testing.T, key string)
	}{
		{"未設定", func(t *testing.T, key string) { require.NoError(t, os.Unsetenv(key)) }}, // 元の値は setRequiredEnv の t.Setenv が戻す
		{"空文字", func(t *testing.T, key string) { t.Setenv(key, "") }},
		{"空白だけ", func(t *testing.T, key string) { t.Setenv(key, strings.Repeat(" ", 31)+"\t\n") }}, // 内部トークンの鍵の長さは満たす
	}
	for _, key := range keys {
		for _, tt := range cases {
			t.Run(key+"/"+tt.name, func(t *testing.T) {
				setRequiredEnv(t)
				tt.set(t, key)

				_, err := Load()
				assert.EqualError(t, err, "required environment variable not set: "+key)
			})
		}
	}
}

func TestLoad_ShortInternalTokenSecret(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("INTERNAL_TOKEN_SECRET", testInternalSecret[:31])

	_, err := Load()
	assert.EqualError(t, err, "INTERNAL_TOKEN_SECRET must be at least 32 bytes")
}

func TestLoad_CustomPort(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("PORT", "9090")

	cfg, err := Load()
	require.NoError(t, err)
	assert.Equal(t, "9090", cfg.Server.Port)
}
