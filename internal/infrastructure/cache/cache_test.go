package cache

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"
)

func setupRedis(t *testing.T) *CacheClient {
	t.Helper()
	if testing.Short() {
		t.Skip("testcontainers を使うので -short では飛ばす")
	}
	ctx := context.Background()

	container, err := tcredis.Run(ctx, "redis:7-alpine")
	require.NoError(t, err)
	t.Cleanup(func() {
		if err := container.Terminate(ctx); err != nil {
			t.Logf("failed to terminate redis container: %v", err)
		}
	})

	host, err := container.Host(ctx)
	require.NoError(t, err)
	port, err := container.MappedPort(ctx, "6379")
	require.NoError(t, err)

	redisURL := fmt.Sprintf("redis://%s:%s", host, port.Port())
	client, err := NewCacheClient(ctx, redisURL)
	require.NoError(t, err)
	return client
}

func TestCacheClient_SetAndGet(t *testing.T) {
	client := setupRedis(t)

	ctx := context.Background()
	key := "test:cache:set-get"
	value := []byte(`{"test": "value"}`)

	err := client.Set(ctx, key, value, 1*time.Minute)
	require.NoError(t, err)

	result, err := client.Get(ctx, key)
	require.NoError(t, err)
	assert.Equal(t, value, result)
}

func TestCacheClient_Get_Miss(t *testing.T) {
	client := setupRedis(t)

	ctx := context.Background()
	result, err := client.Get(ctx, "test:cache:nonexistent-key")

	assert.NoError(t, err)
	assert.Nil(t, result)
}

func TestCacheClient_Delete(t *testing.T) {
	client := setupRedis(t)

	ctx := context.Background()
	key := "test:cache:delete"

	err := client.Set(ctx, key, []byte("value"), 1*time.Minute)
	require.NoError(t, err)

	err = client.Delete(ctx, key)
	require.NoError(t, err)

	result, err := client.Get(ctx, key)
	assert.NoError(t, err)
	assert.Nil(t, result)
}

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
