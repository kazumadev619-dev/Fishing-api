---
paths:
  - "**/*.go"
---
# Go の書き方

- リポジトリの IF は `internal/domain/repository/` に置く。外部 API やキャッシュなど1か所でしか使わない IF は、使う側のパッケージに置く。
- struct はゼロ値がそのまま使える初期状態になるように設計する。`var x int = 0` のような冗長な初期化はしない。
- パッケージ名は小文字・単数・略さない。bool を返す関数は `Is`/`Has`/`Can` で始める。レシーバ名は型内でそろえる。
- sentinel error は `internal/domain/errors.go` に `errors.New` で置き、名前は `Err` で始める。
- エラーを `_` に捨てない。`panic` は `main`・`init` の初期化失敗だけ。
- `context.Context` は struct に持たず第1引数で渡し、DB・外部 API・Redis に必ず渡す。`context.Background()` は `main`・テスト・goroutine の起点だけ。
- 早期 return でネストを浅くする（4 階層まで）。関数は 50 行未満。
- ログは `slog`。`fmt.Print*`・`log.Print*` を残さない。
