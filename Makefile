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
REGISTRY ?= ghcr.io/scclabs/kubeport
TAG      ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
GO       ?= go
GOFLAGS  ?=
MOD      ?=

CONTROLLER_GEN   ?= controller-gen
GOLANGCI_LINT    ?= golangci-lint
ENVTEST_K8S      ?= 1.34.1
LOCALBIN         := $(CURDIR)/bin
SETUP_ENVTEST    := $(LOCALBIN)/setup-envtest
CONTROLLER_TOOLS_VERSION := v0.19.0
GOLANGCI_LINT_VERSION    := v2.13.1

CRD_DIR   := charts/kp-cluster/crds
RBDIR     := charts/kp-cluster/rbac

# apis/ is its own Go module (github.com/scclabs/kubeport/apis), so the root
# `go` commands stop at its directory: ./... does not descend into it, and
# controller-gen run from here cannot see its packages. Every target that has
# to cross that seam does so explicitly, from inside apis/, with paths made
# absolute here so the artifact locations stay the same as before.
APIS_DIR  := $(CURDIR)/apis
BOILERPLATE := $(CURDIR)/hack/boilerplate.go.txt

BINARIES := kpctl kp-hub kp-cluster-agent kp-fileagent kp-all-in-one kp-operator-core kp-operator-workload

.PHONY: all
all: fmt vet generate manifests build

##@ Development

.PHONY: fmt
fmt: ## Format all Go sources (root module and apis/).
	$(GO) fmt ./...
	@cd $(APIS_DIR) && $(GO) fmt ./...

.PHONY: vet
vet: ## Run go vet.
	$(GO) vet ./...
	@cd $(APIS_DIR) && $(GO) vet ./...

.PHONY: build
build: web ## Build every binary into bin/.
	@mkdir -p bin
	@for b in $(BINARIES); do \
		echo "building bin/$$b"; \
		tags=""; if [ "$$b" = "kp-hub" ]; then tags="-tags console"; fi; \
		CGO_ENABLED=0 $(GO) build $(GOFLAGS) $$tags -trimpath -o bin/$$b ./cmd/$$b || exit 1; \
	done

# The web/ lockfile is bun.lock, so bun is preferred; npm works too and is what
# a contributor without bun will have.
.PHONY: web
web: ## Build the console bundle into web/dist (embedded into kp-hub).
	@cd web && { command -v bun >/dev/null 2>&1 && bun install --frozen-lockfile && bun run build; } \
		|| { command -v npm >/dev/null 2>&1 && npm install --no-package-lock && npm run build; } \
		|| { echo "neither bun nor npm found; skipping console build"; exit 0; }

.PHONY: web-dev
web-dev: ## Run the console dev server against a local hub.
	@cd web && { command -v bun >/dev/null 2>&1 && bun install && bun run dev; } || npm install --no-package-lock && npm run dev

.PHONY: run-hub
run-hub: ## Run kp-hub locally.
	$(GO) run ./cmd/kp-hub

.PHONY: run-kpctl
run-kpctl: ## Run kpctl locally.
	$(GO) run ./cmd/kpctl --

##@ Code generation

.PHONY: tools
tools: $(LOCALBIN) ## Install pinned generator binaries into bin/.
	@GOBIN=$(LOCALBIN) $(GO) install sigs.k8s.io/controller-tools/cmd/controller-gen@$(CONTROLLER_TOOLS_VERSION)
	@GOBIN=$(LOCALBIN) $(GO) install sigs.k8s.io/controller-runtime/tools/setup-envtest@latest

.PHONY: generate
generate: ## Generate DeepCopy implementations for every API group.
	@cd $(APIS_DIR) && $(CONTROLLER_GEN) object:headerFile=$(BOILERPLATE) paths=./...

.PHONY: manifests
manifests: ## Render CRDs into the cluster chart (also the envtest fixture).
	@mkdir -p $(CRD_DIR) $(RBDIR)
	@cd $(APIS_DIR) && $(CONTROLLER_GEN) crd paths=./... \
		output:crd:artifacts:config=$(CURDIR)/$(CRD_DIR)
	$(CONTROLLER_GEN) rbac:roleName=kubeport-controller \
		paths=./modules/... paths=./hub/... \
		output:rbac:artifacts:config=$(RBDIR)

##@ Testing

.PHONY: test
test: manifests $(SETUP_ENVTEST) ## Unit + control-plane tests. Scope with MOD=devbox.
	KUBEBUILDER_ASSETS="$$($(SETUP_ENVTEST) use $(ENVTEST_K8S) --bin-dir $(LOCALBIN) -p path)" \
		$(GO) test $(if $(MOD),./modules/$(MOD)/...,./...)
ifeq ($(MOD),)
	@cd $(APIS_DIR) && $(GO) test ./...
endif

.PHONY: test-integration
test-integration: $(SETUP_ENVTEST) manifests ## envtest integration tests (needs manifests).
	@echo "envtest assets: KUBEBUILDER_ASSETS=$$($(SETUP_ENVTEST) use $(ENVTEST_K8S) --bin-dir $(LOCALBIN) -p path)"
	KUBEBUILDER_ASSETS="$$($(SETUP_ENVTEST) use $(ENVTEST_K8S) --bin-dir $(LOCALBIN) -p path)" \
		$(GO) test -tags=integration -count=1 -timeout 20m ./modules/... ./hub/...

.PHONY: lint
lint: ## Architectural firewall + static checks (golangci-lint with depguard).
	$(GOLANGCI_LINT) run ./...
	@cd $(APIS_DIR) && $(GOLANGCI_LINT) run ./...

.PHONY: verify
verify: generate manifests ## Fail if generated files are stale.
	@# Only the files controller-gen owns. Comparing every '*.go' made this gate
	@# equivalent to "refuse to run on a dirty tree" — a working change always
	@# failed it, so the one thing it exists to catch went unnoticed.
	@git diff --exit-code --stat -- '*zz_generated*.go' 'charts/kp-cluster/rbac' || \
		{ echo "generated files are stale: run 'make generate manifests' and commit"; exit 1; }

$(LOCALBIN):
	@mkdir -p $(LOCALBIN)

$(SETUP_ENVTEST): | $(LOCALBIN)
	@GOBIN=$(LOCALBIN) $(GO) install sigs.k8s.io/controller-runtime/tools/setup-envtest@latest

##@ Packaging

.PHONY: images
images: ## Build multi-arch-free local images for every component.
	@for b in kp-hub kp-cluster-agent kp-fileagent kp-all-in-one kp-operator-core kp-operator-workload; do \
		docker build --build-arg BIN=$$b -t $(REGISTRY)/$$b:$(TAG) . || exit 1; \
	done

.PHONY: chart-hub
chart-hub: ## Package the hub chart.
	helm package charts/kp-hub --destination dist

.PHONY: chart-cluster
chart-cluster: ## Package the cluster chart.
	helm package charts/kp-cluster --destination dist

.PHONY: help
help: ## Show this help.
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} \
		/^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-22s\033[0m %s\n", $$1, $$2 } \
		/^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) }' $(MAKEFILE_LIST)

.DEFAULT_GOAL := help
