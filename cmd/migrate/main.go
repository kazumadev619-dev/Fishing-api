// Command migrate は埋め込んだ goose の migration を DB に当てるのだ。
package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/kazumadev619-dev/fishing-api/db/migrations"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	os.Exit(run(context.Background(), os.Getenv, logger))
}

// run は migration を当て、終了コードを返すのだ。
// DDL はプールを通さない接続で流すので、読むのは DATABASE_URL_DIRECT だけなのだ。
func run(ctx context.Context, getenv func(string) string, logger *slog.Logger) int {
	url := getenv("DATABASE_URL_DIRECT")
	if url == "" {
		logger.Error("DATABASE_URL_DIRECT is not set")
		return 1
	}

	version, err := migrate(ctx, url)
	if err != nil {
		logger.Error("migration failed", errorAttrs(err)...)
		return 1
	}
	logger.Info("migration succeeded", "version", version)
	return 0
}

func migrate(ctx context.Context, url string) (int64, error) {
	db, err := sql.Open("pgx", url)
	if err != nil {
		return 0, fmt.Errorf("opening database: %w", err)
	}
	defer func() { _ = db.Close() }()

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

// newProvider は埋め込んだ migration を当てる goose の Provider を作るのだ。
// advisory lock を取るので、同時に2つ流しても順番に実行されるのだ。
func newProvider(db *sql.DB) (*goose.Provider, error) {
	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return nil, fmt.Errorf("creating session locker: %w", err)
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS, goose.WithSessionLocker(locker))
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
