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
	"testing/synctest"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kazumadev619-dev/fishing-api/config"
	"github.com/kazumadev619-dev/fishing-api/internal/domain"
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

// silentDB は、応答しない DB に、本番と同じ接続プールでつなぐ。
// login が true なら接続だけは済ませ、問い合わせに答えない。false なら接続の途中から答えない。
// 答えない所まで来たら reached に知らせる。通信は net.Pipe で行うので、synctest の偽の時計でも使える。
func silentDB(t *testing.T, login bool, reached chan<- struct{}) *sql.DB {
	t.Helper()
	cfg, err := pgxpool.ParseConfig("postgres://test:test@127.0.0.1/testdb?sslmode=disable")
	require.NoError(t, err)
	cfg.ConnConfig.LookupFunc = func(_ context.Context, host string) ([]string, error) { return []string{host}, nil }
	cfg.ConnConfig.DialFunc = func(context.Context, string, string) (net.Conn, error) {
		client, server := net.Pipe()
		context.AfterFunc(t.Context(), func() { server.Close() }) // テストが終わったら切り、プールの後片付けを待たせない
		go func() {
			defer server.Close()
			backend := pgproto3.NewBackend(server, server)
			if _, err := backend.ReceiveStartupMessage(); err != nil {
				return
			}
			if login {
				backend.Send(&pgproto3.AuthenticationOk{})
				backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
				if backend.Flush() != nil {
					return
				}
				if _, err := backend.Receive(); err != nil {
					return
				}
			}
			reached <- struct{}{}
			_, _ = io.Copy(io.Discard, server) // 相手が閉じるまで、読むだけで答えない
		}()
		return client, nil
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	require.NoError(t, err)
	db := stdlib.OpenDBFromPool(pool)
	t.Cleanup(func() {
		db.Close()
		pool.Close()
	})
	return db
}

const testInternalSecret = "test-internal-token-secret-32bytes"

func internalToken(t *testing.T) string {
	t.Helper()
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{
		Issuer: "fishing-app", Audience: jwt.ClaimStrings{"fishing-api"}, Subject: uuid.NewString(),
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Minute)),
	}).SignedString([]byte(testInternalSecret))
	require.NoError(t, err)
	return token
}

// 本番と同じ組み立てで、外部サービスか DB を待っている間に相手が接続を切る。
// どのルートも、応答としては届かない 499 と、INFO の1行だけを残す（ADR-014）。
func TestNewRouter_取り消した要求はエラーに数えない(t *testing.T) {
	token := internalToken(t)
	for _, tt := range []struct {
		name, path, query string
		calls             int  // 取り消す前に、外部サービスか DB に届く要求の数
		login             bool // DB への接続を済ませてから黙る
	}{
		{"天気", "/api/weather", "?lat=35&lon=139", 1, false},
		{"予報", "/api/weather", "?lat=35&lon=139&type=forecast", 1, false},
		{"潮汐", "/api/conditions/tide", "?prefectureCode=13&portCode=2", 1, false},
		{"点数", "/api/scores", "?lat=35&lon=139&prefectureCode=13&portCode=2", 2, false},
		{"場所の検索", "/api/locations/search", "?q=dummyplace", 1, false},
		{"港の一覧（接続の途中）", "/api/ports", "", 1, false},
		{"港の一覧（問い合わせの途中）", "/api/ports", "", 1, true},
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
			cfg.InternalToken.Secret = testInternalSecret
			r, err := newRouter(cfg, silentDB(t, tt.login, reached), cacheClient)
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

// DB が応答せず、相手も切らないなら、10秒の期限で打ち切り、DB の障害として 503 と ERROR を残す。
// 期限が無いと、先に待つのをやめた呼び出し元の切断が、利用者の取り消し（499）に見えて障害が隠れる。
func TestNewRouter_応答しないDBは期限切れで503(t *testing.T) {
	for _, tt := range []struct {
		name  string
		login bool
	}{
		{"接続の途中", false},
		{"問い合わせの途中", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			logs, logger := &syncBuffer{}, slog.Default()
			t.Cleanup(func() { slog.SetDefault(logger) })
			slog.SetDefault(slog.New(slog.NewJSONHandler(logs, nil)))

			synctest.Test(t, func(t *testing.T) {
				reached := make(chan struct{}, 10)
				cfg := &config.Config{}
				cfg.InternalToken.Secret = testInternalSecret
				r, err := newRouter(cfg, silentDB(t, tt.login, reached), nil)
				require.NoError(t, err)
				// 期限が無いときに、止まったままにならず失敗で終わらせる
				ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
				defer cancel()
				req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/ports", nil)
				req.Header.Set(middleware.InternalTokenHeader, internalToken(t))
				w := httptest.NewRecorder()
				start := time.Now()

				r.ServeHTTP(w, req)

				assert.Equal(t, domain.UpstreamRequestTimeout, time.Since(start))
				assert.Len(t, reached, 1, "DB まで届いている")
				assert.Equal(t, http.StatusServiceUnavailable, w.Code)
				assert.Contains(t, w.Body.String(), `"code":"DB_UNAVAILABLE"`)
			})

			var line map[string]any
			require.NoError(t, json.Unmarshal([]byte(logs.String()), &line), "ログは1行だけ: %s", logs)
			assert.Equal(t, "ERROR", line["level"])
			assert.Equal(t, "Database request failed", line["msg"])
		})
	}
}
