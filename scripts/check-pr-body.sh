#!/usr/bin/env bash
# PR の本文に、テストの3つの欄が書いてあるかを確かめる。中身が正しいかはレビューで見る。
# 使い方: PR_AUTHOR=... BASE_SHA=... HEAD_SHA=... scripts/check-pr-body.sh <本文のファイル
# 本文は標準入力で受ける。環境変数で渡すと、runner がステップの始めに値をログに書く。
# 依存更新の bot の PR と、文書（*.md と docs/ の png）だけの PR は検査しない。
# 本文は信用できない入力なので、どこにも出力しない（「::」の行はワークフローのコマンドになる）。
set -euo pipefail

# 検査しないときも先に読み切る。読まずに終わると、pipefail のパイプで送り側が失敗する
body=$(cat)

# 作成者のログイン名は、本文やブランチ名と違って書き換えられない
case ${PR_AUTHOR?} in
'renovate[bot]' | 'dependabot[bot]')
  echo "依存更新の bot の PR なので検査しない"
  exit 0
  ;;
esac

# 名前を変えた前後の両方を見る。git の失敗を見逃さないよう、ファイルに受ける
changed=$(mktemp)
trap 'rm -f "$changed"' EXIT
git diff --no-renames --name-only -z "${BASE_SHA?}...${HEAD_SHA?}" >"$changed"
code=0
while IFS= read -r -d '' file; do
  case $file in
  *.md | docs/*.png) ;;
  *) code=1 ;;
  esac
done <"$changed"
if ((!code)); then
  echo "文書だけの PR なので検査しない"
  exit 0
fi

headings=(テスト項目 テストで保証していること 変異テストの結果)
found=(0 0 0)
filled=(0 0 0)

# 記号や空の表の枠だけの文字列は、中身にしない
meaningful() {
  local s=${1//　/ }
  # 引用・箇条書き・チェックボックスの記号を外す
  while [[ $s =~ ^[[:space:]]*(\>|[-*+][[:space:]]|[0-9]+[.\)][[:space:]]|\[[\ xX]\])(.*)$ ]]; do
    s=${BASH_REMATCH[2]}
  done
  s=${s//[[:space:]]/}
  s=${s//\*\*/}
  # 「対象外」は、括弧の中に理由を書いたときだけ中身にする
  if [[ $s =~ ^対象外((です|とします)?[。．.]*$|（|\(|:|：) ]]; then
    # 日本語入力では全角と半角の括弧が混ざるので、混ざりも受ける
    [[ $s =~ ^対象外(（|\()(.+)(）|\)) ]] && [[ ${BASH_REMATCH[2]} != 理由 ]]
    return
  fi
  # 空、区切り線、記号だけ
  [[ ! $s =~ ^([-*_+]*|[0-9]+[.\)])$ ]]
}

section=-1 # 今いる欄。-1 は3つの欄の外
row=''     # 表の行。次が区切りの行なら見出しの行なので捨てる
flush() {
  local cell cells
  IFS='|' read -ra cells <<<"$row"
  for cell in ${cells[@]+"${cells[@]}"}; do
    if meaningful "$cell"; then filled[section]=1; fi
  done
  row=''
}

fence='' # 開いているコードブロックの記号
comment=0
while IFS= read -r line || [[ -n $line ]]; do
  line=${line%$'\r'}
  if [[ -n $fence ]]; then
    if [[ $line =~ ^\ {0,3}(\`+|~+)[[:space:]]*$ && ${BASH_REMATCH[1]} == "$fence"* ]]; then
      fence=''
    elif ((section >= 0)) && meaningful "$line"; then
      filled[section]=1
    fi
    continue
  fi

  # HTML コメントを取り除く。インラインコードの中の <!-- はコメントではない
  text=''
  while [[ -n $line ]]; do
    if ((comment)); then
      [[ $line == *'-->'* ]] || break
      line=${line#*-->}
      comment=0
    elif [[ $line =~ ^([^\`\<]*)(\`[^\`]*\`|\<!--|[\`\<])(.*)$ ]]; then
      text+=${BASH_REMATCH[1]}
      line=${BASH_REMATCH[3]}
      if [[ ${BASH_REMATCH[2]} == '<!--' ]]; then
        comment=1
      else
        text+=${BASH_REMATCH[2]}
      fi
    else
      text+=$line
      line=''
    fi
  done

  # ``` の後ろに ` がある行は、コードブロックの開始ではなくインラインコード
  if [[ $text =~ ^\ {0,3}(\`\`\`+)[^\`]*$ || $text =~ ^\ {0,3}(~~~+) ]]; then
    fence=${BASH_REMATCH[1]}
  elif [[ $text =~ ^\ {0,3}(#+)([[:space:]]+(.*))?$ ]]; then
    level=${#BASH_REMATCH[1]}
    title=${BASH_REMATCH[3]}
    if ((level <= 2)); then
      if ((section >= 0)); then flush; fi
      section=-1
      title=${title%"${title##*[![:space:]#]}"}
      for i in "${!headings[@]}"; do
        if ((level == 2)) && [[ $title == "${headings[i]}" ]]; then
          section=$i
          found[i]=1
        fi
      done
    fi
  elif ((section >= 0)); then
    if [[ $text =~ ^[[:space:]|:-]*-[[:space:]|:-]*$ && $text == *'|'* ]]; then
      row=''
      continue
    fi
    flush
    if [[ $text == *'|'* ]]; then
      row=$text
    elif meaningful "$text"; then
      filled[section]=1
    fi
  fi
done <<<"$body"
if ((section >= 0)); then flush; fi

status=0
for i in "${!headings[@]}"; do
  if ((!found[i])); then
    echo "本文に見出し「## ${headings[i]}」が無い" >&2
    status=1
  elif ((!filled[i])); then
    echo "「## ${headings[i]}」の中身が無い（見本のまま、コメントだけも中身にしない）" >&2
    status=1
  fi
done
if ((status)); then
  cat >&2 <<'MSG'
書くこと:
  テスト項目: 保証すること（何が壊れたら困るか）と、確かめる条件
  テストで保証していること: 保証すること → テスト名
  変異テストの結果: 壊した内容・落ちたテスト・結果の表
書くことが無い欄には「対象外（理由）」と書く。本文を保存すると、検査は自動で走り直す。
MSG
fi
exit $status
