package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"database/sql"
	"encoding/pem"
	"fmt"
	"log/slog"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/kazumadev619-dev/fishing-api/db/migrations"
	"github.com/pressly/goose/v3/lock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

// startPostgres は空の PostgreSQL を起動し、接続文字列を返すのだ。
func startPostgres(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("testcontainers を使うので -short では飛ばす")
	}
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
	return runMigrateContext(context.Background(), url)
}

func runMigrateContext(ctx context.Context, url string) (int, string) {
	var logs bytes.Buffer
	getenv := func(key string) string {
		if key == "DATABASE_URL_DIRECT" {
			return url
		}
		return ""
	}
	code := run(ctx, getenv, slog.New(slog.NewJSONHandler(&logs, nil)))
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

// allVersions は全部を当てた DB の版の並び（0 と埋め込んだ migration）を返すのだ。
// 版を決め打ちしないので、migration を足してもテストは直さなくてよいのだ。
func allVersions(t *testing.T, db *sql.DB) []int64 {
	t.Helper()
	provider, err := newProvider(db)
	require.NoError(t, err)
	versions := []int64{0}
	for _, source := range provider.ListSources() {
		versions = append(versions, source.Version)
	}
	return versions
}

func TestRun_空のDBを最新まで上げ2回目は何もしない(t *testing.T) {
	url := startPostgres(t)
	db := openDB(t, url)

	code, logs := runMigrate(url)
	require.Equal(t, 0, code, logs)
	assert.Equal(t, allVersions(t, db), versionRows(t, db))

	code, logs = runMigrate(url)
	require.Equal(t, 0, code, logs)
	assert.Equal(t, allVersions(t, db), versionRows(t, db))
}

func TestRun_失敗は終了コード1で秘密の値を出さない(t *testing.T) {
	tests := []struct {
		name string
		url  string
	}{
		{name: "DATABASE_URL_DIRECT が空", url: ""},
		{name: "URL の形が壊れている", url: "postgres://dbuser:s3cretpw@db-host.invalid:port/db"},
		{name: "接続できない", url: "postgres://dbuser:s3cretpw@db-host.invalid:5432/db?connect_timeout=1&sslmode=verify-full"},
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
	// 手順書に書いた「版 0 だけが残る」を確かめる
	assert.Equal(t, []int64{0}, versionRows(t, openDB(t, url)))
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
	assert.Equal(t, allVersions(t, db), versionRows(t, db))
}

// 起点より後の migration は、Down で起点まで戻してから上げ直せる（ADR 0007）。
func TestMigrations_起点より後はupDownupで往復できる(t *testing.T) {
	ctx := context.Background()
	db := openDB(t, startPostgres(t))
	provider, err := newProvider(db)
	require.NoError(t, err)
	_, err = provider.Up(ctx)
	require.NoError(t, err)

	_, err = provider.DownTo(ctx, 1)
	require.NoError(t, err)
	_, err = provider.Up(ctx)

	require.NoError(t, err)
	assert.Equal(t, allVersions(t, db), versionRows(t, db))
}

// 起点の Down は全部の表を消すことになるので、失敗させる。版も表も変わらない。
func TestBaseline_Downは失敗して版も表も変わらない(t *testing.T) {
	ctx := context.Background()
	db := openDB(t, startPostgres(t))
	provider, err := newProvider(db)
	require.NoError(t, err)
	// Down は最後の1本だけを戻すので、起点までだけを当てる
	_, err = provider.UpTo(ctx, 1)
	require.NoError(t, err)

	_, err = provider.Down(ctx)

	require.ErrorContains(t, err, "baseline migration cannot be rolled back")
	assert.Equal(t, []int64{0, 1}, versionRows(t, db))
	var tables, types int
	require.NoError(t, db.QueryRowContext(ctx,
		`SELECT (SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename <> 'goose_db_version'),
		        (SELECT count(*) FROM pg_type WHERE typname = 'location_type')`).Scan(&tables, &types))
	assert.Equal(t, 7, tables)
	assert.Equal(t, 1, types)
}

func TestErrorAttrs_行の値が入りうる文言は出さない(t *testing.T) {
	url := startPostgres(t)
	_, err := openDB(t, url).ExecContext(context.Background(), `SELECT 'user@example.com'::int`)
	require.Error(t, err)

	attrs := fmt.Sprint(errorAttrs(err))

	assert.Contains(t, attrs, "22P02")
	assert.NotContains(t, attrs, "user@example.com")
}

func TestRun_ほかがロックを持つ間は当てない(t *testing.T) {
	ctx := context.Background()
	url := startPostgres(t)
	db := openDB(t, url)
	holder, err := db.Conn(ctx)
	require.NoError(t, err)
	defer holder.Close()
	_, err = holder.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, lock.DefaultLockID)
	require.NoError(t, err)

	waiting, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	code, logs := runMigrateContext(waiting, url)

	assert.Equal(t, 1, code, logs)
	var applied bool
	require.NoError(t, db.QueryRowContext(ctx, `SELECT to_regclass('users') IS NOT NULL`).Scan(&applied))
	assert.False(t, applied)

	_, err = holder.ExecContext(ctx, `SELECT pg_advisory_unlock($1)`, lock.DefaultLockID)
	require.NoError(t, err)
	code, logs = runMigrate(url)
	assert.Equal(t, 0, code, logs)
}

// 版の表への INSERT を止めて、2つの実行が重なった状態を必ず作る。
// ロックが無いと2つとも起点を当て、後の方が失敗する。
func TestRun_同時に2つ流しても両方成功する(t *testing.T) {
	ctx := context.Background()
	url := startPostgres(t)
	db := openDB(t, url)
	adopt, err := os.ReadFile("../../docs/goose-adopt-production.sql")
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, string(adopt)+"DELETE FROM goose_db_version WHERE version_id = 1;")
	require.NoError(t, err)
	holder, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = holder.Rollback() }()
	_, err = holder.ExecContext(ctx, `LOCK TABLE goose_db_version IN EXCLUSIVE MODE`)
	require.NoError(t, err)

	results := make(chan string, 2)
	for range 2 {
		go func() {
			code, logs := runMigrate(url)
			results <- fmt.Sprintf("%d %s", code, logs)
		}()
	}

	// 片方が INSERT で止まり、もう片方も advisory lock か表のロックで待つまで待つ
	require.Eventually(t, func() bool {
		var blocked, waiting int
		err := db.QueryRowContext(ctx,
			`SELECT count(*) FILTER (WHERE wait_event_type = 'Lock'),
			        count(*) FILTER (WHERE wait_event_type = 'Lock' OR query LIKE '%pg_try_advisory_lock%')
			 FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()
			   AND query NOT LIKE 'LOCK TABLE%'`).Scan(&blocked, &waiting)
		return err == nil && blocked >= 1 && waiting >= 2
	}, 20*time.Second, 50*time.Millisecond)
	require.NoError(t, holder.Commit())

	for range 2 {
		assert.Regexp(t, `^0 `, <-results)
	}
	assert.Equal(t, allVersions(t, db), versionRows(t, db))
}

