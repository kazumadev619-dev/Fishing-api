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
# 既定の対象から外すのは、testcontainers-go のテストがある internal/infrastructure/db・cache と cmd/server・cmd/migrate
#（開発用の cmd/respcompare も含めない）。生成コードは gomagi が外す。
# PKG に db・cache・cmd/server・cmd/migrate を渡さない（対象になり、コンテナが動く）。./... と空の PKG= も全部が対象になる。
# 例: make mutate PKG=./internal/usecase/score/...
# 例: make mutate-diff BASE=origin/main
GOMAGI_VERSION := v0.11.1
GOMAGI_FLAGS := --include-mutators remove-calls,zero-returns,force-conditions --cache-mutants
PKG ?= ./internal/domain/... ./internal/usecase/... ./internal/interface/... ./internal/infrastructure/external/... ./internal/infrastructure/email/... ./pkg/... ./config/...
BASE ?= origin/main
mutate:
	go run github.com/nao1215/gomagi/cmd/gomagi@$(GOMAGI_VERSION) run $(GOMAGI_FLAGS) $(PKG)

# --diff は指定した版と作業ツリーを比べるので、分岐点を渡して BASE の先の変更を混ぜない。
mutate-diff:
	base=$$(git merge-base $(BASE) HEAD) && go run github.com/nao1215/gomagi/cmd/gomagi@$(GOMAGI_VERSION) run --diff $$base $(GOMAGI_FLAGS) $(PKG)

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
