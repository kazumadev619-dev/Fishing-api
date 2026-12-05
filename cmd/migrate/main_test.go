package main

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/kazumadev619-dev/fishing-api/db/migrations"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

// startPostgres は空の PostgreSQL を起動し、接続文字列を返すのだ。
func startPostgres(t *testing.T) string {
	t.Helper()
	ctx := context.Background()

	container, err := postgres.Run(ctx, "postgres:17",
		postgres.WithDatabase("testdb"),
		postgres.WithUsername("test"),
		postgres.WithPassword("test"),
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).
				WithStartupTimeout(30*time.Second),
		),
	)
	require.NoError(t, err)
	t.Cleanup(func() {
		if err := container.Terminate(ctx); err != nil {
			t.Logf("failed to terminate test container: %v", err)
		}
	})

	url, err := container.ConnectionString(ctx, "sslmode=disable")
	require.NoError(t, err)
	return url
}

func openDB(t *testing.T, url string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", url)
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	return db
}

// runMigrate は run を実行し、終了コードとログを返すのだ。
func runMigrate(url string) (int, string) {
	var logs bytes.Buffer
	getenv := func(key string) string {
		if key == "DATABASE_URL_DIRECT" {
			return url
		}
		return ""
	}
	code := run(context.Background(), getenv, slog.New(slog.NewJSONHandler(&logs, nil)))
	return code, logs.String()
}

// versionRows は goose_db_version の適用済みの版を、記録した順で返すのだ。
func versionRows(t *testing.T, db *sql.DB) []int64 {
	t.Helper()
	rows, err := db.QueryContext(context.Background(),
		`SELECT version_id FROM goose_db_version WHERE is_applied ORDER BY id`)
	require.NoError(t, err)
	defer rows.Close()

	var versions []int64
	for rows.Next() {
		var v int64
		require.NoError(t, rows.Scan(&v))
		versions = append(versions, v)
	}
	require.NoError(t, rows.Err())
	return versions
}

func TestRun_空のDBを起点まで上げ2回目は何もしない(t *testing.T) {
	url := startPostgres(t)
	db := openDB(t, url)

	code, logs := runMigrate(url)
	require.Equal(t, 0, code, logs)
	assert.Equal(t, []int64{0, 1}, versionRows(t, db))

	var tables int
	require.NoError(t, db.QueryRowContext(context.Background(),
		`SELECT count(*) FROM information_schema.tables
		 WHERE table_schema = 'public' AND table_name <> 'goose_db_version'`).Scan(&tables))
	assert.Equal(t, 7, tables)

	code, logs = runMigrate(url)
	require.Equal(t, 0, code, logs)
	assert.Equal(t, []int64{0, 1}, versionRows(t, db))
}

func TestRun_失敗は終了コード1で秘密の値を出さない(t *testing.T) {
	tests := []struct {
		name string
		url  string
	}{
		{name: "DATABASE_URL_DIRECT が空", url: ""},
		{name: "URL の形が壊れている", url: "postgres://dbuser:s3cretpw@db-host.invalid:port/db"},
		{name: "接続できない", url: "postgres://dbuser:s3cretpw@db-host.invalid:5432/db?connect_timeout=1"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, logs := runMigrate(tt.url)

			assert.Equal(t, 1, code)
			assert.Contains(t, logs, `"level":"ERROR"`)
			for _, secret := range []string{"s3cretpw", "dbuser", "db-host"} {
				assert.NotContains(t, logs, secret)
			}
		})
	}
}

func TestRun_migrationの失敗はSQLSTATEを出す(t *testing.T) {
	url := startPostgres(t)
	_, err := openDB(t, url).ExecContext(context.Background(), `CREATE TABLE users (id int)`)
	require.NoError(t, err)

	code, logs := runMigrate(url)

	assert.Equal(t, 1, code)
	assert.Contains(t, logs, `"sqlstate":"42P07"`)
}

// 本番と同じく、表はあるが goose の記録が無い DB に手順の SQL を流すと、起点を当て直さない。
func TestRun_適用済みにしたDBには起点を当てない(t *testing.T) {
	ctx := context.Background()
	url := startPostgres(t)
	db := openDB(t, url)

	baseline, err := migrations.FS.ReadFile("00001_baseline.sql")
	require.NoError(t, err)
	up, _, found := strings.Cut(string(baseline), "-- +goose Down")
	require.True(t, found)
	_, err = db.ExecContext(ctx, up)
	require.NoError(t, err)

	adopt, err := os.ReadFile("../../docs/goose-adopt-production.sql")
	require.NoError(t, err)
	// 2回流しても行が増えないことも確かめる
	for range 2 {
		_, err = db.ExecContext(ctx, string(adopt))
		require.NoError(t, err)
	}

	code, logs := runMigrate(url)

	require.Equal(t, 0, code, logs)
	assert.Equal(t, []int64{0, 1}, versionRows(t, db))
}

func TestBaseline_Downで空に戻る(t *testing.T) {
	url := startPostgres(t)
	db := openDB(t, url)
	code, logs := runMigrate(url)
	require.Equal(t, 0, code, logs)

	require.NoError(t, goose.DownContext(context.Background(), db, "."))

	var objects int
	require.NoError(t, db.QueryRowContext(context.Background(),
		`SELECT (SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename <> 'goose_db_version')
		      + (SELECT count(*) FROM pg_type WHERE typname = 'location_type')`).Scan(&objects))
	assert.Zero(t, objects)
}

func TestErrorAttrs_行の値が入りうる文言は出さない(t *testing.T) {
	url := startPostgres(t)
	_, err := openDB(t, url).ExecContext(context.Background(), `SELECT 'user@example.com'::int`)
	require.Error(t, err)

	attrs := fmt.Sprint(errorAttrs(err))

	assert.Contains(t, attrs, "22P02")
	assert.NotContains(t, attrs, "user@example.com")
}
