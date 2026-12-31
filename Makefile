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

.PHONY: deps lint template chart clean help

deps: ## Build Helm umbrella subchart dependencies.
	helm dependency build charts/kubeport

lint: ## Lint the kubeport Helm umbrella chart.
	helm lint charts/kubeport

template: ## Render Helm manifests locally to verify templates.
	helm template kp charts/kubeport -n kubeport-system >/dev/null
	helm template kp charts/kubeport -n kubeport-system --set tenantRbac.enabled=true >/dev/null

chart: deps ## Package the kubeport Helm umbrella chart into dist/.
	@mkdir -p dist
	helm package charts/kubeport --destination dist

clean: ## Remove build artifacts.
	rm -rf dist

help: ## Show this help.
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} \
		/^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-16s\033[0m %s\n", $$1, $$2 }' $(MAKEFILE_LIST)

.DEFAULT_GOAL := help
