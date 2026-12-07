package cache

import (
	"bytes"
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewCacheClient_InvalidURL(t *testing.T) {
	_, err := NewCacheClient(context.Background(), "::not-a-redis-url::")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "parse redis URL")
}

// url.Parse のエラーは URL 全体を含むので、そのまま返さない。
func TestNewCacheClient_InvalidURLHidesPassword(t *testing.T) {
	_, err := NewCacheClient(context.Background(), "redis://user:s3cretpw@127.0.0.1:bad")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "s3cretpw")
}

// 繋がらなくても起動は続ける（#30）。警告は出すが、パスワードは出さない。
func TestNewCacheClient_Unreachable(t *testing.T) {
	logs := captureLogs(t)

	client, err := NewCacheClient(context.Background(), "redis://user:s3cretpw@127.0.0.1:1")

	require.NoError(t, err)
	require.NotNil(t, client)
	assert.Contains(t, logs.String(), `"level":"WARN"`)
	assert.NotContains(t, logs.String(), "s3cretpw")
}

// パケットが捨てられる宛先でも、起動を長く止めない（期限が無いと 25 秒ほど待つ）。
// 192.0.2.1 は文書用のアドレス。すぐ拒否する環境では、この確認は素通りする。
func TestNewCacheClient_Blackhole(t *testing.T) {
	captureLogs(t)

	start := time.Now()
	_, err := NewCacheClient(context.Background(), "redis://192.0.2.1:6379")

	require.NoError(t, err)
	assert.Less(t, time.Since(start), 8*time.Second)
}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

// クローズ済みクライアントに対する操作はエラーを返す（エラーラップ経路の検証）
func TestCacheClient_OperationsAfterClose(t *testing.T) {
	client := setupRedis(t)
	require.NoError(t, client.client.Close())

	ctx := context.Background()

	_, getErr := client.Get(ctx, "key")
	assert.Error(t, getErr)
	assert.Contains(t, getErr.Error(), "cache get error")

	setErr := client.Set(ctx, "key", []byte("v"), time.Minute)
	assert.Error(t, setErr)
	assert.Contains(t, setErr.Error(), "cache set error")

	delErr := client.Delete(ctx, "key")
	assert.Error(t, delErr)
	assert.Contains(t, delErr.Error(), "cache delete error")
}
