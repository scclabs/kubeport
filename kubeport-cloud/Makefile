SHELL := /bin/bash
GO ?= go
TAG ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

.PHONY: fmt vet test test-go test-web web build

fmt:
	$(GO) fmt ./...

vet:
	$(GO) vet ./...

test-go:
	$(GO) test ./...

test-web:
	@if command -v bun >/dev/null 2>&1; then \
		(cd web && bun install --frozen-lockfile && bun run --bun tsc --noEmit && bun test); \
	elif [ -x "$$HOME/.bun/bin/bun" ]; then \
		(cd web && "$$HOME/.bun/bin/bun" install --frozen-lockfile && "$$HOME/.bun/bin/bun" run --bun tsc --noEmit && "$$HOME/.bun/bin/bun" test); \
	else \
		echo "bun not found; skipping web tests"; \
	fi

test: test-go test-web

web:
	@if command -v bun >/dev/null 2>&1; then \
		(cd web && bun install --frozen-lockfile && bun run build); \
	elif [ -x "$$HOME/.bun/bin/bun" ]; then \
		(cd web && "$$HOME/.bun/bin/bun" install --frozen-lockfile && "$$HOME/.bun/bin/bun" run build); \
	elif command -v npm >/dev/null 2>&1; then \
		(cd web && npm install --no-package-lock && npm run build); \
	fi

build: web
	@mkdir -p bin
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w -X main.Version=$(TAG)" -o bin/kp-cloud ./cmd/kp-cloud
