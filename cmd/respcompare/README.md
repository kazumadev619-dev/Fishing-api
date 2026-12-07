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
- `Cache-Control` は、キャッシュの温まり具合で変わる（tide の 3600 秒と 300 秒）。違いが出たら、先にもう一度走らせて確かめる。
