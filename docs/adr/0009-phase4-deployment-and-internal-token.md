# 0009. 段3（Phase 4）のデプロイ、内部トークン、中継の失敗の扱いを決める

- Status: Accepted
- Date: 2026-12-06（2026-11-28 から 2026-12-06 までの決定をまとめて記録）
- Deciders: kazumadev619-dev
- Amends: [ADR 0004](0004-db-access-sqlc-pgx.md)（migrate と Go 用の接続文字列の `sslmode`）、[ADR 0006](0006-incremental-migration-via-nextjs-bff.md)（内部トークンと中継の詳細）、[ADR 0007](0007-schema-ownership-goose.md)（db-migrate Job の流し方）

## Context and Problem Statement

[ADR 0006](0006-incremental-migration-via-nextjs-bff.md) の段3（Phase 4）では、Go を Pi の k3s に出し、`/api/weather` と `/api/conditions/tide` を Next からの中継に切り替える。デプロイの流れ、内部トークンの形式、中継に失敗したときの扱いなどをここに記録する。

決定の元は次の2つである。

- [issue #27](https://github.com/kazumadev619-dev/Fishing-api/issues/27) の本文とコメント。
- [fishing-infra の issue #12](https://github.com/kazumadev619-dev/fishing-infra/issues/12)。2026-12-05 に、デプロイをプル型（Flux）に移すとオーナーが決めた。2026-12-06 に、#12 の推奨をすべて採用すると決めた。

食い違う点は後の決定を採る。#27 の決定のうち #12 で置き換わるものは「置き換えた決定」にまとめる。

この ADR は決定の記録で、実装の完了を示すものではない。

`docs/superpowers/plans/` の Phase 4 の計画（[2026-05-08 の改訂版](../superpowers/plans/2026-05-08-go-backend-phase4-deployment-refined.md)と、その元の 2026-04-07 版）は、この決定より前に書いたもので古い。たとえば `/api/*` を Ingress で Go に振り分ける構成、このリポジトリの `k8s/` にマニフェストを置く構成、`sync-schema.yml` は採らない。

## Considered Options

| 論点 | 採った案 | 採らなかった案 |
|------|---------|---------------|
| デプロイの方式 | クラスタ内の Flux が適用する（プル型） | CI がクラスタに入って適用する（プッシュ型）、Pi の systemd timer |
| イメージの更新 | fishing-infra の workflow が PR を作る | Flux の image automation、アプリの CI が PR を作る |
| k8s のマニフェストの置き場所 | fishing-infra | Fishing-api の `k8s/`、FishingConditionsApp の `k8s/` |
| 内部トークンの形式 | JWT（HS256） | `crypto/hmac` を使う自前の形式 |
| Go に繋がらないときの Next | 502 か 504 を返す | Next の実装で自動で応答する |
| Redis の分け方 | 別の論理 DB | DB 0 のままキーに接頭辞を付ける |

## Decision Outcome

### デプロイの流れ

1. Fishing-api の CI（`deploy.yml`）は、main のイメージを build し、GHCR に push し、cosign のキーレス署名を付ける。クラスタには触らない。
2. fishing-infra の workflow が、定期実行か手動で GHCR の新しいタグを見つける。署名を確かめ、タグと digest を書き換える PR を作る。
3. オーナーが fishing-infra の main にマージする。このマージを承認とする。
4. クラスタ内の Flux が main を見て、段の順に適用する。

クラスタの資格情報と SOPS の鍵は GitHub に置かない。

### CI と署名

- `deploy.yml` の build は main からの実行だけに限り、`id-token: write` を付ける。
- タグは Next の `deploy.yml` の付け方（`sha-<7桁>-<run_number>-<run_attempt>`）に合わせる。
- 署名者は Fishing-api の deploy workflow の `@refs/heads/main` に固定する。署名と確認で cosign の版をそろえる。新しく作る workflow の Action はコミット SHA で固定する。
- 署名は fishing-infra の CI で確かめる。クラスタでは確かめない。

### イメージの更新と承認（fishing-infra）

- PR を作る workflow は、アプリごとに1つのブランチを使い回す。イメージは digest まで固定し、全部の段を同じ digest にする。
- PR は fishing-infra だけに入れた GitHub App で作る。App の権限は `contents: write` と `pull-requests: write` だけにし、鍵は main だけから使える Environment に置く。`pull_request_target` は使わず、Actions による PR の承認は無効のままにする。
- `pull_request` の CI は、`apps/` の build の出力にあるすべてのイメージについて、digest の固定、許すイメージ名と署名者の組、`cosign verify` を確かめる。この CI を必須のチェックにする。
- main は PR を必須にし、新しい push で承認を取り消し、force push と削除を禁じる。マージできるのはオーナーだけにする。CODEOWNERS はリポジトリ全体にする。オーナーは PR に限ってルールを飛ばせる。

### Flux

- `flux install` で `source-controller` と `kustomize-controller` だけを入れる。`flux bootstrap` は使わない。
- GitRepository は public な fishing-infra の `main` を https で読む。コミットの署名の検証（`spec.verify`）は最初は入れない。
- Flux 自身の定義、RBAC、ポリシー、cloudflared は Pi で手で適用する。Flux が適用するのはアプリの中身だけにする。
- アプリごとの ServiceAccount になりすまして適用する。権限は `fishing` の中だけにする。Secret は自分のものだけを get・update・patch でき、Secret と ConfigMap の `delete` は与えない。fishing-api には NetworkPolicy の権限も要る。Secret の初回の作成はオーナーが行う。
- kustomize-controller の feature gate `CancelHealthCheckOnNewRevision` は有効にしない。実行中の migration が止まりうるためである。

### 段と db-migrate

Fishing-api のマニフェストは fishing-infra の `apps/fishing-api/` に置き、Kustomization を次の段に分けて `dependsOn` でつなぐ。

| 段 | Kustomization | 中身 |
|----|---------------|------|
| 1 | `fishing-api-secrets` | SOPS の Secret（`prune: false`） |
| 2 | `fishing-api-db-migrate` | db-migrate の Job |
| 3 | `fishing-api` | Deployment、Service、NetworkPolicy、ConfigMap |

- migration が終わって Job の段が Ready になるまで、次の段は適用されない。
- Go の db-check の Job は置かない。Go の起動時の DB への ping が同じ役目をする。Redis に繋がらないときは、警告のログを出して起動を続ける（キャッシュなしで動く。2026-12-07 に決定、[#30](https://github.com/kazumadev619-dev/Fishing-api/issues/30)）。
- Job 名は Next の `db-migrate`・`db-check` と分ける（例: `fishing-api-db-migrate`）。`activeDeadlineSeconds` は600以上にし、段の `timeout` はそれより長くする。
- Job には `kustomize.toolkit.fluxcd.io/force: enabled` を付け、`ttlSecondsAfterFinished` は付けない。
- ConfigMap は `configMapGenerator` で作り、prune の対象から外す。使われなくなったものはオーナーが手で消す。

### アプリの Pod と通信

- イメージは distroless で、サーバーと migrate の2つのバイナリを入れる。
- GHCR のイメージの取得方法は Next と同じにする。
- Service は ClusterIP（`fishing-api`、80 → 8080）で、Ingress は作らない。Next はクラスタの中から呼ぶ。
- NetworkPolicy で、`fishing-api` への通信を Next の Pod だけに絞る。
- probe は依存先を見ない `/health` だけに向ける。定期的に `SELECT 1` を打つと、Neon の autosuspend が働かなくなるためである。
- Deployment に `terminationGracePeriodSeconds: 30` と `lifecycle.preStop.sleep.seconds: 5` を明示する。Go の停止期限は20秒である。
- `fishing` の中の fishing-app と fishing-api は、ひとつの信頼の範囲として扱う。同じ namespace に Pod を作れる権限に対しては、NetworkPolicy も Secret の分離も境界にならない。

### 失敗と戻し方（デプロイ）

- db-migrate の Job が失敗すると、後ろの段は適用されず、旧い Pod が残る。直したタグを main に入れる。同じタグで流し直すときは、オーナーが Pi で Job を消す。
- 自動の `rollout undo` は無い。戻すときは fishing-infra で git の revert をする。DB のスキーマは戻らないので、migration はひとつ前のアプリでも動く形にする。
- GitHub の側が侵害されたときは、Pi で Kustomization を suspend する。
- Flux の失敗は、`flux-system` の Pod のログと Warning のイベントを監視に足して知らせる。

### Secret、TLS、Redis

- Secret は migrate 用（`fishing-api-migrate-secret`、Neon のオーナーの接続）とアプリ用（`fishing-api-secret`、`fishing_app_rw`）に分ける。
- Secret は固定名の `kind: Secret` を SOPS で暗号化し、fishing-infra の `apps/` に置く。復号にはクラスタ専用の age 鍵を新しく作り、秘密鍵は git と GitHub に置かない。
- Secret を変える PR では、その Secret を読む Pod テンプレート（アプリ用は Deployment、migrate 用は Job）の注釈も書き換える。fishing-infra の CI で一致を確かめる。
- k3s の secrets-encryption は、Flux を入れる前に有効にする。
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
- 戻すときは、fishing-infra に「フラグを `false` にする PR」を出し、main へのマージで Flux が適用する。フラグを入れた変更の revert は、その変更が main の最新の変更として単独で残っているときだけ使える。あとから同じ場所に別の変更が入っていると、revert はコンフリクトするか、別の変更まで巻き戻す。
- `kubectl set env` などの手の変更は、Flux が main の内容で上書きするので、Kustomization を止めないままでは使わない。止めたうえで使う場合は、下の「急ぎの手段」の2だけである。

#### 戻すのにかかる時間

PR を出す、fishing-infra の CI が通る、オーナーがマージする、までの人の時間のあとに、Flux の時間が加わる。

| 区間 | 目安 |
|------|------|
| PR の作成からマージまで | 人の時間。CI とオーナーの承認に左右される |
| マージから Flux が検知するまで | GitRepository の `interval`（1分）以内 |
| 検知から Pod の入れ替わりまで | フラグを持つ Next の段の `timeout` が上限。値は #16 で決まる（fishing-api の段3は、fishing-infra の #25 の案で5分） |

Next の側は段を通るので、通しの時間はまだ測っていない。fishing-infra の Next の Flux 化（[fishing-infra #16](https://github.com/kazumadev619-dev/fishing-infra/issues/16)）のあとに、実際に測って書き直す。

#### 急ぎの手段

次の2つを使える。2026-12-07 に、オーナーが2を条件つきで許すと決めた。

1. 上の PR を急いでマージする。Flux を止めずに済む。
2. 該当の Kustomization だけを `flux suspend` で止め、手でフラグを `false` にしてから（変える対象は、フラグを持つ Deployment の env か ConfigMap のどちらか。ConfigMap は名前にハッシュが付く生成物なので、使うなら #16 で手順を決める）、同じ内容の PR を出す。マージしたら `flux resume` する。マージまでの間に Flux が手の変更を上書きしないので、PR を待たずに戻せる。

2 の条件は次のとおり。1つでも満たさないときは使わない。

- オーナーだけが行う。
- 止める対象は、フラグを持つ Kustomization 1つだけにする。`fishing-api-secrets` など、Secret の段は止めない。
- 止めたまま放置しない。同じ内容（フラグを `false` にする）の PR をマージしたら、すぐに `flux resume` する。
- `kubectl delete kustomization` と `flux delete kustomization` は使わない。適用したものが消えるか、Flux の管理の外に残る。

2 を許した理由は、Go の障害で502か504が返っている間に、PR の CI とマージを待たずに止められる点にある。

### 最初のデプロイ

- 移行は、Flux の導入（secrets-encryption、cloudflared の namespace の移動、監視の追加を含む）→ Next → Fishing-api の順にする。Fishing-api は最初から Flux の形で作る。
- 最初の Go の db-migrate の Job が流れる前に、[goose の手順](../goose-adopt-production.md)の「(a) 本番のスキーマと起点を比べる」と「(b) 版 0 と版 1 を適用済みにする」を終える。Secret の登録も先に済ませる。
- Fishing-api の CI のテストのジョブは、`deploy.yml` より先に入れる（[#66](https://github.com/kazumadev619-dev/Fishing-api/pull/66) で追加した）。
- `/api/auth/*` は、[ADR 0006](0006-incremental-migration-via-nextjs-bff.md) のとおり段9（#33）で作り直すまで使わないため、登録しない。
- 最初のデプロイで、Fishing-api に Next 以外から届かないことを確かめる。

### 置き換えた決定

| #27 の決定 | 置き換え後（#12 に合わせる） |
|-----------|------------------|
| CI が db-migrate の Job を流し、失敗したら `set image` に進まない | Flux が段の順に適用する |
| `suspend: true` の CronJob のひな形と `kubectl create job --from` | 置かない。Job を段に置く |
| CI が `kubectl set image`、`rollout status`、`rollout undo` を行う | CI は build、push、署名だけ。戻すのは git の revert |
| Fishing-api の CI 用の ServiceAccount を `ci-deployer` と分けて作る | CI 用の ServiceAccount は作らない |
| アプリのマニフェストは Pi で手で適用する | Flux が適用する |
| 手の再適用に備え、ファイルに実在しないタグを書き、スクリプトで差し替える | digest を git に書く。適用のスクリプトは要らない |
| 急ぐときは `kubectl set env` で中継のフラグを `false` に上書きし、そのあと `config.env` を直す（issue の本文） | fishing-infra の「フラグを `false` にする PR」で戻す。急ぎの手段は、`flux suspend` を条件つきで許す（「急ぎの手段」） |
| `deploy.yml` のマージが最初のデプロイになる | デプロイは fishing-infra の main へのマージで起きる |

### 未決

#27 と #12 から読み取れないので、決めていない。

- Fishing-api の `deploy.yml` の起動条件。#27 の「最初は `workflow_dispatch` だけで入れ、手で1回成功させてから push でも動かす」は、マージがデプロイになる前提の決定で、その前提は無くなった。
- fishing-api にスモークテストの段を置くか。#12 の fishing-api の段の並びには無い。
- fishing-api の `activeDeadlineSeconds`、`timeout`、`interval` の最終の値。fishing-infra の #25 の案（段3は `timeout` 5分、`interval` 15分）が入るまでは、#25 の案の値は目安である。
- goose の手順(a)(b)が終わるまで、Flux の適用をどう止めておくか。fishing-infra の #25 は、3つの Kustomization を `suspend: true` で入れる案である。
- [ADR 0007](0007-schema-ownership-goose.md) の「本番に migration を当てる前に Neon のブランチを切る」を、いつ行うか。Flux では fishing-infra へのマージで migration が流れる。

#12 で未確認とされている点も残る。Flux の memory limits の下限、k3s での Flux の NetworkPolicy の動き、監視に届くラベル、cosign v3 と GHCR の実際の動き、LAN の外から k8s API を使う運用の有無（無ければトンネルの公開をやめる）、実クラスタでの動作である。

## Positive Consequences

- クラスタの資格情報と SOPS の鍵を GitHub に置かずに済む。
- migration が失敗したときは、新しいイメージに切り替わらない。
- Go の障害が、Next の応答に隠れず502か504として見える。

## Negative Consequences

- クラスタ全体の権限を持つ kustomize-controller が常に動く。
- 自動の巻き戻しと、CI でのブロッキングな確認が無くなる。
- デプロイが fishing-infra と Fishing-api の2つのリポジトリにまたがり、反映は定期実行の間隔と承認の分だけ遅れる。
- distroless にはシェルが無いので、Next の Job のように文字列で `sslmode` を足せない。

## Links

- 決定の元: [fishing-infra #12](https://github.com/kazumadev619-dev/fishing-infra/issues/12)、[issue #27](https://github.com/kazumadev619-dev/Fishing-api/issues/27) の本文とコメント（[2026-12-05 の決定](https://github.com/kazumadev619-dev/Fishing-api/issues/27#issuecomment-7437750109)）
- 関連: [ADR 0004](0004-db-access-sqlc-pgx.md)、[ADR 0006](0006-incremental-migration-via-nextjs-bff.md)、[ADR 0007](0007-schema-ownership-goose.md)、[ADR 0008](0008-openapi-spec-source-of-truth.md)
- Fishing-api: [#62](https://github.com/kazumadev619-dev/Fishing-api/pull/62)（内部トークンの検証）、[#64](https://github.com/kazumadev619-dev/Fishing-api/pull/64)（goose への移行）、[#66](https://github.com/kazumadev619-dev/Fishing-api/pull/66)（CI のテスト）
- fishing-infra: [#8](https://github.com/kazumadev619-dev/fishing-infra/issues/8)（マニフェストと適用手順。Flux の形に作り直す）、[#9](https://github.com/kazumadev619-dev/fishing-infra/issues/9)（CI 用の権限。要らなくなる）
- FishingConditionsApp: [#536](https://github.com/kazumadev619-dev/FishingConditionsApp/issues/536)（内部トークン）、[#537](https://github.com/kazumadev619-dev/FishingConditionsApp/issues/537)（中継化）、[#538](https://github.com/kazumadev619-dev/FishingConditionsApp/issues/538)（Prisma の migration を止める）
