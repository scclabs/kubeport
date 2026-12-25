# Copyright 2026 The scclabs Authors.
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

SHELL := /bin/bash

MODULE   := github.com/scclabs/kubeport
IMAGE    ?= ghcr.io/scclabs/kubeport
TAG      ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
GO       ?= go
GOFLAGS  ?=

GOLANGCI_LINT ?= golangci-lint
LOCALBIN      := $(CURDIR)/bin

# air is a dev-only tool: prefer whatever the user already installed (PATH,
# then the usual Go/Homebrew locations) and only fall back to a pinned copy.
# The fallback lives in bin/tools/ because bin/air is air's own build tmp_dir
# (see .air.apiserver.toml) — a binary installed there would block it.
AIR           ?=
AIR_VERSION   ?= v1.67.4
AIR_TOOLS     := $(LOCALBIN)/tools/air
AIR_CANDIDATES = $(AIR) $(shell command -v air 2>/dev/null) \
	$(HOME)/go/bin/air $(HOME)/.go/path/bin/air \
	/opt/homebrew/bin/air /usr/local/bin/air $(AIR_TOOLS)
find_air = for c in $(AIR_CANDIDATES); do if [ -f "$$c" ] && [ -x "$$c" ]; then echo "$$c"; exit 0; fi; done; exit 1

COMMIT     := $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
BUILD_DATE := $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
VERSION    ?= $(TAG)

LDFLAGS := -s -w \
	-X $(MODULE)/pkg/version.Version=$(VERSION) \
	-X $(MODULE)/pkg/version.Commit=$(COMMIT) \
	-X $(MODULE)/pkg/version.BuildDate=$(BUILD_DATE)

BINARIES := kp-apiserver

LISTEN_ADDR    ?= 127.0.0.1:8080
CLUSTER_NAME   ?= $(or $(shell kubectl config current-context 2>/dev/null),local)
KEYS_FILE      ?= $(KP_APISERVER_KEYS_FILE)
API_ARGS       ?= $(DEV_APISERVER_ARGS)

define RUN_API_ENV
allow_anon="$${KP_APISERVER_ALLOW_ANONYMOUS:-}"; \
if [ -z "$$allow_anon" ]; then \
	if [ -n "$(KEYS_FILE)" ] || [ -n "$${KP_APISERVER_TRUSTED_JWKS_URL:-}" ]; then \
		allow_anon=false; \
	else \
		case " $(API_ARGS) " in \
			*--keys-file*|*--trusted-jwks-url*) allow_anon=false ;; \
			*) allow_anon=true ;; \
		esac; \
	fi; \
fi; \
auth_mode="anonymous=$$allow_anon"; \
if [ -n "$(KEYS_FILE)" ]; then auth_mode="keys=$(KEYS_FILE)"; fi; \
echo "kp-apiserver dev: http://$(LISTEN_ADDR) (cluster=$(CLUSTER_NAME), $$auth_mode)"; \
export KP_APISERVER_DEBUG="$${KP_APISERVER_DEBUG:-true}" \
	KP_APISERVER_LISTEN_ADDR="$(LISTEN_ADDR)" \
	KP_APISERVER_CLUSTER_NAME="$(CLUSTER_NAME)" \
	KP_APISERVER_KEYS_FILE="$(KEYS_FILE)" \
	KP_APISERVER_ALLOW_ANONYMOUS="$$allow_anon" \
	API_ARGS='$(API_ARGS)';
endef

##@ Build & Run

WEB_DIR ?= web
BUN     ?= bun

.PHONY: web-install
web-install: ## Install console dependencies from web/bun.lock.
	cd $(WEB_DIR) && $(BUN) install --frozen-lockfile

.PHONY: web-verify
web-verify: web-install ## Type-check the console (tsc --noEmit).
	cd $(WEB_DIR) && $(BUN) run verify

.PHONY: web-test
web-test: web-install ## Run console unit tests (bun test).
	cd $(WEB_DIR) && $(BUN) test

.PHONY: web-build
web-build: web-install ## Build the console bundle embedded into kp-apiserver.
	cd $(WEB_DIR) && $(BUN) run build
	@touch $(WEB_DIR)/dist/.gitkeep

.PHONY: web-dev
web-dev: web-install ## Run the Vite dev server (proxies /v1 to KP_CONSOLE_API).
	cd $(WEB_DIR) && $(BUN) run dev

.PHONY: build
build: web-build $(BINARIES) ## Build kp-apiserver binary into bin/.

.PHONY: $(BINARIES)
$(BINARIES):
	@mkdir -p $(LOCALBIN)
	$(GO) build $(GOFLAGS) -trimpath -ldflags "$(LDFLAGS)" -o $(LOCALBIN)/$@ ./cmd/$@

