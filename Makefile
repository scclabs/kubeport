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

GOLANGCI_LINT ?= golangci-lint
LOCALBIN      := $(CURDIR)/bin
AIR           ?= $(shell command -v air 2>/dev/null || echo $(LOCALBIN)/air)
AIR_VERSION   ?= latest

COMMIT     := $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
BUILD_DATE := $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
VERSION    ?= $(TAG)

LDFLAGS := -s -w \
	-X $(MODULE)/pkg/version.Version=$(VERSION) \
	-X $(MODULE)/pkg/version.Commit=$(COMMIT) \
	-X $(MODULE)/pkg/version.BuildDate=$(BUILD_DATE) \
	-X $(MODULE)/apiserver.Version=$(VERSION)

BINARIES := kpctl kp-apiserver

##@ Build & Run

.PHONY: build
build: $(BINARIES) ## Build kpctl and kp-apiserver binaries into bin/.

.PHONY: $(BINARIES)
$(BINARIES):
	@mkdir -p $(LOCALBIN)
	$(GO) build $(GOFLAGS) -trimpath -ldflags "$(LDFLAGS)" -o $(LOCALBIN)/$@ ./cmd/$@

.PHONY: run-api
run-api: ## Run the stateless single-cluster kp-apiserver locally (debug).
	$(GO) run $(GOFLAGS) ./cmd/kp-apiserver --debug --allow-anonymous

.PHONY: watch-api
watch-api: $(AIR) ## Hot-reload kp-apiserver via air when files change.
	$(AIR) -c .air.apiserver.toml

.PHONY: clean
clean: ## Remove compiled binaries.
	rm -rf $(LOCALBIN) dist

##@ Testing & Verification

.PHONY: test
test: ## Run unit and architectural boundary tests.
	$(GO) test ./...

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

$(LOCALBIN)/air: | $(LOCALBIN)
	@GOBIN=$(LOCALBIN) $(GO) install github.com/air-verse/air@$(AIR_VERSION)

##@ Packaging

.PHONY: images
images: ## Build local kp-apiserver container image.
	docker build --build-arg BIN=kp-apiserver --build-arg VERSION=$(TAG) --build-arg COMMIT=$(COMMIT) --build-arg BUILD_DATE=$(BUILD_DATE) -t $(REGISTRY)/kp-apiserver:$(TAG) .

.PHONY: chart-cluster
chart-cluster: ## Package the kp-cluster Helm chart into dist/.
	@mkdir -p dist
	helm dependency build charts/kp-cluster
	helm package charts/kp-cluster --destination dist

.PHONY: help
help: ## Show this help.
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} \
		/^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-22s\033[0m %s\n", $$1, $$2 } \
		/^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) }' $(MAKEFILE_LIST)

.DEFAULT_GOAL := help
