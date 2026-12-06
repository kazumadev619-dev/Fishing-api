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

| メソッド | パス | 説明 | 認証 |
|---------|------|------|------|
| GET | `/health` | ヘルスチェック | 不要 |
| POST | `/api/auth/register` | ユーザー登録 | 不要 |
| POST | `/api/auth/login` | ログイン | 不要 |
| POST | `/api/auth/refresh` | トークンリフレッシュ | 不要 |
| GET | `/api/auth/verify-email` | メール認証 | 不要 |
| GET | `/api/weather` | 天気情報取得 | 不要 |
| GET | `/api/tide` | 潮汐情報取得 | 不要 |
| GET | `/api/location/search` | 地点検索 | 不要 |
| GET | `/api/score` | 釣り条件スコア取得 | 不要 |
| GET | `/api/favorites` | お気に入り一覧 | JWT必要 |
| POST | `/api/favorites` | お気に入り追加 | JWT必要 |
| DELETE | `/api/favorites/:id` | お気に入り削除 | JWT必要 |

## アーキテクチャ

![Architecture](docs/FishingApp-Architecture.drawio.png)

クリーンアーキテクチャ（依存は内側のみ）：

```
domain → usecase → infrastructure / interface
```

```
api/               OpenAPI 仕様（api/openapi.yaml）・oapi-codegen 設定
cmd/server/        エントリポイント
config/            環境変数設定
domain/            エンティティ・リポジトリIF
usecase/           ビジネスロジック
infrastructure/    DB・外部API実装
interface/         HTTPハンドラー・ミドルウェア・OpenAPI生成コード
pkg/               JWT・バリデーター
db/                goose の migration・sqlc クエリ・生成コード
```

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
# 前提: Go 1.26+, Docker, sqlc, golangci-lint

# 環境変数設定
cp .env.example .env

# DB・Redis 起動
make docker-up

# sqlc コード生成
make sqlc-gen

# サーバー起動
make run

# 動作確認
curl http://localhost:8080/health
```

## コマンド一覧

```bash
make run         # 開発サーバー起動（:8080）
make test        # 全テスト実行
make lint        # Lint チェック
make sqlc-gen    # sqlc コード再生成
make migrate     # DB に migration を適用（DATABASE_URL_DIRECT）
make openapi-gen # OpenAPI 仕様（api/openapi.yaml）から Go コード再生成
make docker-up   # DB・Redis 起動
make docker-down # DB・Redis 停止
make build       # バイナリビルド（./bin/server）
```

## テスト方針

| レイヤー | 手法 | ツール |
|---------|------|--------|
| usecase | モックリポジトリ | `testify/mock` |
| infrastructure/db | 実 PostgreSQL コンテナ（Neon 非依存） | `testcontainers-go` |
| interface/handler | ルーター統合テスト | `httptest` + Gin |

詳細は [`.claude/rules/testing.md`](.claude/rules/testing.md) を参照。

## ドキュメント

- [OpenAPI 仕様（HTTP API 契約の正）](api/openapi.yaml)
- [設計ドキュメント](docs/superpowers/specs/2026-04-07-go-backend-design.md)
- [アーキテクチャ決定記録（ADR）](docs/adr/)
- [開発コントリビューションガイド](CONTRIBUTING.md)
- [Phase 0: リポジトリ整備](docs/superpowers/plans/2026-04-07-go-backend-phase0-repo-setup.md)
- [Phase 1: 基盤構築](docs/superpowers/plans/2026-04-07-go-backend-phase1-foundation.md)
- [Phase 2: 認証](docs/superpowers/plans/2026-04-07-go-backend-phase2-auth.md)
- [Phase 3: コアAPI](docs/superpowers/plans/2026-04-07-go-backend-phase3-core-apis.md)
- [Phase 4: デプロイの決定（ADR 0009）](docs/adr/0009-phase4-deployment-and-internal-token.md)（Kubernetes のマニフェストは fishing-infra に置く。`docs/superpowers/plans/` の Phase 4 の計画は古い）
