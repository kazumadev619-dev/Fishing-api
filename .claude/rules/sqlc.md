# sqlc / DB 管理ルール

## 生成コード保護

`db/generated/` は **sqlc が自動生成するため編集禁止**。

```
db/
├── migrations/       # ← スキーマの正（goose。ADR 0007）
├── queries/          # ← 手動編集する
│   ├── user.sql
│   ├── favorite.sql
│   └── verification_token.sql
└── generated/        # ← 編集禁止（make sqlc-gen で再生成）
    ├── db.go
    ├── models.go
    └── user.sql.go
```

変更手順:
1. `db/queries/*.sql` にクエリを追加・編集
2. `make sqlc-gen` で再生成
3. `go build ./...` でコンパイルエラーがないか確認

## スキーマ管理

スキーマの正は `db/migrations/`（goose の SQL、バイナリに埋め込み）。経緯は [ADR 0007](../../docs/adr/0007-schema-ownership-goose.md)。

- スキーマを変えるときは migration を足す（`00002_<内容>.sql`、`-- +goose Up` と `-- +goose Down`）。適用済みの migration は書き換えない
- Down の運用（起点は失敗させる、本番では使わない）は ADR 0007 の「Down の運用」に従う
- sqlc も `db/migrations/` を読むので、足したあとは `make sqlc-gen` を流す
- 適用は `make migrate`（`go run ./cmd/migrate`、環境変数 `DATABASE_URL_DIRECT`）
- Prisma の migration は止め、`schema.prisma` は `prisma db pull` で追従させる
- 以前の `db/schema.sql` で作った手元の DB は、起点と形が違うので作り直す（そのまま `make migrate` を流すと失敗する）
- 本番を goose の管理に移す手順は [`docs/goose-adopt-production.md`](../../docs/goose-adopt-production.md)。移し終えるまで、本番に `make migrate` を流さない

## sqlc クエリ記述ルール

```sql
-- WRONG: コメントなし
SELECT * FROM users WHERE email = $1;

-- CORRECT: sqlc コメント必須
-- name: GetUserByEmail :one
SELECT id, email, password_hash, name, avatar_url, is_sso, email_verified_at, created_at, updated_at
FROM users
WHERE email = $1;
```

| コメント形式 | 戻り値 | 使いどころ |
|------------|--------|-----------|
| `:one` | 1 行（なければ error） | 主キー・ユニークキー検索 |
| `:many` | スライス | 一覧取得 |
| `:exec` | なし | INSERT/UPDATE/DELETE |
| `:execresult` | sql.Result | 影響行数が必要な場合 |

## N+1 防止

```sql
-- WRONG: N+1 になるクエリ（ループ内で個別取得）
-- name: GetLocationByID :one
SELECT * FROM locations WHERE id = $1;

-- CORRECT: JOIN で一括取得
-- name: GetFavoriteLocations :many
SELECT l.id, l.name, l.latitude, l.longitude, l.region
FROM favorites f
JOIN locations l ON f.location_id = l.id
WHERE f.user_id = $1
ORDER BY f.created_at DESC;
```

## ローカル開発フロー

```bash
# 1. クエリ追加・編集
vim db/queries/user.sql

# 2. sqlc で Go コード再生成
make sqlc-gen

# 3. コンパイル確認
go build ./...

# 4. テスト実行
make test
```

## 関連ルール

- [security.md](./security.md) — SQL インジェクション防止（文字列連結禁止）
- [clean-architecture.md](./clean-architecture.md) — `db/generated/` は `infrastructure/db/` からのみ import
