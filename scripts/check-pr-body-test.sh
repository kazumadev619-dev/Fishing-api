#!/usr/bin/env bash
# check-pr-body.sh が、書いていない本文を落とし、書いてある本文を通すことを確かめる。
# 使い方: scripts/check-pr-body-test.sh
set -euo pipefail

script="$(cd "$(dirname "$0")" && pwd)/check-pr-body.sh"
tmp=$(mktemp -d)
# bash 3.2 は set -u で止まっても、EXIT の trap を通ると 0 で終わる。最後まで届かなければ 1 にする
finished=''
trap 'rm -rf "$tmp"; [[ -n $finished ]] || exit 1' EXIT

# コードを変えた PR を作る
git -C "$tmp" init -q
commit() {
  git -C "$tmp" add -A
  git -C "$tmp" -c user.name=t -c user.email=t@example.com -c commit.gpgsign=false \
    commit -q --allow-empty -m t
  git -C "$tmp" rev-parse HEAD
}
echo 'package old' >"$tmp/old.go"
base=$(commit)
echo 'package main' >"$tmp/main.go"
code=$(commit)

run() { # 本文 [作成者] [head]
  (cd "$tmp" && printf '%s' "$1" | PR_AUTHOR="${2-someone}" BASE_SHA="$base" HEAD_SHA="${3:-$code}" "$script" 2>&1)
}

failed=0
check() { # 期待(0|1) テスト名 本文 [作成者] [head]
  local want=$1 name=$2 got=0
  shift 2
  run "$@" >/dev/null || got=$?
  if [[ $got != "$want" ]]; then
    echo "NG ${name}（終了コード ${got}、期待 ${want}）" >&2
    failed=1
  fi
}

# 3つの欄を持つ本文を作る。引数は各欄の中身
body() {
  printf '## テスト項目\n%s\n## テストで保証していること\n%s\n## 変異テストの結果\n%s\n' "$1" "$2" "$3"
}

check 0 '3つの欄を書いた本文は通る' "$(body '- a' '- b' '- c')"
check 1 '本文が空なら落ちる' ''
template=$(cat "$(dirname "$script")/../.github/PULL_REQUEST_TEMPLATE.md")
check 1 'テンプレートのままなら落ちる' "$template"
# テンプレートの見出しとスクリプトの見出しがずれると「見出しが無い」になる
out=$(run "$template" || true)
for heading in テスト項目 テストで保証していること 変異テストの結果; do
  if [[ $out != *"「## ${heading}」の中身が無い"* ]]; then
    echo "NG テンプレートのままの本文は中身が無いで落ちる: $heading" >&2
    failed=1
  fi
done

