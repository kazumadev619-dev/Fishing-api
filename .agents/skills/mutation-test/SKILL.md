---
name: mutation-test
description: Go のテストや CI のガード（ワークフローの run:、scripts/）を書いた・直したとき、またはレビューで「このテストは退行を本当に検知できるか」を確かめるときに使う。変異テスト、mutation testing、gomagi、実装を壊して落ちることを確かめる、テストが素通りしていないか、といった場面。
---

# mutation-test

**テストやガードは、実装を壊して落ちることを確かめるまで検証になっていない。** 手でファイルを書き換えて戻すと、置換が効いていない、戻し忘れる、といった失敗が起きる。同梱の `mutate.py` に任せる。

`mutate.py` は kazumadev619-dev/FishingConditionsApp の `.agents/skills/mutation-test/mutate.py`（コミット `9483c7cccb4469a81614b3defc06df6a16ccc722`）の無改造の写し。直すときは両方のリポジトリを直す（テストの `test_mutate.py` は FishingConditionsApp にだけある）。

## 進め方

1. PR ごとに、守る約束を決めて、そこを狙って壊す。
2. コードを書いた AI とは別の AI が守る約束と差分だけを見て、壊し方を2〜3件足す。
3. Go のコードを変えたら、変えたパッケージを `make mutate PKG=<パッケージ>` でも壊す。
4. 生き残った変異（`mutate.py` の `SURVIVED`、`make mutate` の `LIVED` と `NOT COVERED`）は全部見て、テストを足すか、残す理由を PR に書く。結果は PR 本文の「変異テストの結果」に書く。

CI では止めない。点数は目標にしない。

## mutate.py

```bash
python3 .agents/skills/mutation-test/mutate.py run <spec.json>
```

spec の書き方、キー、パスの基準は `python3 .agents/skills/mutation-test/mutate.py --help`。**別の worktree を検証するときは、その worktree に `cd` してから実行する。**

Go のテストでは `command` と `message_pattern` を次のように書く。

```json
{"command": "go test -count=1 ./internal/usecase/tide",
 "message_pattern": "--- FAIL: (\\S+)",
 "mutations": [{"label": "キャッシュに書かない",
                "edits": [{"file": "internal/usecase/tide/tide.go",
                           "old": "u.cache.Set(ctx, key, b, tideTTL)", "new": "_ = b"}]}]}
```

- `-count=1` を付け、前の結果のキャッシュを使わせない
- `message_pattern` に `--- FAIL:` を指定する。使わない変数や import が残るとビルドが失敗し、テストが走らないまま `KILLED` になる。このときは「検知したがメッセージが出ていない」と警告が出るので、ビルドが通る壊し方に直す
- パッケージは変えた所を確かめるものだけに絞る

### CI のガードを試す

`scripts/` のガードは `command` でそのまま呼ぶ。`run:` に直接書いたガードは抜き出して流す。

```bash
T=$(mktemp -d)
python3 .agents/skills/mutation-test/mutate.py extract-step .github/workflows/checks.yml "<step の name>" > "$T/guard.sh"
```

- `command` は `bash -e $T/guard.sh` のように組む（`$T` は実際のパスにする）。**`bash -e` にする**（Actions の `run:` は `shell` 未指定だと `bash -e` で動く）
- `env:` の値は抜き出されないので、`command` の中で渡す
- **`message_pattern` に、そのガードが出すエラーの文言を指定する。** 指定しないと、ガードが落としたのか前段が落ちたのか区別できない

## make mutate

Go のコードを gomagi で自動で壊す。使い方は `.agents/skills/test-review/SKILL.md` と `Makefile` の `mutate` を見る。

`PKG` に `internal/infrastructure/db`、`internal/infrastructure/cache`、`cmd/server`、`cmd/migrate` を渡さない（testcontainers のコンテナが動くため。`PKG` を省けば外れる）。この4つは `mutate.py` で狙って壊す。

## 結果の読み方

`mutate.py` の判定。

| 判定 | 意味 | 次にやること |
|---|---|---|
| `KILLED` | 壊したら落ちた | なし |
| `SURVIVED` | 壊したのに通った | テストの穴。ケースを足してやり直す |
| `PASSED` | 落ちないのが正解で、通った | なし |
| `FALSE_ALARM` | 落ちないはずが落ちた | テストが広すぎるか、`expect` が誤り |
| `HARNESS_ERROR` | 変異を適用できなかった。**コマンドは走っていない。** 理由が続けて出る | 理由に従って spec を直す |
| `TIMEOUT` | 時間切れ | `timeout` を見直す |

**警告**はテストの結果ではなくハーネスへの疑いとして読む。

- **全件が変異なしと同じ結果** → 変異がテストに届いていない（別のパッケージを見ている）か、テストに本当に穴があるかのどちらか。下の「確実に落ちる変異」を入れておけば区別できる
- **検知したがメッセージが出ていない** → テストやガードがエラーを出す前に死んでいる。Go ではビルドの失敗が多い

**注意**（判定には影響しない）: 全件が同じ出力で落ちたら、変異と無関係な理由で落ちていないか1件の出力を見る。

## 変異の選び方

- **確実に落ちる変異を1件入れる。** テストが直接読む値を壊す。これが `KILLED` にならなければハーネスが壊れている
- **過去に直したバグを戻す。** 実際に起きた退行なので最も価値が高い
- **判定の分岐を1つずつ潰す。** 条件を `false` にする、照合を外す、フォールバックを消す
- **検査対象の「相手側」も壊す。** 片側だけ壊していると、自分自身に一致するような検査の穴を見逃す
- **「落ちないのが正解」を1つ入れる**（`"expect": "pass"`）。何を変えても落ちるテストになっていないかを見る

## よくある間違い

| 症状 | 原因と対処 |
|---|---|
| 置換対象が2箇所で `HARNESS_ERROR` | `if err != nil {` のような行は何度も出る。前後の行を含めて1箇所に絞る |
| `SURVIVED` が出たのでテストを足そうとしている | 先に「その変異は本当に挙動を変えるか」を考える。例: `cached != nil` を `len(cached) > 0` にしても、空の値は次の `json.Unmarshal` で失敗するので結果は変わらない |
