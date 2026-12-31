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

.PHONY: frontend frontend-test
frontend/node_modules/.installed: frontend/package.json frontend/package-lock.json
	cd frontend && npm ci --ignore-scripts --no-audit --no-fund && touch node_modules/.installed

frontend: frontend/node_modules/.installed
	cd frontend && npm run build

frontend-test: frontend/node_modules/.installed
	cd frontend && npm test

build: frontend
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
	timeout --kill-after=40s 310s bash scripts/smoke.sh qwen-pair "./$(API_BINARY)" "./$(MIGRATE_BINARY)"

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

check: frontend frontend-test fmt-check vet test test-race test-db

WEB_COMPOSE = docker compose -p agentflow-web -f deploy/compose/compose.yml -f deploy/compose/web.yml
.PHONY: web web-stop
web: frontend
	CGO_ENABLED=0 GOOS=linux go build -o bin/web-api ./cmd/api
	CGO_ENABLED=0 GOOS=linux go build -o bin/web-migrate ./cmd/migrate
	CGO_ENABLED=0 GOOS=linux go build -o bin/web-govern ./cmd/govern
	chmod 755 bin/web-api bin/web-migrate bin/web-govern
	tar cf - deploy/compose/Dockerfile bin/web-api bin/web-migrate bin/web-govern migrations | docker build -t agentflow-web:local -f deploy/compose/Dockerfile -
	$(WEB_COMPOSE) up -d
	curl --retry 15 --retry-connrefused --retry-delay 1 -fsS "http://127.0.0.1:$${AF_WEB_PORT:-8080}/readyz"

web-stop:
	$(WEB_COMPOSE) down

.PHONY: web-local
web-local: build
	$(WEB_COMPOSE) up -d --wait postgres redis
	$(WEB_COMPOSE) stop api
	@AF_DATABASE_URL="postgres://agentflow:$${AF_POSTGRES_PASSWORD}@127.0.0.1:$${AF_POSTGRES_PORT:-5432}/agentflow?sslmode=disable" \
	AF_REDIS_ADDR="127.0.0.1:$${AF_REDIS_PORT:-6379}" AF_HTTP_ADDR="127.0.0.1:$${AF_WEB_PORT:-8080}" \
	AF_WEB=1 AF_GOVERNANCE="$${AF_GOVERNANCE:-single-mock}" AF_QWEN_RESIDENT=1 AF_QUOTA_TPM="$${AF_QUOTA_TPM:-3000}" ./bin/agentflow-api

# Explicit opt-in only. The live client uses its configured subscription.
.PHONY: agent-eval
agent-eval:
	@test -n "$$AF_EVAL_CLI" && test -n "$$AF_EVAL_MODEL" || { echo 'Set AF_EVAL_CLI and AF_EVAL_MODEL'; exit 1; }
	go build -o bin/agentflow-mcp ./cmd/mcp
	AF_TEST_MCP="$(CURDIR)/bin/agentflow-mcp" go test -tags=agenteval -timeout=12m -count=1 -v -run '^TestLiveDiagnosis$$' ./internal/governance
