# Fishing-api

[FishingConditionsApp](https://github.com/kazumadev619-dev/FishingConditionsApp) のGoバックエンド。
釣り条件（天気・潮汐・スコア）を提供するREST API。

## 概要

| 項目 | 内容 |
|------|------|
| 言語 | Go 1.26 |
| フレームワーク | Gin v1.12 |
| DB | PostgreSQL 17（Neon マネージドクラウド） |
| DB アクセス | sqlc + pgx/v5（接続文字列に TLS 必須。デプロイの接続文字列は `sslmode=verify-full`、[ADR 0009](docs/adr/0009-phase4-deployment-and-internal-token.md)） |
| キャッシュ | Redis 7（k3s Pod + ClusterIP Service） |
| 認証 | 移行の最後の段までは Next（Auth.js）が持つ。Next から Go へは署名した短命の内部トークンで user.id を渡す（[ADR 0006](docs/adr/0006-incremental-migration-via-nextjs-bff.md)）。Go の JWT・登録・ログインは最後の段で作り直す |
| デプロイ先 | Raspberry Pi 5 + k3s + Cloudflare Tunnel |
| CI/CD | GitHub Actions → GHCR（linux/arm64、cosign 署名）。適用はクラスタ内の Flux（デプロイは未実装） |
| ドメイン | `fishing.kazuma-lab.com` |

> 主要な設計判断（Neon 採用 / Redis on k3s / sqlc+pgx / クリーンアーキテクチャ / Next を BFF にした段階移行 / スキーマの正と goose）の経緯は [`docs/adr/`](docs/adr/) を参照。

## API エンドポイント

[`api/openapi.yaml`](api/openapi.yaml) と [`internal/interface/router/router.go`](internal/interface/router/router.go) を参照（OpenAPI に載っているのは移行済みのエンドポイントだけ）。

## アーキテクチャ

![Architecture](docs/FishingApp-Architecture.drawio.png)

クリーンアーキテクチャ（[ADR 0005](docs/adr/0005-clean-architecture-layers.md)）。

## デプロイ構成

決定した形で、まだ実装していない（[ADR 0009](docs/adr/0009-phase4-deployment-and-internal-token.md)）。

```
[Fishing-api の main]
      ↓
[GitHub Actions] linux/arm64 イメージを build → GHCR に push → cosign 署名
      ↓
[fishing-infra の workflow] 署名を確かめ、digest を更新する PR を作る
      ↓
[fishing-infra の main] オーナーがマージ（承認）
      ↓
[Flux（k3s の中）] Secret → db-migrate の Job → Deployment の順に適用
```

- **PostgreSQL**: Neon（マネージドクラウド）
- **Redis**: k3s Pod（ClusterIP Service）— キャッシュ用途のみなのでデータ消失時は再取得で対応
- **アプリ**: k3s Pod
- **ルーティング**: Traefik Ingress は `/*` → Next.js のまま。Next の Route Handler と `/dashboard` が Go を呼ぶ（Next が BFF。[ADR 0006](docs/adr/0006-incremental-migration-via-nextjs-bff.md)）
- **フロントエンド → バックエンド通信**: ブラウザは Go を直接呼ばない。Next がクラスタの中から ClusterIP の Service `fishing-api`（80 → 8080）を呼ぶ

## ローカル開発

```bash
# 前提: Go 1.26+, Docker, sqlc, golangci-lint, gofumpt, lefthook

# 環境変数設定（DATABASE_URL には Neon か自分で用意した PostgreSQL を設定する）
# DATABASE_URL、JWT の鍵2つ、INTERNAL_TOKEN_SECRET、OPENWEATHER_API_KEY、GOOGLE_MAPS_API_KEY のどれかが空か空白だけだと起動しない
# & などの記号を含む値は、シェルで読み込めるように '...' で囲む
cp .env.example .env

# Redis 起動（docker-compose が起動するのは Redis だけ）
make redis-up

# sqlc コード生成
make sqlc-gen

# .env を読み込んで、サーバー起動
set -a; . ./.env; set +a
make run

# 動作確認
curl http://localhost:8080/health
```

トレースは `OTEL_EXPORTER_OTLP_ENDPOINT` を設定したときだけ OTLP/HTTP で送る（未設定なら何も送らない）。

`UPSTREAM_BASE_URL` を設定すると、天気・潮汐・地図の接続先が3つともその URL に変わる（E2E でスタブにつなぐためのもの。未設定なら本番の URL）。
値は `http://127.0.0.1:9000` のような `http://ホスト[:ポート]` だけで、ホストは loopback（127.0.0.0/8、`[::1]`、`localhost`）に限る。それ以外は起動時にエラーで止まる。

そのほかのコマンドは [`Makefile`](Makefile) を参照。

## ドキュメント

- [OpenAPI 仕様（HTTP API 契約の正）](api/openapi.yaml)
- [アーキテクチャ決定記録（ADR）](docs/adr/)
- [開発コントリビューションガイド](CONTRIBUTING.md)
