#!/usr/bin/env bash
# 適用済みの migration は書き換えない（ADR 0007）。base からの差分で、追加だけを許す。
# 使い方: scripts/check-migrations-append-only.sh <base のコミット>
set -euo pipefail

changed=$(git diff --no-renames --diff-filter=a --name-status "$1...HEAD" -- 'db/migrations/*.sql')
if [[ -n "$changed" ]]; then
  echo "既存の migration は変えられない。新しい番号の migration を足すこと:" >&2
  echo "$changed" >&2
  exit 1
fi
