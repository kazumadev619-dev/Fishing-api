# Fishing-api

- API 契約は `api/openapi.yaml`、設計の経緯は `docs/adr/`。`docs/superpowers/` は実施済みの古い計画なので、現状の根拠にしない。
- スコア（`FishingScore`）は計算結果なので、DB に保存しない。エンティティはビジネスの概念だけを持つ。
