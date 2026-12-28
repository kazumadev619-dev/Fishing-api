#!/usr/bin/env bash
# わざと違反したコード（lintfixture タグ）の「// want」の行が、すべて forbidigo に指摘されることを確かめる。
# 使い方: scripts/check-lint-fixture.sh（golangci-lint が PATH にあること）
set -euo pipefail

f=internal/interface/handler/lintfixture_violations.go
want=$(grep -n '// want' "$f" | cut -d: -f1 | sort -n)
# CI では lint.yml の action が入れた golangci-lint を使い、PATH に無ければ同じ版を go run で動かす
lint=(golangci-lint)
command -v golangci-lint >/dev/null || lint=(go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0)
got=$({ "${lint[@]}" run --build-tags lintfixture --enable-only forbidigo \
  --max-issues-per-linter=0 --max-same-issues=0 ./internal/interface/handler/ || true; } |
  grep -oE 'lintfixture_violations\.go:[0-9]+' | cut -d: -f2 | sort -nu)

if [ "$want" != "$got" ]; then
  echo "fixture の指摘がずれている。期待した行（左）と、指摘された行（右）:" >&2
  diff <(echo "$want") <(echo "$got") >&2 || true
  exit 1
fi
echo "fixture: $(echo "$want" | wc -l) 行すべて指摘された"
