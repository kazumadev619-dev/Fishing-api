// Command migrate は埋め込んだ goose の migration を DB に当てるのだ。
package main

import (
	"context"
	"crypto/tls"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/kazumadev619-dev/fishing-api/db/migrations"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

var (
	errURLNotSet          = errors.New("DATABASE_URL_DIRECT is not set")
	errInsecureConnection = errors.New("only sslmode=verify-full is allowed except for localhost")
	errLock               = errors.New("acquiring advisory lock")
)

// lockerOptions はロック待ちの設定。テストが待ち時間を縮めるためにある（既定は goose の5分）。
var lockerOptions []lock.SessionLockerOption

func main() {
	checkOnly := flag.Bool("check-url", false, "接続せずに DATABASE_URL_DIRECT の形と TLS の設定だけを確かめる")
	flag.Parse()
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if *checkOnly {
		os.Exit(checkURL(os.Getenv, logger))
	}
	os.Exit(run(context.Background(), os.Getenv, logger)) //nolint:forbidigo // プロセスの起点
}

// run は migration を当て、終了コードを返すのだ。
// DDL はプールを通さない接続で流すので、読むのは DATABASE_URL_DIRECT だけなのだ。
func run(ctx context.Context, getenv func(string) string, logger *slog.Logger) int {
	config, err := loadConfig(getenv)
	if err != nil {
		logger.Error("migration failed", errorAttrs(err)...)
		return 1
	}

	version, err := migrate(ctx, config)
	if err != nil {
		logger.Error("migration failed", errorAttrs(err)...)
		return 1
	}
	logger.Info("migration succeeded", "version", version)
	return 0
}

// checkURL は接続せずに、run と同じ判定だけをするのだ。本番に流す前の確認に使う。
func checkURL(getenv func(string) string, logger *slog.Logger) int {
	if _, err := loadConfig(getenv); err != nil {
		logger.Error("connection string rejected", errorAttrs(err)...)
		return 1
	}
	logger.Info("connection string accepted")
	return 0
}

func loadConfig(getenv func(string) string) (*pgx.ConnConfig, error) {
	url := getenv("DATABASE_URL_DIRECT")
	if url == "" {
		return nil, errURLNotSet
	}
	config, err := pgx.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parsing connection string: %w", err)
	}
	if err := requireTLS(&config.Config); err != nil {
		return nil, err
	}
	return config, nil
}

func migrate(ctx context.Context, config *pgx.ConnConfig) (int64, error) {
	// 確かめた設定そのもので繋ぐ
	db := stdlib.OpenDB(*config)
	defer func() { _ = db.Close() }() //nolint:errcheck // 処理を終えた後の Close の失敗は結果に影響しない

	if err := db.PingContext(ctx); err != nil {
		return 0, fmt.Errorf("connecting to database: %w", err)
	}

	provider, err := newProvider(db)
	if err != nil {
		return 0, err
	}
	if _, err := provider.Up(ctx); err != nil {
		return 0, fmt.Errorf("applying migrations: %w", err)
	}

	version, err := provider.GetDBVersion(ctx)
	if err != nil {
		return 0, fmt.Errorf("reading version: %w", err)
	}
	return version, nil
}

// requireTLS は localhost 以外で、証明書とホスト名の両方を検証しない設定を拒むのだ
// （通るのは sslmode=verify-full だけ）。平文への fallback も、複数ホストの2つ目以降も調べる。
func requireTLS(config *pgconn.Config) error {
	targets := append(
		[]*pgconn.FallbackConfig{{Host: config.Host, TLSConfig: config.TLSConfig}},
		config.Fallbacks...,
	)
	for _, target := range targets {
		if !isLocal(target.Host) && !verifiesServer(target.TLSConfig, target.Host) {
			return errInsecureConnection
		}
	}
	return nil
}

// verifiesServer は TLS の設定が証明書の連鎖とホスト名を検証するかを返すのだ。
// pgx は verify-full より弱いモードを InsecureSkipVerify で表す。
func verifiesServer(config *tls.Config, host string) bool {
	return config != nil && !config.InsecureSkipVerify && config.ServerName == host
}

// isLocal はホストがこのマシンの中（localhost、loopback、unix ソケット）かを返すのだ。
func isLocal(host string) bool {
	if host == "localhost" || strings.HasPrefix(host, "/") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// loggedLocker はロックの取得の失敗を、ほかの失敗と見分けられるようにするのだ。
type loggedLocker struct{ lock.SessionLocker }

func (l loggedLocker) SessionLock(ctx context.Context, conn *sql.Conn) error {
	if err := l.SessionLocker.SessionLock(ctx, conn); err != nil {
		return fmt.Errorf("%w: %w", errLock, err)
	}
	return nil
}

// newProvider は埋め込んだ migration を当てる goose の Provider を作るのだ。
// advisory lock を取るので、同時に2つ流しても順番に実行されるのだ。
func newProvider(db *sql.DB) (*goose.Provider, error) {
	locker, err := lock.NewPostgresSessionLocker(lockerOptions...)
	if err != nil {
		return nil, fmt.Errorf("creating session locker: %w", err)
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS, goose.WithSessionLocker(loggedLocker{locker}))
	if err != nil {
		return nil, fmt.Errorf("creating goose provider: %w", err)
	}
	return provider, nil
}

// errorAttrs はログに出してよい項目だけを取り出すのだ。
// 接続のエラーの文言にはホストやユーザー名が入るので、そのままは出さないのだ。
func errorAttrs(err error) []any {
	var connectErr *pgconn.ConnectError
	var pgErr *pgconn.PgError
	attrs := []any{}
	switch {
	case errors.Is(err, errURLNotSet):
		attrs = append(attrs, "stage", "config", "error", errURLNotSet.Error())
	case errors.Is(err, errInsecureConnection):
		attrs = append(attrs, "stage", "tls", "error", errInsecureConnection.Error())
	case errors.Is(err, errLock):
		attrs = append(attrs, "stage", "lock")
		// ほかが持ったままだと、取得を繰り返した末に goose がこの文言を返す
		if strings.Contains(err.Error(), "failed to acquire lock") {
			attrs = append(attrs, "error", "timed out waiting for the advisory lock")
		}
	case errors.As(err, &connectErr):
		attrs = append(attrs, "stage", "connect")
	case errors.As(err, &pgErr):
		attrs = append(attrs, "stage", "sql")
	default:
		attrs = append(attrs, "stage", "other", "error_type", fmt.Sprintf("%T", errors.Unwrap(err)))
	}
	// 認証の失敗は ConnectError の中に PgError が入るので、SQLSTATE は両方で出すのだ。
	if errors.As(err, &pgErr) {
		attrs = append(attrs, "sqlstate", pgErr.Code)
		// 文言は class 42（構文・定義の誤り）だけ出すのだ。
		// ほかの class はユーザー名（28）や行の値（22・23）が入りうるのだ。
		if strings.HasPrefix(pgErr.Code, "42") {
			attrs = append(attrs, "error", pgErr.Message)
		}
	}
	return attrs
}