# 3つの欄のそれぞれで、書いていない形を落とす
empty=(
  '空の欄なら落ちる' ''
  'HTMLコメントだけなら落ちる' $'<!-- 書き方\n- a\n-->'
  '空の表なら落ちる' $'| 保証すること | テスト名 |\n|---|:---:|\n| | |'
  '行頭に縦線の無い空の表なら落ちる' $'保証 | テスト\n--- | ---\n | '
  '箇条書きの記号だけなら落ちる' $'- \n* \n1. \n- [ ] \n> '
  '小見出しと区切り線だけなら落ちる' $'### 単体\n\n---'
  '空のコードブロックなら落ちる' $'```\n```'
)
for ((i = 0; i < ${#empty[@]}; i += 2)); do
  v=${empty[i + 1]}
  check 1 "${empty[i]}（テスト項目）" "$(body "$v" '- b' '- c')"
  check 1 "${empty[i]}（保証）" "$(body '- a' "$v" '- c')"
  check 1 "${empty[i]}（変異）" "$(body '- a' '- b' "$v")"
done
all=$(body '- a' '- b' '- c')
check 1 '見出しが1つ無いと落ちる' "${all/'## 変異テストの結果'/}"
check 1 'コメントの中の見出しは数えない' $'<!--\n'"$all"$'\n-->'
check 1 'コードブロックの中の見出しは数えない' $'````md\n```\n'"$all"$'\n````'
check 1 '波線のコードブロックの中の見出しは数えない' $'~~~\n'"$all"$'\n~~~'
check 0 '表を書いた本文は通る' "$(body $'| a | b |\n|---|---|\n| 値 | |' '- [x] b' $'```\nok\n```')"
check 0 '60,000字の日本語の本文は通る' "$(body "$(printf 'あ%.0s' {1..60000})" '- b' '- c')"
check 0 'CRLFの本文は通る' "${all//$'\n'/$'\r\n'}"
check 1 'CRLFの見本は落ちる' "${template//$'\n'/$'\r\n'}"
# shellcheck disable=SC2016
check 0 'インラインコードのコメント記号は本文を消さない' "$(body '`<!--` を取り除く' '- b' '- c')"
# shellcheck disable=SC2016
check 0 '行頭の3連バッククォートのインラインコードはコードブロックにしない' "$(body '```a``` を直す' '- b' '- c')"
check 0 '閉じたコメントの後ろは数える' "$(body '<!-- x --> a' '- b' '- c')"

for v in '対象外（文言だけの変更）' '対象外(文言だけの変更)' '- 対象外（文言だけの変更）。' $'| 対象外（変えた分岐が無い） | |' \
  '対象外（文言だけの変更)' '対象外(文言だけの変更）' '対象外の PR を通す'; do
  check 0 "理由のある対象外は通る: $v" "$(body "$v" "$v" "$v")"
done
for v in '対象外（）' '対象外()' '対象外（ 　）' '対象外（理由）' '対象外( 理由 )' '- 対象外（理由）' $'| 対象外（） | |' \
  '対象外' '対象外です' '対象外。' '対象外とします。' '対象外：時間が無い' '対象外（' '**対象外（理由）**' \
  '対象外（)' '対象外(）' '対象外（ 　)' '対象外（理由)' '対象外(理由）'; do
  check 1 "理由の無い対象外は落ちる（テスト項目）: $v" "$(body "$v" '- b' '- c')"
  check 1 "理由の無い対象外は落ちる（保証）: $v" "$(body '- a' "$v" '- c')"
  check 1 "理由の無い対象外は落ちる（変異）: $v" "$(body '- a' '- b' "$v")"
done
LC_ALL=C check 1 'Cロケールでも全角の空白だけの理由は落ちる' "$(body '対象外（　）' '- b' '- c')"

# 落ちたときの文は、本文を写さず、書くことを出す
out=$(run $'## テスト項目\n::error::secret\n' || true)
if [[ $out == *secret* || $out != *'対象外（理由）'* || $out != *'## 変異テストの結果'* ]]; then
  echo 'NG 落ちたときの文は本文を出さず、書くことを出す' >&2
  failed=1
fi

# 文書だけの PR と、bot の依存更新は検査しない
change() { # base から指定のファイルを足したコミットを作る
  git -C "$tmp" checkout -q --detach "$base"
  local f
  for f in "$@"; do
    mkdir -p "$(dirname "$tmp/$f")"
    echo x >"$tmp/$f"
  done
  commit
}
docs=$(change README.md docs/adr/0001.md docs/図.png 'docs/手順 の図.png')
check 0 '文書だけのPRは検査しない' '' someone "$docs"
for f in docs/adopt.sql main.go .github/workflows/x.yml Makefile api/openapi.yaml icon.png; do
  check 1 "文書のほかに $f を変えたPRは検査する" '' someone "$(change README.md "$f")"
done
git -C "$tmp" checkout -q --detach "$base"
git -C "$tmp" mv old.go old.md
check 1 'コードを文書の名前に変えるPRは検査する' '' someone "$(commit)"
# main が先に進んでも、この PR が変えたファイルだけを見る
base=$(change other.go) check 0 '起点が進んでも文書だけのPRは検査しない' '' someone "$docs"
check 128 '差分が取れなければ落ちる' "$all" someone 0000000000000000000000000000000000000000
check 0 'RenovateのPRは検査しない' '' 'renovate[bot]'
check 0 'DependabotのPRは検査しない' '' 'dependabot[bot]'
check 0 '検査しないPRでも長い本文を読み切る' "$(printf 'あ%.0s' {1..60000})" 'renovate[bot]'
for author in renovate 'github-actions[bot]' 'renovate[bot]x' ''; do
  check 1 "依存更新のbotでない作成者は検査する: $author" '' "$author"
done

# ワークフローの本文を取る行を、偽の gh で流す。pipefail が無いと、検査しない PR で API の失敗を見逃す
workflow="$(dirname "$script")/../.github/workflows/pr-body.yml"
# shell: bash の次の行だけを抜く。外れると cmd が空になり、落ちるはずの確かめが通って失敗する
cmd=$(sed -n '/^ *shell: bash$/{n;s/^ *run: \(gh api .*\)$/\1/p;}' "$workflow")
mkdir "$tmp/bin" "$tmp/scripts"
ln -s "$script" "$tmp/scripts/check-pr-body.sh"
cat >"$tmp/bin/gh" <<'SH'
#!/usr/bin/env bash
[[ $* == 'api repos/o/r/pulls/7 --jq .body // ""' ]] || exit 2
cat body
exit "$GH_STATUS"
SH
chmod +x "$tmp/bin/gh"
step() { # 期待(0|1) テスト名 ghの終了コード 本文 作成者 head
  local got=0
  printf '%s' "$4" >"$tmp/body"
  (cd "$tmp" && PATH="$tmp/bin:$PATH" GH_STATUS=$3 GITHUB_REPOSITORY=o/r PR_NUMBER=7 \
    PR_AUTHOR=$5 BASE_SHA=$base HEAD_SHA=$6 bash --noprofile --norc -eo pipefail -c "$cmd" >/dev/null 2>&1) || got=$?
  if [[ $got != "$1" ]]; then
    echo "NG ${2}（終了コード ${got}、期待 ${1}）" >&2
    failed=1
  fi
}
step 0 'ワークフローは API の本文で通る' 0 "$all" someone "$code"
step 1 'ワークフローは API の空の本文で落ちる' 0 '' someone "$code"
step 1 'API が失敗したら、本文が正しくても落ちる' 1 "$all" someone "$code"
step 1 'API が失敗したら、bot の PR も落ちる' 1 '' 'renovate[bot]' "$code"
step 1 'API が失敗したら、文書だけの PR も落ちる' 1 '' someone "$docs"

finished=1
exit $failed
