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

func TestLoad_UpstreamBaseURL(t *testing.T) {
	tests := []struct {
		name, value string
		ok          bool
	}{
		{"空は未設定と同じ", "", true},
		{"127.0.0.1", "http://127.0.0.1:9000", true},
		{"127.0.0.0/8 の端", "http://127.255.255.254:9000", true},
		{"IPv6", "http://[::1]:9000", true},
		{"localhost", "http://localhost:9000", true},
		{"ポート無し", "http://localhost", true},

		{"外のホスト", "http://example.com", false},
		{"プライベート IP", "http://192.168.0.10:9000", false},
		{"127.0.0.0/8 の外", "http://128.0.0.1:9000", false},
		{"リンクローカル（クラウドのメタデータ）", "http://169.254.169.254", false},
		{"全アドレス", "http://0.0.0.0:9000", false},
		{"IPv6 の全アドレス", "http://[::]:9000", false},
		{"IPv4 を埋め込んだ IPv6", "http://[::ffff:192.168.0.10]:9000", false},
		{"localhost で始まるホスト名", "http://localhost.example.com", false},
		{"localhost で終わるホスト名", "http://examplelocalhost", false},
		{"localhost のサブドメイン", "http://example.localhost", false},
		{"末尾のドット", "http://localhost.:9000", false},
		{"127.0.0.1 で始まるホスト名", "http://127.0.0.1.example.com", false},
		{"省略した IP", "http://127.1:9000", false},
		{"host.docker.internal", "http://host.docker.internal:9000", false},

		{"userinfo", "http://user:dummy-password@127.0.0.1:9000", false},
		{"ホストに見せた userinfo", "http://localhost:9000@example.com", false},
		{"逆スラッシュ", `http://example.com\@localhost:9000`, false},
		{"https", "https://127.0.0.1:9000", false},
		{"スキーム無し", "127.0.0.1:9000", false},
		{"ホスト無し", "http://", false},
		{"ポートが数字でない", "http://127.0.0.1:port", false},
		{"末尾のスラッシュ", "http://127.0.0.1:9000/", false},
		{"パス", "http://127.0.0.1:9000/stub", false},
		{"クエリ", "http://127.0.0.1:9000?a=b", false},
		{"フラグメント", "http://127.0.0.1:9000#a", false},
		{"空白だけ", " ", false},
		{"前後の空白", " http://127.0.0.1:9000", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv("UPSTREAM_BASE_URL", tt.value)

			cfg, err := Load()
			if tt.ok {
				require.NoError(t, err)
				assert.Equal(t, tt.value, cfg.External.UpstreamBaseURL)
				return
			}
			// 文言が決まった形なので、値（userinfo のパスワードなど）が出ないことも確かめられる。
			assert.EqualError(t, err, "UPSTREAM_BASE_URL must be http://<host>[:<port>] with a loopback host (127.0.0.0/8, [::1] or localhost)")
		})
	}
}
