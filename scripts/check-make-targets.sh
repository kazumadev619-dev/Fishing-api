#!/usr/bin/env bash
# 文書に出る `make <target>` が Makefile にあるかを確かめる。
# 使い方: scripts/check-make-targets.sh [文書...]
set -euo pipefail

if [[ $# -eq 0 ]]; then
  set -- README.md CONTRIBUTING.md CLAUDE.md .github/PULL_REQUEST_TEMPLATE.md \
    docs/goose-adopt-production.md .claude/rules/*.md
fi

# 文書が無いと grep の失敗が下の || true に隠れて素通りするので、先に確かめる
for doc in "$@"; do
  if [[ ! -f "$doc" ]]; then
    echo "文書が無い: $doc" >&2
    exit 1
  fi
done

# コードとして書かれた箇所（` の直後か行頭）だけを拾う
used=$(grep -hoE '(^[[:space:]]*|`)make [a-z][a-z0-9-]*' "$@" | awk '{ print $NF }' | sort -u || true)
status=0
for target in $used; do
  if ! grep -qE "^${target}:" Makefile; then
    echo "make ${target} は Makefile に無い" >&2
    status=1
  fi
done
exit $status
