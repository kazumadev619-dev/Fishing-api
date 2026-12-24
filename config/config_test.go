package config

import (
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
	for _, key := range []string{"DATABASE_URL", "OPENWEATHER_API_KEY", "GOOGLE_MAPS_API_KEY"} {
		t.Run(key, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv(key, "")

			_, err := Load()
			assert.EqualError(t, err, "required environment variable not set: "+key)
		})
	}
}

func TestLoad_InvalidInternalTokenSecret(t *testing.T) {
	tests := []struct {
		name   string
		secret string
	}{
		{name: "未設定", secret: ""},
		{name: "31 バイト", secret: testInternalSecret[:31]},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv("INTERNAL_TOKEN_SECRET", tt.secret)

			_, err := Load()
			assert.ErrorContains(t, err, "INTERNAL_TOKEN_SECRET")
		})
	}
}

func TestLoad_CustomPort(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("PORT", "9090")

	cfg, err := Load()
	require.NoError(t, err)
	assert.Equal(t, "9090", cfg.Server.Port)
}
