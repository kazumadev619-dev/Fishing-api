# sqlc / DB

- 一覧は JOIN で1本のクエリにする（例: `db/queries/favorite.sql` の `FindFavoritesByUserID`）。
- 動的な条件は `sqlc.narg` などで1本のクエリに書く。SQL は `db/queries/` に置き、文字列連結や `Sprintf` で組み立てない。
- 本番を goose に移し終えるまで、本番に `make migrate` を流さない（[手順](../../docs/goose-adopt-production.md)）。
