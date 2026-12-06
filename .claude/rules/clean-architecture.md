# 層の構成

| 層（`internal/`） | 責務 |
|---|---|
| `domain/` | エンティティとリポジトリの IF |
| `usecase/` | ビジネスロジック |
| `infrastructure/` | DB・Redis・外部 API の実装 |
| `interface/` | ハンドラ・ミドルウェア・ルーター |

import の向きは `.golangci.yml` の depguard が見る。
