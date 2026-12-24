package main

import (
	"context"
	"net"
	"net/http"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

// closedAddr は何も待ち受けていないアドレス。
const closedAddr = "127.0.0.1:1"

func setRunEnv(t *testing.T, databaseURL, port string) {
	t.Helper()
	t.Setenv("DATABASE_URL", databaseURL)
	t.Setenv("REDIS_URL", "redis://"+closedAddr)
	t.Setenv("PORT", port)
	t.Setenv("JWT_ACCESS_SECRET", "test-access")
	t.Setenv("JWT_REFRESH_SECRET", "test-refresh")
	t.Setenv("INTERNAL_TOKEN_SECRET", "test-internal-token-secret-32bytes")
	t.Setenv("OPENWEATHER_API_KEY", "test-openweather")
	t.Setenv("GOOGLE_MAPS_API_KEY", "test-google-maps")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
}

func TestRun_StopsWithoutDatabase(t *testing.T) {
	setRunEnv(t, "postgres://test:test@"+closedAddr+"/testdb?sslmode=disable", "0")

	err := run()

	require.Error(t, err)
	assert.Contains(t, err.Error(), "connecting to database")
}

func TestRun_StartsWithoutRedis(t *testing.T) {
	if testing.Short() {
		t.Skip("testcontainers を使うので -short では飛ばす")
	}
	ctx := context.Background()
	container, err := postgres.Run(ctx, "postgres:17", postgres.BasicWaitStrategies())
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, container.Terminate(ctx)) })
	databaseURL, err := container.ConnectionString(ctx, "sslmode=disable")
	require.NoError(t, err)

	// 空いているポートを借りて、run に渡す。
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	_, port, err := net.SplitHostPort(addr)
	require.NoError(t, err)
	require.NoError(t, ln.Close())
	setRunEnv(t, databaseURL, port)

	done := make(chan error, 1)
	go func() { done <- run() }()

	require.Eventually(t, func() bool {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/health", nil)
		if err != nil {
			return false
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return false
		}
		_ = res.Body.Close()
		return res.StatusCode == http.StatusOK
	}, 30*time.Second, 100*time.Millisecond)

	// 待ち受け中なら run はシグナルを受け取る設定を終えている。
	require.NoError(t, syscall.Kill(syscall.Getpid(), syscall.SIGINT))
	select {
	case err := <-done:
		assert.NoError(t, err)
	case <-time.After(testWait):
		t.Fatal("run did not stop")
	}
}
