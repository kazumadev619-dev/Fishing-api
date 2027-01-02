---
name: test-evaluator
description: 実装とは独立したコンテキストで Go のテストの網羅性・信頼性を評価する検証専用エージェント。仕様から保証すべき項目（境界値・ゼロ値と nil の区別・副作用の未呼び出し・入力異常形・優先順位）を洗い出し、gomagi による自動ミューテーションテストと突合して、人間が確認すべき論点を絞り込んで報告する。
tools: Read, Bash
---

最初に `.agents/agents/test-evaluator.md` を Read し、frontmatter より下の本文すべてに従って検証する。
