package cache

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
)

type CacheClient struct {
	client *redis.Client
}

// pingTimeout は起動時の確認の期限。再試行はここで打ち切る（通信中の 1 回は go-redis の期限まで待つので、実際は 5 秒ほど延びうる）。
const pingTimeout = 3 * time.Second

// NewCacheClient は Redis に繋がらなくても警告だけを出して client を返す（キャッシュなしで動く。#30）。
// エラーにするのは URL が読めないときだけ。
func NewCacheClient(ctx context.Context, redisURL string) (*CacheClient, error) {
	opts, err := redis.ParseURL(redisURL)
	if err != nil {
		// 元のエラーは URL（パスワードを含む）を持つことがあるので、包まない。
		return nil, errors.New("failed to parse redis URL")
	}

	client := redis.NewClient(opts)

	pingCtx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()
	if err := client.Ping(pingCtx).Err(); err != nil {
		slog.WarnContext(ctx, "redis is unreachable, continuing without cache", "error", err)
	}

	return &CacheClient{client: client}, nil
}

// Get はキャッシュからデータを取得する。キャッシュミスの場合は (nil, nil) を返す。
func (c *CacheClient) Get(ctx context.Context, key string) ([]byte, error) {
	val, err := c.client.Get(ctx, key).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cache get error: %w", err)
	}
	return val, nil
}

func (c *CacheClient) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	if err := c.client.Set(ctx, key, value, ttl).Err(); err != nil {
		return fmt.Errorf("cache set error: %w", err)
	}
	return nil
}

func (c *CacheClient) Delete(ctx context.Context, key string) error {
	if err := c.client.Del(ctx, key).Err(); err != nil {
		return fmt.Errorf("cache delete error: %w", err)
	}
	return nil
}
