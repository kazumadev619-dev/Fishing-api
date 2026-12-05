# 0009. 段3（Phase 4）のデプロイ、内部トークン、中継の失敗の扱いを決める

- Status: Accepted
- Date: 2026-12-05（2026-11-28 と 2026-12-05 の決定をまとめて記録）
- Deciders: kazumadev619-dev
- Amends: [ADR 0004](0004-db-access-sqlc-pgx.md)（migrate と Go 用の接続文字列の `sslmode`）、[ADR 0006](0006-incremental-migration-via-nextjs-bff.md)（内部トークンと中継の詳細）、[ADR 0007](0007-schema-ownership-goose.md)（db-migrate Job の流し方）

## Context and Problem Statement

[ADR 0006](0006-incremental-migration-via-nextjs-bff.md) の段3（Phase 4）では、Go を Pi の k3s に出し、`/api/weather` と `/api/conditions/tide` を Next からの中継に切り替える。マニフェストの置き場所、デプロイの流れ、内部トークンの形式、中継に失敗したときの扱いなどは、[issue #27](https://github.com/kazumadev619-dev/Fishing-api/issues/27) の本文とコメントで決めた。その結果をここに記録する。issue の本文と後のコメントが食い違う点は、後の決定を採る。

この ADR は決定の記録で、実装の完了を示すものではない。

`docs/superpowers/plans/` の Phase 4 の計画（[2026-05-08 の改訂版](../superpowers/plans/2026-05-08-go-backend-phase4-deployment-refined.md)と、その元の 2026-04-07 版）は、この決定より前に書いたもので古い。たとえば `/api/*` を Ingress で Go に振り分ける構成、このリポジトリの `k8s/` にマニフェストを置く構成、`sync-schema.yml` は採らない。

## Considered Options

| 論点 | 採った案 | 採らなかった案 |
|------|---------|---------------|
| k8s のマニフェストの置き場所 | fishing-infra | Fishing-api の `k8s/`、FishingConditionsApp の `k8s/` |
| 内部トークンの形式 | JWT（HS256） | `crypto/hmac` を使う自前の形式 |
| Go に繋がらないときの Next | 502 か 504 を返す | Next の実装で自動で応答する |
| Redis の分け方 | 別の論理 DB | DB 0 のままキーに接頭辞を付ける |

## Decision Outcome

### マニフェストとデプロイ

- Deployment、Service、NetworkPolicy、Secret（SOPS）、`suspend: true` の CronJob のひな形は fishing-infra に置き、Pi で手で適用する。
- Fishing-api の CI（`deploy.yml`）は、イメージの build と GHCR への push、db-migrate の Job の実行、`kubectl set image`、`rollout status`、失敗したときの `rollout undo` を行う。kustomize の描画と apply はしない。
- GHCR のイメージの取得方法は Next と同じにする。
- イメージは distroless で、サーバーと migrate の2つのバイナリを入れる。
- Service は ClusterIP で、Ingress は作らない。Next はクラスタの中から呼ぶ。
- NetworkPolicy で、`fishing-api` への通信を Next の Pod だけに絞る。
- probe は依存先を見ない `/health` だけに向ける。定期的に `SELECT 1` を打つと、Neon の autosuspend が働かなくなるためである。
- Deployment に `terminationGracePeriodSeconds: 30` と `lifecycle.preStop.sleep.seconds: 5` を明示する。Go の停止期限は20秒である。
- CI 用の ServiceAccount は Next の `ci-deployer` と分け、Fishing-api 用に作る。

### db-migrate と db-check

- db-migrate の Job は CI から流す。Job が失敗したら `set image` に進まない。
- fishing-infra に `suspend: true` の CronJob をひな形として置く。CI は CronJob のイメージを差し替え、`kubectl create job --from=cronjob/...` で Job を作る。
- Go の db-check の Job は置かない。Go の起動時の DB と Redis への ping が同じ役目をする。
- Job 名は Next の `db-migrate`・`db-check` と分ける（例: `fishing-api-db-migrate`）。`activeDeadlineSeconds` は600以上にする。

### Secret、TLS、Redis

- Secret は migrate 用（Neon のオーナーの接続）とアプリ用（`fishing_app_rw`）に分ける。
- migrate は `DATABASE_URL_DIRECT` を読む。
- migrate は `sslmode=verify-full` の接続だけを通す（localhost は例外）。判定は `cmd/migrate` の中で `pgconn.ParseConfig` の結果を見る。
- Go 用の Secret の接続文字列には `verify-full` を書き、`sslaccept` は付けない。
- OpenWeatherMap の API キーの名前は、Go が `OPENWEATHER_API_KEY`、Next が `OPENWEATHERMAP_API_KEY` で違う。
- Redis は Next と同じものの別の論理 DB を使う（`REDIS_URL` の末尾を `/1`）。
- `JWT_ACCESS_SECRET` と `JWT_REFRESH_SECRET` は Secret に乱数を入れて起動させる。このためのコードの変更はしない。

### 内部トークン

- JWT（HS256）にする。Go は golang-jwt、Next は `jose` を使う。
- ヘッダーは `X-Internal-Token`。`iss` は `fishing-app`、`aud` は `fishing-api`、`sub` は user.id、`exp` は発行から60秒後とし、`iat` を入れる。
- 鍵は `INTERNAL_TOKEN_SECRET`（32バイト以上の乱数）。`JWT_ACCESS_SECRET` や Auth.js の `AUTH_SECRET` とは別の値にする。Next と Go の2つの SOPS ファイルに同じ値を入れ、sha256 で一致を確かめる。
- Go は `sub` が UUID でなければ401にする。`exp` と `iat` の差が60秒かは検証しないので、Next の発行側はこの前提で作る。
- Go は Next との時計のずれを5秒まで許す。

### 中継の失敗と戻し方

- Go に繋がらないときは502（`NETWORK_ERROR`）、期限切れは504（`TIMEOUT`）を固定の文言で返す。
- Next がそのまま返すのは、401以外の、OpenAPI に書いたステータスだけにする。
- 401は OpenAPI に書いてあるが、内部トークンの誤りなので502に変える。403・404など、OpenAPI に無いステータスも502に変える。
- 自動で Next の実装には戻さない。戻すときはルートごとのフラグを使う。

### 最初のデプロイ

- Fishing-api の CI のテストのジョブは、`deploy.yml` より先に入れる。
- `deploy.yml` のマージが最初のデプロイになる。最初は `workflow_dispatch` だけで入れる。goose の手順(a)(b)、Secret の登録、fishing-infra の適用を終え、手で1回成功させてから push でも動かす。手順(a)(b)は、[PR #64](https://github.com/kazumadev619-dev/Fishing-api/pull/64)（未マージ）で追加する `docs/goose-adopt-production.md` の「(a) 本番のスキーマと起点を比べる」と「(b) 版 0 と版 1 を適用済みにする」である。
- 内部トークンが無いルート（`/api/auth/*`、`/api/locations/search`）を守るのは NetworkPolicy だけである。最初のデプロイで、Next 以外から届かないことを確かめる。
- Deployment を Pi で手で適用し直すとイメージが巻き戻る。ファイルには実在しないタグを書き（`latest` は push しない）、適用のスクリプトで今のイメージを読んで差し替える。

## Positive Consequences

- k8s の定義の適用は、fishing-infra の今の決まりのままで済む。
- migration が失敗したときは、新しいイメージに切り替わらない。
- Go の障害が、Next の応答に隠れず502か504として見える。

## Negative Consequences

- デプロイが fishing-infra と Fishing-api の2つのリポジトリにまたがる。
- Deployment の手での再適用には、イメージの差し替えが要る。
- distroless にはシェルが無いので、Next の Job のように文字列で `sslmode` を足せない。

## Links

- 決定の元: [issue #27](https://github.com/kazumadev619-dev/Fishing-api/issues/27) の本文とコメント（[2026-12-05 の決定](https://github.com/kazumadev619-dev/Fishing-api/issues/27#issuecomment-7437750109)）
- 関連: [ADR 0004](0004-db-access-sqlc-pgx.md)、[ADR 0006](0006-incremental-migration-via-nextjs-bff.md)、[ADR 0007](0007-schema-ownership-goose.md)、[ADR 0008](0008-openapi-spec-source-of-truth.md)
- Fishing-api: [#62](https://github.com/kazumadev619-dev/Fishing-api/pull/62)（内部トークンの検証）、[#64](https://github.com/kazumadev619-dev/Fishing-api/pull/64)（goose への移行）
- fishing-infra: [#8](https://github.com/kazumadev619-dev/fishing-infra/issues/8)（マニフェストと適用手順）、[#9](https://github.com/kazumadev619-dev/fishing-infra/issues/9)（CI 用の権限）
- FishingConditionsApp: [#536](https://github.com/kazumadev619-dev/FishingConditionsApp/issues/536)（内部トークン）、[#537](https://github.com/kazumadev619-dev/FishingConditionsApp/issues/537)（中継化）、[#538](https://github.com/kazumadev619-dev/FishingConditionsApp/issues/538)（Prisma の migration を止める）
