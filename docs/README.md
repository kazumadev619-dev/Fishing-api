# docs の地図

何がどこにあるかだけを書く。仕様の正はコードと契約、決めた理由は ADR にある。

## 仕様の正

- API の契約: [api/openapi.yaml](../api/openapi.yaml)
- 振る舞い: 各パッケージの `_test.go` と、決まりを確かめる [repocheck](../internal/repocheck/)
- データの形: 型（[entity](../internal/domain/entity/)）と migration（[db/migrations](../db/migrations/)）

## docs の中身

- [adr/](adr/README.md): 決めた理由。設計判断の記録と索引
- [auth-sequence.md](auth-sequence.md): 認証のシーケンス
- [goose-adopt-production.md](goose-adopt-production.md): 本番を goose に移す手順（[SQL](goose-adopt-production.sql) つき）
- [FishingApp-Architecture.drawio.png](FishingApp-Architecture.drawio.png): 全体構成図
- [superpowers/](superpowers/): 実施済みの古い計画と仕様書。今の根拠にはしない
