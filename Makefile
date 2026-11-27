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

CONTROLLER_GEN   ?= $(CURDIR)/bin/controller-gen
GOLANGCI_LINT    ?= golangci-lint
ENVTEST_K8S      ?= 1.34.1
LOCALBIN         := $(CURDIR)/bin
SETUP_ENVTEST    := $(LOCALBIN)/setup-envtest
AIR              ?= $(shell command -v air 2>/dev/null || echo $(LOCALBIN)/air)
AIR_VERSION      ?= latest
CONTROLLER_TOOLS_VERSION := v0.19.0
GOLANGCI_LINT_VERSION    := v2.13.1
APISERVER_ARGS     ?=
DEV_APISERVER_ARGS ?= --allow-anonymous --debug --listen-addr=127.0.0.1:8080

CRD_DIR   := charts/kp-cluster/crds
RBDIR     := charts/kp-cluster/rbac

# apis/ is its own Go module (github.com/scclabs/kubeport/apis), so the root
# `go` commands stop at its directory: ./... does not descend into it, and
# controller-gen run from here cannot see its packages. Every target that has
# to cross that seam does so explicitly, from inside apis/, with paths made
# absolute here so the artifact locations stay the same as before.
APIS_DIR  := $(CURDIR)/apis
BOILERPLATE := $(CURDIR)/hack/boilerplate.go.txt

COMMIT   ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
BUILD_DATE ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
# One list for every BINARIES entry, so the two stanzas below must stay in step
# with the same list in the Dockerfile.
#
# A -X entry is discarded, silently, unless the binary actually reads the
# variable: pkg/version and apiserver are plain variables, so a binary that
# never mentions them does not link the package and the link flag has no symbol
# to write. The three pkg/version stamps are read by kpctl, image-helper and —
# for the operators — pkg/operators.Run, which logs them at startup; that call
# is why kp-all-in-one and the two operator bundles carry a commit.
# apiserver.Version is read by cmd/kp-apiserver alone, so the other binaries
# discard that one entry, which is harmless.
LDFLAGS  := -s -w \
	-X $(MODULE)/pkg/version.Version=$(TAG) \
	-X $(MODULE)/pkg/version.Commit=$(COMMIT) \
	-X $(MODULE)/pkg/version.BuildDate=$(BUILD_DATE) \
	-X $(MODULE)/apiserver.Version=$(TAG)

BINARIES := kpctl kp-apiserver kp-fileagent kp-all-in-one kp-operator-core kp-operator-workload image-helper kp-devbox-init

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
build: ## Build every binary into bin/.
	@mkdir -p bin
	@for b in $(BINARIES); do \
		echo "building bin/$$b"; \
		CGO_ENABLED=0 $(GO) build $(GOFLAGS) -trimpath -ldflags "$(LDFLAGS)" -o bin/$$b ./cmd/$$b || exit 1; \
	done

.PHONY: cloud-build
cloud-build: ## Build kubeport-cloud binary and console bundle (subproject).
	$(MAKE) -C kubeport-cloud build

.PHONY: cloud-test
cloud-test: ## Run kubeport-cloud Go and frontend tests (subproject).
	$(MAKE) -C kubeport-cloud test

.PHONY: run-apiserver
run-apiserver: ## Run kp-apiserver locally.
	$(GO) run ./cmd/kp-apiserver $(APISERVER_ARGS)

.PHONY: dev-apiserver
dev-apiserver: | $(LOCALBIN) ## Run kp-apiserver with Go + inspector.html hot reload (loopback dev mode).
	@if [ ! -x "$(AIR)" ]; then $(MAKE) $(LOCALBIN)/air; fi
	KP_APISERVER_INSPECTOR_FILE=apiserver/server/inspector.html $(AIR) -c .air.apiserver.toml -- $(DEV_APISERVER_ARGS)

.PHONY: run-kpctl
run-kpctl: ## Run kpctl locally.
	$(GO) run ./cmd/kpctl --

##@ Code generation

.PHONY: tools
tools: $(LOCALBIN) ## Install pinned generator binaries into bin/.
	@GOBIN=$(LOCALBIN) $(GO) install sigs.k8s.io/controller-tools/cmd/controller-gen@$(CONTROLLER_TOOLS_VERSION)
	@GOBIN=$(LOCALBIN) $(GO) install sigs.k8s.io/controller-runtime/tools/setup-envtest@latest

