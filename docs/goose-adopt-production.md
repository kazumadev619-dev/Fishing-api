# 本番を goose の管理に移す手順

起点の migration（[`db/migrations/00001_baseline.sql`](../db/migrations/00001_baseline.sql)）は本番に流さず、適用済みとして記録する（[ADR 0007](adr/0007-schema-ownership-goose.md)）。この手順は本番の接続を扱うので、オーナーが行う。

> **注意（順番）:** この手順は、Go の `db-migrate` の Job を初めて流すより**前**に行う。先に Job を流すと、起点の `CREATE TYPE` が「すでにある」で失敗する。起点は1つのトランザクションで流れるので表は変わらないが、`goose_db_version` に版 0 だけが残る（そのあとでこの手順を行えば直る）。

前提:

- リポジトリのルートで実行する。
- (a) を始めてから (c) が終わるまで、deploy を止める。FishingConditionsApp の deploy は Prisma の `db-migrate` Job を流すので、間に流れると (a) で比べた形が変わったり、両方からスキーマを変えたりする。(c) の Prisma の Job を外す変更が反映されるまで、Prisma の Job を流さない。
- `DATABASE_URL_DIRECT` を、本番の direct（プールを通さない）接続の URL で環境変数に入れておく。値を画面やログに出さない。
- 実行する前に、`DATABASE_URL_DIRECT` が `cmd/migrate` の判定を通ることを確かめる。localhost 以外に通るのは `sslmode=verify-full` だけで、指定なし、`disable`、`allow`、`prefer`、`require`、`verify-ca` は拒む。`sslaccept` は付けない。次のコマンドは接続せず、値も出さずに、`cmd/migrate` と同じ判定だけをする。Go の Job に渡す値でも同じことを確かめる。

  ```sh
  go run ./cmd/migrate -check-url   # "msg":"connection string accepted" なら通る
  ```

- `psql` と `pg_dump`（libpq）は、`verify-full` だと CA の指定が要る。`postgres:17` のイメージには公開の CA が入っていないので、下のコマンドは手元の CA の束を読み取り専用で渡す。`/etc/ssl/certs/ca-certificates.crt` は Debian と Ubuntu のパスで、ほかの OS では読み替える。
- `psql` と `pg_dump` は、接続に失敗するとホスト名やユーザー名をエラーに出す。出力を共有したり、エージェントに読ませたりしない。
- 下の `postgres:17` は、本番の PostgreSQL のメジャー版に合わせる（`pg_dump` はサーバーより古い版だと失敗する）。

## (a) 本番のスキーマと起点を比べる

本番の dump と、起点だけを当てた使い捨ての DB の dump を、同じオプションで取って比べる。

```sh
DUMP='pg_dump --schema-only --no-owner --no-privileges --schema=public --exclude-table=_prisma_migrations'
normalize() { grep -vE '^(\\(un)?restrict |--|SET |$)'; }

# 本番（読むだけ）
docker run --rm -e DATABASE_URL_DIRECT -v /etc/ssl/certs/ca-certificates.crt:/ca.crt:ro -e PGSSLROOTCERT=/ca.crt postgres:17 \
  sh -c "$DUMP \"\$DATABASE_URL_DIRECT\"" | normalize > /tmp/prod.sql

# 起点
docker run -d --rm --name baseline-pg -e POSTGRES_HOST_AUTH_METHOD=trust postgres:17
until docker exec baseline-pg pg_isready -h 127.0.0.1 -U postgres; do sleep 1; done
sed '/^-- +goose Down/,$d' db/migrations/00001_baseline.sql |
  docker exec -i baseline-pg psql -q -v ON_ERROR_STOP=1 -U postgres
docker exec baseline-pg sh -c "$DUMP -U postgres postgres" | normalize > /tmp/baseline.sql
docker stop baseline-pg

wc -l /tmp/prod.sql /tmp/baseline.sql   # どちらも空でないこと
diff /tmp/baseline.sql /tmp/prod.sql && echo SAME
```

`SAME` なら (b) に進む。差があれば (b) に進まず、起点の SQL を本番に合わせて直す PR を出す。本番に `goose_db_version` がすでにある場合は、その表の分だけ差が出る。

あわせて、Prisma に `20260923120000_unique_location_coordinates` より新しい migration が増えていないことを確かめる。増えていたら、先に `db/migrations/` に反映する。

## (b) 版 0 と版 1 を適用済みにする

[`goose-adopt-production.sql`](goose-adopt-production.sql) を流す。`goose_db_version` を作り、版 0 と版 1 の行を入れる。既存の表は変えない。何度流しても結果は変わらない。

```sh
docker run --rm -i -e DATABASE_URL_DIRECT -v /etc/ssl/certs/ca-certificates.crt:/ca.crt:ro -e PGSSLROOTCERT=/ca.crt postgres:17 \
  sh -c 'psql -v ON_ERROR_STOP=1 "$DATABASE_URL_DIRECT"' < docs/goose-adopt-production.sql

docker run --rm -e DATABASE_URL_DIRECT -v /etc/ssl/certs/ca-certificates.crt:/ca.crt:ro -e PGSSLROOTCERT=/ca.crt postgres:17 \
  sh -c 'psql "$DATABASE_URL_DIRECT" -c "SELECT version_id, is_applied FROM goose_db_version ORDER BY id"'
```

版 0 と版 1 が `t` で並べば終わり。

### (b) の戻し方

Go の `db-migrate` の Job を**流す前**なら、版の表を消せば (b) の前に戻る。既存の表は変わらない。

```sh
docker run --rm -e DATABASE_URL_DIRECT -v /etc/ssl/certs/ca-certificates.crt:/ca.crt:ro -e PGSSLROOTCERT=/ca.crt postgres:17 \
  sh -c 'psql -v ON_ERROR_STOP=1 "$DATABASE_URL_DIRECT" -c "DROP TABLE IF EXISTS goose_db_version"'
```

Job を流したあとは消さない。版 2 以降の適用の記録も失われる。

## (c) そのあと

1. Go の `db-migrate` の Job を流す。ログが `"msg":"migration succeeded","version":1` なら、起点は当て直されていない。
2. Job が本番で動いたことを確かめてから、FishingConditionsApp の Prisma の `db-migrate` Job を外す（#27）。両方からスキーマを変えない。