func TestRun_ロック待ちの時間切れはログで分かる(t *testing.T) {
	ctx := context.Background()
	url := startPostgres(t)
	holder, err := openDB(t, url).Conn(ctx)
	require.NoError(t, err)
	defer holder.Close()
	_, err = holder.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, lock.DefaultLockID)
	require.NoError(t, err)

	original := lockerOptions
	t.Cleanup(func() { lockerOptions = original })
	lockerOptions = []lock.SessionLockerOption{lock.WithLockTimeout(1, 1)}

	code, logs := runMigrate(url)

	assert.Equal(t, 1, code)
	assert.Contains(t, logs, `"stage":"lock"`)
	assert.Contains(t, logs, "timed out waiting for the advisory lock")
}

func TestRequireTLS(t *testing.T) {
	const remote = "postgres://u:p@db.invalid:5432/db"
	rootCert := "&sslrootcert=" + writeCACert(t)
	tests := []struct {
		name    string
		url     string
		wantErr bool
	}{
		{name: "指定なし（prefer は平文に落ちる）", url: remote, wantErr: true},
		{name: "disable", url: remote + "?sslmode=disable", wantErr: true},
		{name: "allow", url: remote + "?sslmode=allow", wantErr: true},
		{name: "prefer", url: remote + "?sslmode=prefer", wantErr: true},
		{name: "require（証明書を検証しない）", url: remote + "?sslmode=require", wantErr: true},
		{name: "ssl=true は require と同じ", url: remote + "?ssl=true", wantErr: true},
		{name: "require と CA（verify-ca と同じ）", url: remote + "?sslmode=require" + rootCert, wantErr: true},
		{name: "verify-ca（ホスト名を検証しない）", url: remote + "?sslmode=verify-ca" + rootCert, wantErr: true},
		{name: "verify-full", url: remote + "?sslmode=verify-full"},
		{name: "verify-full と CA", url: remote + "?sslmode=verify-full" + rootCert},
		{name: "verify-full の IP アドレス", url: "postgres://u:p@192.0.2.1/db?sslmode=verify-full"},
		{name: "verify-full の複数ホスト", url: "postgres://u:p@a.invalid,b.invalid/db?sslmode=verify-full"},
		{name: "キーと値の形の verify-full", url: "host=db.invalid user=u sslmode=verify-full"},
		{name: "キーと値の形の disable", url: "host=db.invalid user=u sslmode=disable", wantErr: true},
		{name: "複数ホストに localhost 以外がある", url: "postgres://u:p@localhost,db.invalid/db?sslmode=disable", wantErr: true},
		{name: "localhost", url: "postgres://u:p@localhost/db?sslmode=disable"},
		{name: "localhost の require", url: "postgres://u:p@localhost/db?sslmode=require"},
		{name: "127.0.0.1", url: "postgres://u:p@127.0.0.1/db"},
		{name: "::1", url: "postgres://u:p@[::1]/db?sslmode=disable"},
		{name: "unix ソケット", url: "host=/var/run/postgresql user=u"},
		{name: "localhost で始まる別のホスト", url: "postgres://u:p@localhost.invalid/db?sslmode=disable", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config, err := pgx.ParseConfig(tt.url)
			require.NoError(t, err)

			err = requireTLS(&config.Config)

			if tt.wantErr {
				assert.ErrorIs(t, err, errInsecureConnection)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestRun_TLS無しの接続は繋がずに拒む(t *testing.T) {
	code, logs := runMigrate("postgres://dbuser:s3cretpw@db-host.invalid:5432/db")

	assert.Equal(t, 1, code)
	assert.Contains(t, logs, `"stage":"tls"`)
	for _, secret := range []string{"s3cretpw", "dbuser", "db-host"} {
		assert.NotContains(t, logs, secret)
	}
}

// versionTable は goose_db_version の列の定義を文字列で返すのだ。
func versionTable(t *testing.T, db *sql.DB) string {
	t.Helper()
	var def string
	require.NoError(t, db.QueryRowContext(context.Background(),
		`SELECT string_agg(concat_ws(' ', column_name, data_type, is_nullable, column_default, identity_generation),
		        ', ' ORDER BY ordinal_position)
		 FROM information_schema.columns WHERE table_name = 'goose_db_version'`).Scan(&def))
	return def
}

func TestAdoptSQL_版の表はgooseが作るものと同じ(t *testing.T) {
	byGoose := openDB(t, startPostgres(t))
	provider, err := newProvider(byGoose)
	require.NoError(t, err)
	_, err = provider.Up(context.Background())
	require.NoError(t, err)

	byDoc := openDB(t, startPostgres(t))
	adopt, err := os.ReadFile("../../docs/goose-adopt-production.sql")
	require.NoError(t, err)
	_, err = byDoc.ExecContext(context.Background(), string(adopt))
	require.NoError(t, err)

	assert.Equal(t, versionTable(t, byGoose), versionTable(t, byDoc))
}

// writeCACert は使い捨ての CA 証明書を書き出し、そのパスを返すのだ。
func writeCACert(t *testing.T) string {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	template := &x509.Certificate{SerialNumber: big.NewInt(1), IsCA: true, NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, public, private)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "root.crt")
	require.NoError(t, os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600))
	return path
}

func TestCheckURL_接続せずに判定だけをする(t *testing.T) {
	tests := []struct {
		name     string
		url      string
		wantCode int
	}{
		{name: "verify-full", url: "postgres://dbuser:s3cretpw@db-host.invalid/db?sslmode=verify-full", wantCode: 0},
		{name: "require", url: "postgres://dbuser:s3cretpw@db-host.invalid/db?sslmode=require", wantCode: 1},
		{name: "URL が空", url: "", wantCode: 1},
		{name: "URL の形が壊れている", url: "postgres://dbuser:s3cretpw@db-host.invalid:port/db", wantCode: 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			getenv := func(string) string { return tt.url }

			code := checkURL(getenv, slog.New(slog.NewJSONHandler(&logs, nil)))

			assert.Equal(t, tt.wantCode, code, logs.String())
			for _, secret := range []string{"s3cretpw", "dbuser", "db-host"} {
				assert.NotContains(t, logs.String(), secret)
			}
		})
	}
}
