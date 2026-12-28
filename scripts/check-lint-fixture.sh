#!/usr/bin/env bash
# わざと違反したコード（lintfixture タグ）の「// want」の行が、すべて forbidigo に指摘されることを確かめる。
# 使い方: scripts/check-lint-fixture.sh（golangci-lint が PATH にあること。CI では lint.yml の action が入れる）
set -euo pipefail

if ! command -v golangci-lint >/dev/null; then
  echo "golangci-lint が PATH に無い。入れてから流す" >&2
  exit 1
fi

f=internal/interface/handler/lintfixture_violations.go
want=$(grep -n '// want' "$f" | cut -d: -f1 | sort -n)
out=$(golangci-lint run --build-tags lintfixture --enable-only forbidigo \
  --max-issues-per-linter=0 --max-same-issues=0 ./internal/interface/handler/ 2>&1 || true)
got=$(echo "$out" | grep -oE 'lintfixture_violations\.go:[0-9]+' | cut -d: -f2 | sort -nu || true)

if [[ "$want" != "$got" ]]; then
  echo "fixture の指摘がずれている。期待した行（左）と、指摘された行（右）:" >&2
  diff <(echo "$want") <(echo "$got") >&2 || true
  echo "--- golangci-lint の出力 ---" >&2
  echo "$out" >&2
  exit 1
fi
echo "fixture: $(echo "$want" | wc -l) 行すべて指摘された"
