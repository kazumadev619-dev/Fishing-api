.PHONY: run build test test-short cover mutate mutate-diff lint sqlc-gen openapi-gen redis-up redis-down migrate

run:
	go run ./cmd/server

build:
	go build -o bin/server ./cmd/server

test:
	go test ./... -v

test-short:
	go test ./... -short -v

# cover: 全体カバレッジを計測し 80% 未満なら fail する。
# 生成コード（db/generated・internal/interface/openapi）はテスト対象外のため計測から除外する。
cover:
	go test ./... -race -count=1 -coverprofile=coverage.out -covermode=atomic
	@grep -Ev "db/generated|internal/interface/openapi" coverage.out > coverage.filtered.out
	@go tool cover -func=coverage.filtered.out | tail -1
	@COV=$$(go tool cover -func=coverage.filtered.out | tail -1 | awk '{print $$3}' | tr -d %); \
		awk -v c="$$COV" 'BEGIN{exit !(c+0<80)}' && { echo "coverage $$COV% < 80%"; exit 1; } || echo "coverage $$COV% OK (>= 80%)"

# mutate / mutate-diff: gomagi による自動ミューテーションテストを実行する。
# 公式ドキュメント: https://github.com/nao1215/gomagi
# testcontainers-go を起動する db/cache と生成コード（db/generated・_gen.go）は既定対象から除外する。
# 例: make mutate PKG=./internal/usecase/score/...
# 例: make mutate-diff BASE=origin/main
GOMAGI_VERSION := v0.11.1
GOMAGI_FLAGS := --include-mutators remove-calls,zero-returns,force-conditions --exclude '_gen\.go$$' --cache-mutants
PKG ?= ./internal/domain/... ./internal/usecase/... ./internal/interface/... ./internal/infrastructure/external/...
BASE ?= origin/main
mutate:
	@if command -v gomagi >/dev/null 2>&1; then \
		gomagi run $(GOMAGI_FLAGS) $(PKG); \
	else \
		go run github.com/nao1215/gomagi/cmd/gomagi@$(GOMAGI_VERSION) run $(GOMAGI_FLAGS) $(PKG); \
	fi

mutate-diff:
	@if command -v gomagi >/dev/null 2>&1; then \
		gomagi run --diff $(BASE) $(GOMAGI_FLAGS) $(PKG); \
	else \
		go run github.com/nao1215/gomagi/cmd/gomagi@$(GOMAGI_VERSION) run --diff $(BASE) $(GOMAGI_FLAGS) $(PKG); \
	fi

lint:
	golangci-lint run

sqlc-gen:
	sqlc generate

openapi-gen:
	go tool oapi-codegen -config api/oapi-codegen.yaml api/openapi.yaml

redis-up:
	docker-compose up -d redis

redis-down:
	docker-compose down

migrate:
	go run ./cmd/migrate
