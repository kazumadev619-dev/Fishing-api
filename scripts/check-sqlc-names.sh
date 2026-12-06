#!/usr/bin/env bash
# db/queries の各文の直前に `-- name:` があるかを確かめる。
# sqlc は注釈の無い文を終了コード 0 で黙って無視するので、生成差分の確認では捕まらない。
# 使い方: scripts/check-sqlc-names.sh [ファイル...]
set -euo pipefail

if [[ $# -eq 0 ]]; then
  set -- db/queries/*.sql
fi

# ponytail: 行コメントと '...' だけを読み飛ばす。/* */ や $$ を使うクエリが出たら足す
awk '
  FNR == 1 { named = 0; inside = 0 }
  /^[[:space:]]*--[[:space:]]*name:/ {
    if (inside) { printf "%s:%d: 前の文が ; で終わっていない\n", FILENAME, FNR; bad = 1; inside = 0 }
    named = 1; next
  }
  {
    line = $0
    gsub(/\047[^\047]*\047/, "", line)
    sub(/--.*/, "", line)
    n = split(line, parts, ";")
    for (i = 1; i <= n; i++) {
      if (!inside && parts[i] ~ /[^[:space:]]/) {
        if (!named) { printf "%s:%d: 文の直前に -- name: がない\n", FILENAME, FNR; bad = 1 }
        named = 0; inside = 1
      }
      if (i < n) inside = 0
    }
  }
  END { exit bad }
' "$@"
