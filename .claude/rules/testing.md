# Testing

- usecase は testify/mock、`infrastructure/db` は testcontainers（postgres:17）、external は httptest、handler は httptest+Gin。
- 複数ケースはテーブル駆動で書く。
- テストは testcontainers の DB だけを使い、Neon には繋がない。
