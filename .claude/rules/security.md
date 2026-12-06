# Security

- 認証・ユーザー入力・SQL・外部 API・暗号を触ったら、security-reviewer に見せる。CRITICAL・HIGH の指摘が残る PR はマージしない。
- 必須の項目には `binding:"required"` を付け、`ShouldBindJSON` の失敗は 400 にする。
- デプロイする接続文字列は `sslmode=verify-full`（[ADR 0009](../../docs/adr/0009-phase4-deployment-and-internal-token.md)）。
