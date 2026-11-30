#!/usr/bin/env bash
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

# Dev build for `make watch-api` (air). It stamps the binary with the git
# revision so /v1/version can prove which source tree is actually running, and
# retries when a `git pull` / branch switch races the compile — otherwise air
# keeps serving a binary built from a half-switched tree without any signal.

set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

module="github.com/scclabs/kubeport"
out="bin/air/kp-apiserver"
mkdir -p "$(dirname "$out")"

for attempt in 1 2 3; do
	head_before="$(git rev-parse HEAD 2>/dev/null || echo unknown)"
	rev="$(git rev-parse --short HEAD 2>/dev/null || echo unknown)"
	dirty=""
	if ! git diff --quiet HEAD -- '*.go' 'go.mod' 'go.sum' 2>/dev/null; then
		dirty="-dirty"
	fi
	stamp="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
	identity="dev-${rev}${dirty}"

	go build -trimpath \
		-ldflags "-X ${module}/pkg/version.Version=${identity} -X ${module}/pkg/version.Commit=${rev}${dirty} -X ${module}/pkg/version.BuildDate=${stamp} -X ${module}/apiserver.Version=${identity}" \
		-o "$out" ./cmd/kp-apiserver

	head_after="$(git rev-parse HEAD 2>/dev/null || echo unknown)"
	if [ "$head_before" = "$head_after" ]; then
		echo "kp-apiserver dev build: ${identity} @ ${stamp}" >&2
		exit 0
	fi
	echo "source moved during build (${head_before} -> ${head_after}); rebuilding" >&2
done

echo "source kept moving during build (3 attempts); aborting" >&2
exit 1
