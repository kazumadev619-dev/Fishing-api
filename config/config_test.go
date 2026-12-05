package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 32 バイトちょうど（下限）のテスト用の値。
const testInternalSecret = "test-internal-token-secret-32byt"

func TestLoad_Success(t *testing.T) {
	t.Setenv("INTERNAL_TOKEN_SECRET", testInternalSecret)
	t.Setenv("DATABASE_URL", "postgres://localhost/fishing")
	t.Setenv("JWT_ACCESS_SECRET", "access-secret-32chars-minimum!!")
	t.Setenv("JWT_REFRESH_SECRET", "refresh-secret-32chars-minimum!!")

	cfg, err := Load()
	require.NoError(t, err)
	assert.Equal(t, "8080", cfg.Server.Port)
	assert.Equal(t, "postgres://localhost/fishing", cfg.Database.URL)
	assert.Equal(t, "redis://localhost:6379", cfg.Redis.URL)
	assert.Equal(t, testInternalSecret, cfg.InternalToken.Secret)
}

func TestLoad_MissingDatabaseURL(t *testing.T) {
	t.Setenv("JWT_ACCESS_SECRET", "access-secret")
	t.Setenv("JWT_REFRESH_SECRET", "refresh-secret")

	_, err := Load()
	assert.ErrorContains(t, err, "DATABASE_URL")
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
			t.Setenv("DATABASE_URL", "postgres://localhost/fishing")
			t.Setenv("JWT_ACCESS_SECRET", "access-secret")
			t.Setenv("JWT_REFRESH_SECRET", "refresh-secret")
			t.Setenv("INTERNAL_TOKEN_SECRET", tt.secret)

			_, err := Load()
			assert.ErrorContains(t, err, "INTERNAL_TOKEN_SECRET")
		})
	}
}

func TestLoad_CustomPort(t *testing.T) {
	t.Setenv("INTERNAL_TOKEN_SECRET", testInternalSecret)
	t.Setenv("DATABASE_URL", "postgres://localhost/fishing")
	t.Setenv("JWT_ACCESS_SECRET", "access-secret")
	t.Setenv("JWT_REFRESH_SECRET", "refresh-secret")
	t.Setenv("PORT", "9090")

	cfg, err := Load()
	require.NoError(t, err)
	assert.Equal(t, "9090", cfg.Server.Port)
}
