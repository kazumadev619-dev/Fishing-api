---
paths:
  - "**/*.go"
---
# Go の書き方

panic・`fmt.Print*`・`context.Background()`・`_` での握りつぶし・ctx の持ち方・ネストと長さ・命名の一部は、`.golangci.yml` が見る。次はツールで見られないので、ここに残す。

- リポジトリの IF は `internal/domain/repository/` に置く。外部 API やキャッシュなど1か所でしか使わない IF は、使う側のパッケージに置く。
- struct はゼロ値がそのまま使える初期状態になるように設計する。`var x int = 0` のような冗長な初期化はしない。
- パッケージ名は小文字・単数・略さない。bool を返す関数は `Is`/`Has`/`Can` で始める。
- sentinel error は `internal/domain/errors.go` に `errors.New` で置く。
- DB・外部 API・Redis には、受け取った `ctx` を渡す（contextcheck は一部しか見ない）。
- ログは `slog`。
