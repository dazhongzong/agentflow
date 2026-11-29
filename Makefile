export GOTOOLCHAIN := local

.DEFAULT_GOAL := check

GOFMT := $(shell go env GOROOT)/bin/gofmt
API_BINARY := bin/agentflow-api

.PHONY: fmt fmt-check vet test test-race build smoke check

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

smoke: build
	timeout --kill-after=2s 20s bash scripts/smoke.sh "./$(API_BINARY)"

check: fmt-check vet test test-race smoke