.PHONY: generate
generate: $(CONTROLLER_GEN) ## Generate DeepCopy implementations for every API group.
	@cd $(APIS_DIR) && $(CONTROLLER_GEN) object:headerFile=$(BOILERPLATE) paths=./...

.PHONY: manifests
manifests: $(CONTROLLER_GEN) ## Render CRDs into the cluster chart (also the envtest fixture).
	@mkdir -p $(CRD_DIR) $(RBDIR)
	@# allowDangerousTypes is on for exactly two fields, both of them quantities
	@# a reader orders rather than formats. TrainMetric.Value is the number a
	@# workload reported about itself; controller-gen refuses float64 by default
	@# because a JSON number's precision varies by language, and it suggests
	@# serializing as a string instead. For a measured quantity that is the wrong
	@# trade: a string cannot be ordered, so every consumer — the ladder that picks
	@# the fastest step, the console, kpctl — would have to parse it and decide what
	@# to do with a value that is not a number, and the CRD could no longer say the
	@# field is a measurement at all. BenchmarkResult.ScalingEfficiency is the same
	@# argument one step on: it is a ratio of two such numbers, so its own shape is
	@# not a choice — a string would make "0.92" and "0.92" incomparable in exactly
	@# the way that matters, and nothing downstream could tell a better step from a
	@# worse one without parsing it back. Keep the flag scoped in this comment: a
	@# new float elsewhere should have to argue for itself here.
	@cd $(APIS_DIR) && $(CONTROLLER_GEN) crd:allowDangerousTypes=true paths=./... \
		output:crd:artifacts:config=$(CURDIR)/$(CRD_DIR)
	$(CONTROLLER_GEN) rbac:roleName=kubeport-controller \
		paths=./modules/... paths=./apiserver/... \
		output:rbac:artifacts:config=$(RBDIR)

##@ Testing

# Three tiers, three commands, no overlap:
#
#   make test              unit + pure tests, no cluster, no API server, fast.
#   make test-integration  envtest: a real kube-apiserver+etcd, CRDs from the
#                          chart. Files carry //go:build integration.
#   make e2e               kind + Helm install + apply fixtures (hack/e2e).
#
# The split is enforced by build tags, not by t.Skip, so `make test` cannot
# accidentally pick up a cluster test when KUBEBUILDER_ASSETS happens to be
# set — which is exactly what used to happen here.

.PHONY: test
test: ## Unit tests only (fast, no cluster). Scope with MOD=devbox.
	@# No -tags=integration: anything behind that tag is invisible to this
	@# target by construction, so the timeout budget belongs to the slow tiers.
	$(GO) test $(if $(MOD),./modules/$(MOD)/...,./...)
ifeq ($(MOD),)
	@cd $(APIS_DIR) && $(GO) test ./...
endif

# INTEGRATION_PKGS is the set of packages that gain a test *file* under the
# integration tag. The diff is over files rather than packages for a reason: a
# package that already has unit tests is listed either way, so a package-level
# diff reports only the ones whose every test file is tagged — which is how this
# target came to run nothing but ./test/integration while four modules' envtest
# suites sat unrun behind it. Deriving it from `go list` rather than hardcoding
# a tree means a new module's integration tests are picked up without a Makefile
# edit, and the guard in the target below fails when the tag compiles to nothing
# — the exact silent no-op this target used to be.
# ./test/... is in scope because the composition test that boots every module in
# one manager lives outside modules/ — the boundary rule forbids a module
# importing its siblings, so the place all eleven are composed has to be here.
INTEGRATION_SCOPE := ./modules/... ./apiserver/... ./test/...
TEST_FILES = $(GO) list $(if $(1),-tags=$(1)) -f \
	'{{$$p := .ImportPath}}{{range .TestGoFiles}}{{$$p}}/{{.}}{{"\n"}}{{end}}{{range .XTestGoFiles}}{{$$p}}/{{.}}{{"\n"}}{{end}}' \
	$(INTEGRATION_SCOPE)
INTEGRATION_PKGS = $(shell comm -13 \
	<( $(call TEST_FILES,) | sort -u ) \
	<( $(call TEST_FILES,integration) | sort -u ) 2>/dev/null \
	| sed 's|/[^/]*\.go$$||' | sort -u)

