# 層の構成

| 層（`internal/`） | 責務 | import しないもの |
|---|---|---|
| `domain/` | エンティティとリポジトリの IF | usecase・infrastructure・interface |
| `usecase/` | ビジネスロジック | infrastructure・interface |
| `infrastructure/` | DB・Redis・外部 API の実装 | — |
| `interface/` | ハンドラ・ミドルウェア・ルーター | infrastructure・`db/generated/` |

- `internal/infrastructure/` を組み立てて渡すのは `cmd/` だけ。
- `db/generated/` を import するのは `infrastructure/db/`、`internal/interface/openapi/` を import するのは `interface/` だけ。
