package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kazumadev619-dev/fishing-api/config"
	"github.com/kazumadev619-dev/fishing-api/internal/infrastructure/cache"
	"github.com/kazumadev619-dev/fishing-api/internal/interface/middleware"
)

// syncBuffer は、要求の goroutine が書いている間にテストが読んでもよいバッファ。
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// heldTransport は外部サービスの代わり。要求が届いたら reached に知らせ、取り消されるか release が閉じるまで返さない。
// release のあとは、やり直しの無い 401 を返す。
type heldTransport struct {
	reached chan struct{}
	release chan struct{}
}

func (h heldTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	h.reached <- struct{}{}
	select {
	case <-r.Context().Done():
		return nil, r.Context().Err()
	case <-h.release:
		return &http.Response{StatusCode: http.StatusUnauthorized, Body: io.NopCloser(strings.NewReader("{}")), Request: r}, nil
	}
}

// silentDB は、接続は受けるが何も答えない DB。接続が来たら reached に知らせる。
func silentDB(t *testing.T, reached chan<- struct{}) *sql.DB {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			reached <- struct{}{}
			t.Cleanup(func() { conn.Close() })
		}
	}()
	db, err := sql.Open("pgx", "postgres://test:test@"+ln.Addr().String()+"/testdb?sslmode=disable")
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	return db
}

// 本番と同じ組み立てで、外部サービスか DB を待っている間に相手が接続を切る。
// どのルートも、応答としては届かない 499 と、INFO の1行だけを残す（ADR-014）。
func TestNewRouter_取り消した要求はエラーに数えない(t *testing.T) {
	const secret = "test-internal-token-secret-32bytes"
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{
		Issuer: "fishing-app", Audience: jwt.ClaimStrings{"fishing-api"}, Subject: uuid.NewString(),
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Minute)),
	}).SignedString([]byte(secret))
	require.NoError(t, err)

	for _, tt := range []struct {
		name, path, query string
		calls             int // 取り消す前に、外部サービスか DB に届く要求の数
	}{
		{"天気", "/api/weather", "?lat=35&lon=139", 1},
		{"予報", "/api/weather", "?lat=35&lon=139&type=forecast", 1},
		{"潮汐", "/api/conditions/tide", "?prefectureCode=13&portCode=2", 1},
		{"点数", "/api/scores", "?lat=35&lon=139&prefectureCode=13&portCode=2", 2},
		{"場所の検索", "/api/locations/search", "?q=dummyplace", 1},
		{"港の一覧", "/api/ports", "", 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// 届いたことを知らせる側が、テストの終わったあとに止まらないよう、余裕を持たせる
			reached, release := make(chan struct{}, 10), make(chan struct{})
			logs, access := &syncBuffer{}, &syncBuffer{}
			transport, logger, out := http.DefaultTransport, slog.Default(), gin.DefaultWriter
			t.Cleanup(func() {
				http.DefaultTransport, gin.DefaultWriter = transport, out
				slog.SetDefault(logger)
			})
			http.DefaultTransport, gin.DefaultWriter = heldTransport{reached, release}, access

			cacheClient, err := cache.NewCacheClient(t.Context(), "redis://"+closedAddr)
			require.NoError(t, err)
			cfg := &config.Config{}
			cfg.InternalToken.Secret = secret
			r, err := newRouter(cfg, silentDB(t, reached), cacheClient)
			require.NoError(t, err)
			slog.SetDefault(slog.New(slog.NewJSONHandler(logs, nil)))
			srv := httptest.NewServer(r)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+tt.path+tt.query, nil)
			require.NoError(t, err)
			req.Header.Set(middleware.InternalTokenHeader, token)
			clientErr := make(chan error, 1)
			go func() {
				resp, err := (&http.Client{Transport: &http.Transport{}}).Do(req)
				if err == nil {
					resp.Body.Close()
				}
				clientErr <- err
			}()
			for range tt.calls {
				select {
				case <-reached:
				case err := <-clientErr:
					t.Fatalf("外部サービスか DB に届く前に終わった: %v", err)
				case <-time.After(10 * time.Second):
					t.Fatal("外部サービスか DB に要求が届かない")
				}
			}
			cancel()
			require.ErrorIs(t, <-clientErr, context.Canceled)
			srv.Close() // 処理中の要求が終わるまで待つ

			var line map[string]any
			require.NoError(t, json.Unmarshal([]byte(logs.String()), &line), "ログは1行だけ: %s", logs)
			delete(line, "time")
			assert.Equal(t, map[string]any{"level": "INFO", "msg": "Request canceled by client", "path": tt.path, "status": 499.0}, line)
			assert.Contains(t, access.String(), "| 499 |", "アクセスログにも、成功や 5xx として残さない")

			if tt.path == "/api/scores" {
				// 取り消したあとも計算は続き、天気も潮汐も失敗すれば、潮汐の失敗を今までどおり ERROR で残す。
				close(release)
				require.Eventually(t, func() bool { return strings.Contains(logs.String(), "Tide request also failed") }, testWait, 10*time.Millisecond)
				assert.Equal(t, 1, strings.Count(logs.String(), `"level":"ERROR"`))
			}
		})
	}
}
