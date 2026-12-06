#!/usr/bin/env bash
# usecase 層のカバレッジが 90% 未満なら失敗する（全体の 80% は make cover が見る）。
set -euo pipefail

profile=$(mktemp)
trap 'rm -f "$profile"' EXIT
go test ./internal/usecase/... -coverprofile="$profile" >/dev/null
total=$(go tool cover -func="$profile" | awk 'END { sub(/%/, "", $3); print $3 }')
if awk -v c="$total" 'BEGIN { exit !(c + 0 < 90) }'; then
  echo "usecase coverage ${total}% < 90%" >&2
  exit 1
fi
echo "usecase coverage ${total}% OK (>= 90%)"