.PHONY: test-integration
test-integration: manifests $(SETUP_ENVTEST) ## envtest control-plane tests (-tags=integration).
	@# A gate that selects nothing passes silently, so assert that the tag
	@# actually reaches at least one package whose tests it alone provides.
	@if [ -z "$(INTEGRATION_PKGS)" ]; then \
		echo "test-integration: no package gains tests under -tags=integration" >&2; \
		echo "  (a test file is missing its //go:build integration line, or there are none)" >&2; \
		exit 1; \
	fi
	@echo "integration-only packages:"; for p in $(INTEGRATION_PKGS); do echo "  $$p"; done
	@echo "envtest assets: KUBEBUILDER_ASSETS=$$($(SETUP_ENVTEST) use $(ENVTEST_K8S) --bin-dir $(LOCALBIN) -p path)"
	KUBEBUILDER_ASSETS="$$($(SETUP_ENVTEST) use $(ENVTEST_K8S) --bin-dir $(LOCALBIN) -p path)" \
		$(GO) test -tags=integration -count=1 -timeout 20m $(INTEGRATION_PKGS)

.PHONY: e2e
e2e: ## Real-cluster smoke test: kind + Helm chart + fixtures (hack/e2e/run.sh).
	@hack/e2e/run.sh

.PHONY: lint
lint: ## Architectural firewall + static checks (golangci-lint with depguard).
	$(GOLANGCI_LINT) run ./...
	@cd $(APIS_DIR) && $(GOLANGCI_LINT) run ./...

.PHONY: verify
verify: generate manifests ## Fail if generated files are stale.
	@# Only the files controller-gen owns. Comparing every '*.go' made this gate
	@# equivalent to "refuse to run on a dirty tree" — a working change always
	@# failed it, so the one thing it exists to catch went unnoticed.
	@git diff --exit-code --stat -- '*zz_generated*.go' '$(CRD_DIR)' '$(RBDIR)' || \
		{ echo "generated files are stale: run 'make generate manifests' and commit"; exit 1; }
	@untracked="$$(git ls-files --others --exclude-standard -- '$(CRD_DIR)' 'apis/**/*zz_generated*.go')"; \
	if [ -n "$$untracked" ]; then \
		echo "untracked generated files found:"; echo "$$untracked"; \
		echo "commit them after running 'make generate manifests'"; exit 1; \
	fi

$(LOCALBIN):
	@mkdir -p $(LOCALBIN)

# The generators are pinned and installed into bin/, so `make generate` works on
# a machine that has Go and nothing else — which is what a CI job is. Leaving
# CONTROLLER_GEN as a bare `controller-gen` made every job that ran generate
# fail with 127 unless someone had happened to install it globally first; the
# symptom (a green local run, a red CI run) is exactly what a pinned rule in
# the Makefile prevents.
$(CONTROLLER_GEN): | $(LOCALBIN)
	@GOBIN=$(LOCALBIN) $(GO) install sigs.k8s.io/controller-tools/cmd/controller-gen@$(CONTROLLER_TOOLS_VERSION)

$(SETUP_ENVTEST): | $(LOCALBIN)
	@GOBIN=$(LOCALBIN) $(GO) install sigs.k8s.io/controller-runtime/tools/setup-envtest@latest

$(LOCALBIN)/air: | $(LOCALBIN)
	@GOBIN=$(LOCALBIN) $(GO) install github.com/air-verse/air@$(AIR_VERSION)

##@ Packaging

.PHONY: images
images: ## Build multi-arch-free local images for every component.
	@for b in kp-apiserver kp-fileagent kp-all-in-one kp-operator-core kp-operator-workload kp-devbox-init; do \
		docker build --build-arg BIN=$$b --build-arg VERSION=$(TAG) --build-arg COMMIT=$(COMMIT) --build-arg BUILD_DATE=$(BUILD_DATE) -t $(REGISTRY)/$$b:$(TAG) . || exit 1; \
	done
	docker build -f Dockerfile.image-helper --build-arg VERSION=$(TAG) --build-arg COMMIT=$(COMMIT) --build-arg BUILD_DATE=$(BUILD_DATE) -t $(REGISTRY)/image-helper:$(TAG) .

.PHONY: chart-cluster
chart-cluster: ## Package the cluster chart.
	@mkdir -p dist
	helm package charts/kp-cluster --destination dist

.PHONY: help
help: ## Show this help.
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} \
		/^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-22s\033[0m %s\n", $$1, $$2 } \
		/^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) }' $(MAKEFILE_LIST)

.DEFAULT_GOAL := help