.PHONY: ensure-air
ensure-air: ## Verify air is installed, preferring a system copy; install a pinned copy otherwise.
	@mkdir -p $(LOCALBIN); \
	if [ -f "$(LOCALBIN)/air" ]; then \
		echo "ensure-air: removing stale $(LOCALBIN)/air (that path is air's build tmp_dir)" >&2; \
		rm -f "$(LOCALBIN)/air"; \
	fi; \
	if ! ( $(call find_air) ) >/dev/null 2>&1; then \
		echo "ensure-air: no system air found; installing $(AIR_VERSION) into $(LOCALBIN)/tools" >&2; \
		$(MAKE) --no-print-directory $(AIR_TOOLS) || exit 1; \
	fi; \
	echo "ensure-air: using $$($(call find_air))"

.PHONY: run-api
run-api: ## Run the stateless single-cluster kp-apiserver locally (debug).
	@$(RUN_API_ENV) exec $(GO) run $(GOFLAGS) ./cmd/kp-apiserver $(API_ARGS)

.PHONY: watch-api dev-apiserver
watch-api: ensure-air ## Hot-reload kp-apiserver via air.
	@$(RUN_API_ENV) exec "$$($(call find_air))" -c .air.apiserver.toml

dev-apiserver: watch-api

.PHONY: clean
clean: ## Remove compiled binaries.
	rm -rf $(LOCALBIN) dist

##@ Testing & Verification

E2E_KUBE_CONTEXT ?= bz1-dev1

.PHONY: test
test: web-test ## Run unit, boundary, integration, and hermetic E2E tests.
	$(GO) test ./...

.PHONY: test-e2e
test-e2e: web-build ## Run hermetic black-box subprocess + full-stack web E2E suite.
	$(GO) test -v -count=1 ./test/e2e/...

.PHONY: test-e2e-cluster
test-e2e-cluster: web-build ## Run isolated zero-orphan E2E suite against live Kubernetes dev cluster (default bz1-dev1).
	KP_E2E_CLUSTER=1 KP_E2E_KUBE_CONTEXT=$(E2E_KUBE_CONTEXT) $(GO) test -v -count=1 -run TestE2E_LiveCluster ./test/e2e/...

.PHONY: fmt
fmt: ## Format Go sources.
	$(GO) fmt ./...

.PHONY: vet
vet: ## Run go vet.
	$(GO) vet ./...

.PHONY: verify
verify: ## Verify formatting and go vet.
	@test -z "$$(gofmt -l .)" || { echo "Unformatted Go files:"; gofmt -l .; exit 1; }
	$(GO) vet ./...

.PHONY: lint
lint: ## Run golangci-lint (includes architectural depguard rules).
	$(GOLANGCI_LINT) run ./...

$(LOCALBIN):
	@mkdir -p $(LOCALBIN)

$(AIR_TOOLS): | $(LOCALBIN)
	@mkdir -p $(LOCALBIN)/tools
	GOBIN=$(LOCALBIN)/tools $(GO) install github.com/air-verse/air@$(AIR_VERSION)

##@ Contracts

.PHONY: sync-crds
sync-crds: ## Regenerate contracts/crds/ from the subchart versions pinned in charts/kubeport/Chart.yaml.
	./hack/sync-crds.sh

.PHONY: verify-crds
verify-crds: ## Fail when contracts/crds/ drifted from charts/kubeport/Chart.yaml.
	./hack/sync-crds.sh --check

.PHONY: sync-skills
sync-skills: ## Regenerate skills/kubeport/examples/ from contracts/examples.go.
	$(GO) run ./hack/sync-skills

.PHONY: verify-skills
verify-skills: ## Fail when skills/kubeport/examples/ drifted from contracts/examples.go.
	$(GO) run ./hack/sync-skills --check

##@ Packaging

.PHONY: images
images: ## Build local kp-apiserver container image.
	docker build --build-arg BIN=kp-apiserver --build-arg VERSION=$(TAG) --build-arg COMMIT=$(COMMIT) --build-arg BUILD_DATE=$(BUILD_DATE) -t $(IMAGE):$(TAG) .

.PHONY: chart
chart: ## Package the kubeport Helm chart into dist/.
	@mkdir -p dist
	helm dependency build charts/kubeport
	helm package charts/kubeport --destination dist

.PHONY: help
help: ## Show this help.
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} \
		/^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-22s\033[0m %s\n", $$1, $$2 } \
		/^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) }' $(MAKEFILE_LIST)

.DEFAULT_GOAL := help
