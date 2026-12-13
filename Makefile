export GOTOOLCHAIN := local

.DEFAULT_GOAL := check

GOFMT := $(shell go env GOROOT)/bin/gofmt
API_BINARY := bin/agentflow-api
MIGRATE_BINARY := bin/agentflow-migrate

.PHONY: fmt fmt-check vet test test-race build build-migrate migrate-up smoke test-db load governance-demo isolation attribution qwen qwen-pair check

fmt:
	"$(GOFMT)" -w .

fmt-check:
	@unformatted=$$("$(GOFMT)" -l .) && \
		if [ -n "$$unformatted" ]; then printf '%s\n' "$$unformatted"; exit 1; fi

vet:
	go vet ./...

test:
	go test -count=1 -timeout=30s ./...

test-race:
	go test -race -count=1 -timeout=60s ./...

build:
	go build -o "$(API_BINARY)" ./cmd/api

build-migrate:
	go build -o "$(MIGRATE_BINARY)" ./cmd/migrate

migrate-up: build-migrate
	"./$(MIGRATE_BINARY)" up

smoke: build
	timeout --kill-after=40s 180s bash scripts/smoke.sh smoke "./$(API_BINARY)"

.PHONY: agent-demo
agent-demo: build build-migrate
	go build -o bin/agentflow-mcp ./cmd/mcp
	go build -o bin/agentflow-govern ./cmd/govern
	bash scripts/smoke.sh agent-demo "./$(API_BINARY)" "./$(MIGRATE_BINARY)"

qwen-pair: build build-migrate
	timeout --kill-after=40s 260s bash scripts/smoke.sh qwen-pair "./$(API_BINARY)" "./$(MIGRATE_BINARY)"

qwen: build build-migrate
	timeout --kill-after=40s 180s bash scripts/smoke.sh qwen "./$(API_BINARY)" "./$(MIGRATE_BINARY)"

attribution: build build-migrate
	timeout --kill-after=40s 180s bash scripts/smoke.sh attribution "./$(API_BINARY)" "./$(MIGRATE_BINARY)"

isolation: build build-migrate
	timeout --kill-after=40s 180s bash scripts/smoke.sh isolation "./$(API_BINARY)" "./$(MIGRATE_BINARY)"

governance-demo: build build-migrate
	timeout --kill-after=40s 160s bash scripts/smoke.sh governance "./$(API_BINARY)" "./$(MIGRATE_BINARY)"

load: build build-migrate
	timeout --kill-after=40s 200s bash scripts/smoke.sh load "./$(API_BINARY)" "./$(MIGRATE_BINARY)"

test-db: build build-migrate
	timeout --kill-after=40s 240s bash scripts/smoke.sh integration "./$(API_BINARY)" "./$(MIGRATE_BINARY)"

check: fmt-check vet test test-race test-db
