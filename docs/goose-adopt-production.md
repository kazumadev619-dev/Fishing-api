# 本番を goose の管理に移す手順

起点の migration（[`db/migrations/00001_baseline.sql`](../db/migrations/00001_baseline.sql)）は本番に流さず、適用済みとして記録する（[ADR 0007](adr/0007-schema-ownership-goose.md)）。この手順は本番の接続を扱うので、オーナーが行う。

> **注意（順番）:** この手順は、Flux が Go の `db-migrate` の Job（`fishing-api-db-migrate`）を初めて適用するより**前**に行う。先に Job が流れると、起点の `CREATE TYPE` が「すでにある」で失敗する。起点は1つのトランザクションで流れるので表は変わらないが、`goose_db_version` に版 0 だけが残る（そのあとでこの手順を行えば直る）。

前提:

- リポジトリのルートで実行する。
- (a) を始めてから (c) が終わるまで、Next（FishingConditionsApp）の Prisma の `db-migrate` Job が流れないようにする。間に流れると、(a) で比べた形が変わったり、両方からスキーマを変えたりする。Next のデプロイの形は、今と、Flux に移したあとで違うので、そのときの形に合わせて止める。
  - 今（Next の Flux 化の前）: FishingConditionsApp の `deploy.yml` が、main への push と手動実行で Prisma の Job を流す。この deploy を止める。
  - Flux 化のあと（[fishing-infra #16](https://github.com/kazumadev619-dev/fishing-infra/issues/16)）: fishing-infra で Next のタグを上げる PR をマージしない。Prisma の Job を含む段を Flux が適用しない状態にもする。
  - どちらの形でも、(c) の Prisma の Job を外す変更が反映されるまで続ける。
- Go の `db-migrate` の Job は、手で流さない。fishing-infra の Flux の段2（`fishing-api-db-migrate`）が、`suspend` を外したときに適用する。流し直すときだけ、オーナーが Pi で Job を消す（Flux が作り直す）。
- 本番の接続の値は、下の「接続の値を入れる」の方法で入れる。値を画面、ログ、シェルの履歴、コマンドの引数に出さない。コマンドの引数は、同じマシンの `ps` から見える。
- `psql` と `pg_dump` は、接続に失敗するとホスト名やユーザー名をエラーに出す。出力を共有したり、エージェントに読ませたりしない。
- 下の `postgres:17` は、本番の PostgreSQL のメジャー版に合わせる（`pg_dump` はサーバーより古い版だと失敗する）。

## 接続の値を入れる

(a) から (c) まで、同じシェル（bash か zsh）を使う。

`export PGPASSWORD=...` のように値を直接打つと履歴に残るので、`read` で入れる。**1行ずつ実行する。** まとめて貼ると、`read` が次の行を値として読む。

```sh
printf 'host: '; read -r PGHOST
printf 'port (空なら 5432): '; read -r PGPORT
printf 'user: '; read -r PGUSER
printf 'database: '; read -r PGDATABASE
printf 'password: '; read -rs PGPASSWORD; echo
printf 'DATABASE_URL_DIRECT: '; read -rs DATABASE_URL_DIRECT; echo
```

- 6つは同じ接続の値にする。host は direct（プールを通さない、Neon では `-pooler` の付かない）ホストにする。ポートが 5432 でなければ必ず入れる（空のままだと、エラーにならずに 5432 に繋ぐ）。
- `PGPASSWORD` は URL エンコードする前の値を入れる。
- `DATABASE_URL_DIRECT` は `sslmode=verify-full` の URL にする。Neon のコンソールがそのまま出す URL は `sslmode=require` なので、書き換える。`sslaccept` は付けない。

入れたら、環境変数にして、本番に繋ぐための関数を作る。`psql` と `pg_dump` は接続の値を環境変数から読むので、引数に URL やパスワードを渡さない。

```sh
export PGHOST PGPORT PGUSER PGDATABASE PGPASSWORD DATABASE_URL_DIRECT
pg() {
  docker run --rm \
    -e PGHOST -e PGPORT -e PGUSER -e PGDATABASE -e PGPASSWORD \
    -e PGSSLMODE=verify-full -e PGSSLROOTCERT=/ca.crt \
    -v /etc/ssl/certs/ca-certificates.crt:/ca.crt:ro \
    -v "$PWD/docs:/docs:ro" \
    postgres:17 "$@"
}
```

次に、`DATABASE_URL_DIRECT` が `cmd/migrate` の判定を通ることを確かめる。localhost 以外に通るのは `sslmode=verify-full` だけで、指定なし、`disable`、`allow`、`prefer`、`require`、`verify-ca` は拒む。次のコマンドは接続せず、値も出さずに、`cmd/migrate` と同じ判定だけをする。Go の Job に渡す値でも同じことを確かめる。

```sh
go run ./cmd/migrate -check-url   # "msg":"connection string accepted" なら通る
```

このコマンドが見るのは接続文字列の設定だけである。サーバーの証明書を検証できるか（実行する環境のルート証明書の有無、Neon の証明書）とパスワードの正しさは確かめない。下の `pg` で繋がっても、Go のイメージのルート証明書は別なので、Job の側は Job が流れるまで分からない（失敗すると `"stage":"connect"` が出る）。

## (a) 本番のスキーマと起点を比べる

本番の dump と、起点だけを当てた使い捨ての DB の dump を、同じオプションで取って比べる。

```sh
DUMP='pg_dump --schema-only --no-owner --no-privileges --schema=public --exclude-table=_prisma_migrations'
normalize() { grep -vE '^(\\(un)?restrict |--|SET |$)'; }

# 本番（読むだけ）
pg sh -c "$DUMP" | normalize > /tmp/prod.sql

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
pg psql -v ON_ERROR_STOP=1 -f /docs/goose-adopt-production.sql

pg psql -c 'SELECT version_id, is_applied FROM goose_db_version ORDER BY id'
```

版 0 と版 1 が `t` で並べば終わり。

### (b) の戻し方

Go の `db-migrate` の Job を**流す前**なら、版の表を消せば (b) の前に戻る。既存の表は変わらない。

```sh
pg psql -v ON_ERROR_STOP=1 -c 'DROP TABLE IF EXISTS goose_db_version'
```

Job が流れたあとは消さない。版 2 以降の適用の記録も失われる。

## (c) そのあと

1. fishing-infra の手順で `fishing-api-db-migrate` の `suspend` を外し、Flux に Go の `db-migrate` の Job を適用させる（手順は fishing-infra の `clusters/pi/README.md` の「fishing-api の段 1〜3 を適用する」。fishing-infra の #25・#10 のマージ後に main にある）。Job のログが `"msg":"migration succeeded","version":1` なら、起点は当て直されていない。
2. Job が本番で動いたことを確かめてから、Next の Prisma の `db-migrate` Job を外す変更を入れる（#27）。今は FishingConditionsApp の `deploy.yml` の変更で、Flux 化のあとは fishing-infra の PR である。両方からスキーマを変えない。反映されるまで、前提の「Prisma の Job を流さない」を続ける。

終わったら、下の「後片付け」をする。

## 後片付け（途中でやめたときも行う）

コマンドが失敗したときや、途中でやめるときも、次の順で片付ける。

1. (b) を流したあとでやめる場合は、先に「(b) の戻し方」を行う（`pg` と接続の値が要るので、値を消す前に行う）。Go の `db-migrate` の Job が流れたあとは戻さない。(b) の SQL は1つのトランザクションなので、(b) が失敗しただけなら戻すものは無い。
2. 起点の使い捨ての DB と dump を消し、値をシェルから消す。「そのコンテナは無い」というエラーが出ても、次の行に進んでよい。`pg_isready` を待つループが終わらないときは、Ctrl+C で止めてから行う。

   ```sh
   docker rm -f baseline-pg
   rm -f /tmp/prod.sql /tmp/baseline.sql
   unset PGHOST PGPORT PGUSER PGDATABASE PGPASSWORD DATABASE_URL_DIRECT
   ```

   シェルを閉じても値は消える。値を入れたシェルを開いたままにしない。
3. やめたあとに Next の deploy（Flux 化のあとは、タグ更新のマージと Prisma の段の適用）を再開してよいのは、Go の `db-migrate` の Job が流れる前で、版の表が無い（(b) を流していないか、戻した）ときである。やり直すときは (a) から行う。Job が流れたあとに失敗した場合は、止めたまま原因を調べる。
