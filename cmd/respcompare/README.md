# respcompare

同じ入力で Next と Go に GET を送り、応答の違いを一覧で出す（issue #32）。

```sh
go run ./cmd/respcompare -route weather,tide,scores \
  -next http://localhost:3000 -go http://localhost:8080 -go-token-env GO_INTERNAL_TOKEN
```

- 比べるもの: ステータス、JSON のキーと値、`cases.json` の `headers` に挙げたヘッダー。
- 除く項目（毎回変わる時刻など）は、`cases.json` の `ignore` にルートごとのパスで書く。
- 入力の組は `cases.json`（`-config` で差し替え可）。誤った入力のケースは上流を呼ばない。正常なケースだけが、Next と Go のそれぞれから上流を 1 回ずつ呼ぶ。
- 終了コード: 0 = 違いなし、1 = 違いあり（要求の失敗を含む）、2 = 引数・設定の誤り。
- 接続先は localhost だけ。それ以外は `-allow-remote` が要る。リダイレクトは追わない。
- Go の内部トークンは、環境変数の名前を `-go-token-env` で渡す。Go にだけ `X-Internal-Token` で送り、出力しない。認証系のヘッダーは `headers` に入れられない。
- `Cache-Control` と `X-From-Cache` は、キャッシュの温まり具合で変わる（tide の 3600 秒と 300 秒など）。違いが出たら、先にもう一度走らせて確かめる。
- `-route` は空白を取り除く。weather / tide / scores 以外の名前は終了コード 2。
- `-go-token-env` を指定したのに、その環境変数が空か未設定なら、終了コード 2 で止まる。
- 本文が 4MB を超えた応答は、切り詰めずに `request failed: body too large` として扱う。

## 内部トークンの作り方

Go は `X-Internal-Token` に HS256 の JWT を要る。claim は `iss=fishing-app`、`aud=fishing-api`、`sub`（UUID）、`exp`（必須）。`exp - iat` は検証されない。

scores は上流を最大 45 秒待つので、`exp` は全ケースが終わるまでに切れない長さ（例: 10 分）にする。ローカルの Go の署名鍵で検証用トークンを作り、環境変数に入れる。

```sh
export GO_INTERNAL_TOKEN="<ローカルの署名鍵で署名した、exp が 10 分後の JWT>"
```

鍵とトークンの値は、ファイル・履歴・ログに残さない。
