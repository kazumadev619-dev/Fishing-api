# Fishing-api

- API 契約は `api/openapi.yaml`、設計の経緯は `docs/adr/`。`docs/superpowers/` は実施済みの古い計画なので、現状の根拠にしない。
- スコア（`FishingScore`）は計算結果なので、DB に保存しない。エンティティはビジネスの概念だけを持つ。

## テストと検証フロー

「作る手段」と「確かめる手段」を分離する（詳細: `.agents/skills/test-review/SKILL.md`、`.agents/agents/test-evaluator.md`）。

1. **Plan**: 実装前に仕様から保証すべき項目（上下限の境界値、ゼロ値と `nil` の区別、失敗時に副作用を呼ばないこと、入力の異常形、優先順位）を固定する。
2. **Implement**: 実装とテストを書く（複数ケースは `t.Run`、モックは `AssertExpectations(t)` と失敗時の `AssertNotCalled` / 呼び出し回数 0 検証を行う）。
3. **Mechanical Gate**: 変更行・パッケージ限定で `make mutate-diff` または `make mutate PKG=./internal/usecase/...`（[gomagi](https://github.com/nao1215/gomagi)）と `go test -race -count=1 ./...` を通し、生き残った変異は全部見て、テストを足すか、残す理由を PR に書く。PR では `.github/workflows/mutation-report.yml` が非ブロッキングで Job Summary に生存変異を出力する。
4. **Independent Eval**: 実装とは別コンテキストの検証専用 Subagent（`test-evaluator`）で仕様とテストを突合し、人間が確認すべき論点を絞り込む。

