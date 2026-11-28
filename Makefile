export GOTOOLCHAIN := local

.DEFAULT_GOAL := check

GOFMT := $(shell go env GOROOT)/bin/gofmt
API_BINARY := bin/agentflow-api

.PHONY: fmt fmt-check vet test test-race build smoke check

fmt:
	"$(GOFMT)" -w ./cmd

fmt-check:
	@unformatted=$$("$(GOFMT)" -l ./cmd) && \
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
	timeout --kill-after=1s 5s "./$(API_BINARY)"

check: fmt-check vet test test-race smoke
