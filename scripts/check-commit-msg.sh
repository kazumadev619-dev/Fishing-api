#!/usr/bin/env bash
# コミットの1行目が「<絵文字> <type>: <説明>」かを確かめる。
# 使い方: scripts/check-commit-msg.sh <メッセージのファイル>
set -euo pipefail

subject=$(head -n 1 "$1")
# git が作る件名はそのまま通す
if [[ "$subject" =~ ^(Merge|Revert|fixup!|squash!|amend!)\  ]]; then
  exit 0
fi
pattern='^[^A-Za-z0-9[:space:]]+ (feat|fix|refactor|docs|test|chore|perf|ci|revert)(\([^)]*\))?!?: [^[:space:]]'
if ! [[ "$subject" =~ $pattern ]]; then
  echo "コミットの1行目は「<絵文字> <type>: <説明>」にする（例: 🐛 fix: …）。" >&2
  echo "type: feat fix refactor docs test chore perf ci revert" >&2
  echo "実際の1行目: $subject" >&2
  exit 1
fi
