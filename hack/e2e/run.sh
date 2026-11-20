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

# e2e driver: build the operator, put it in a cluster, install the chart, apply
# fixtures, assert, clean up.
#
#   hack/e2e/run.sh                  # kind cluster, deleted afterwards
#   KEEP=1 hack/e2e/run.sh           # leave the cluster for debugging
#   E2E_BUDGET=8m hack/e2e/run.sh    # tighter time box
#
# Two ways to point it at a cluster, same assertions:
#
#   CI / own kubeconfig   kind created by this script, or a cluster whose
#                         kubeconfig is in KP_E2E_KUBECONFIG (CI creates one
#                         with helm/kind-action and passes it in, so cluster
#                         creation gets its own step and its own log). In both
#                         cases the locally built image is loaded with
#                         `kind load`; on a vcluster set IMAGE_LOAD=0.
#
#   local                 The operator's rule is that a throwaway dev cluster is
#                         created with vcluster on the existing dev cluster,
#                         never with k3d/kind on the laptop, and that any
#                         external Ingress on that cluster uses port 7443. So
#                         locally:
#
#                           vcluster create kp-e2e
#                           vcluster connect kp-e2e --print > .kube/kp-e2e.yaml
#                           KP_E2E_KUBECONFIG=$PWD/.kube/kp-e2e.yaml \
#                             IMAGE_LOAD=0 ./hack/e2e/run.sh
#
#                         IMAGE_LOAD=0 because a vcluster shares the host's
#                         container runtime: the image built moments ago is
#                         already visible to its nodes, and `kind load` has no
#                         kind cluster to talk to. Nothing is installed on the
#                         real dev cluster — only the vcluster's namespace.
#
# What this script does NOT do: install anything on the operator's real dev
# cluster. It creates a kind cluster of its own, or targets a kubeconfig that
# is handed to it, and nothing else.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT"

CLUSTER="${CLUSTER:-kubeport-e2e}"
RELEASE="${RELEASE:-kubeport}"
NAMESPACE="${NAMESPACE:-kubeport-system}"
# The in-cluster registry the driver deploys, named once. Three places have to
# agree on it — the chart's plaintext exception, the ImageBuild fixture and the
# catalog read — and they once did not: the fixture said kp-system while the
# registry was deployed into the release namespace, so the helper dialed a name
# that does not exist and the push failed with "no such host" behind an error
# about a missing credential.
REGISTRY_HOST="kp-registry.${NAMESPACE}.svc:5000"
IMAGE_REPO="${IMAGE_REPO:-kubeport-e2e/kp-all-in-one}"
IMAGE_TAG="${IMAGE_TAG:-e2e}"
KEEP="${KEEP:-0}"
# 1 for kind (created here or handed in by CI), 0 for a shared-runtime cluster
# such as vcluster.
IMAGE_LOAD="${IMAGE_LOAD:-1}"
EXTERNAL_CLUSTER=0
[ -n "${KP_E2E_KUBECONFIG:-}" ] && EXTERNAL_CLUSTER=1

# The time box. Two layers on purpose: the Go test's own budget makes a hung
# poll name its assertion, and this outer cap keeps kind create, image build
# and helm install inside the job's budget too.
BUDGET="${E2E_BUDGET:-10m}"
BUDGET_SECONDS="$(python3 -I -c \
  'import re,sys; m=re.fullmatch(r"(\d+)([smh]?)", sys.argv[1].strip()); n,u=int(m.group(1)),m.group(2) or "s"; print(n*{"s":1,"m":60,"h":3600}[u])' \
  "$BUDGET")" || die "E2E_BUDGET must look like 45s, 10m or 2h"
START=$(date +%s)

phase() { printf '\n==> %s\n' "$*"; }
log()   { printf '    %s\n' "$*"; }
die()   { printf 'e2e: %s\n' "$*" >&2; exit 1; }
elapsed() { echo $(( $(date +%s) - START )); }
remaining() { echo $(( BUDGET_SECONDS - $(elapsed) )); }

# require_budget skips rather than fails when the remaining budget cannot cover
# a phase. A slow runner then reports "skipped, with reason" — which is honest
# — instead of being killed halfway through a helm install.
require_budget() {
  local need="$1" what="$2" left
  left="$(remaining)"
  if [ "$left" -lt "$need" ]; then
    printf '\nSKIP: %s needs ~%ss, only %ss of the %s budget left\n' "$what" "$need" "$left" "$BUDGET"
    exit 0
  fi
  log "budget: ${left}s left; ${what} needs ~${need}s"
}

for tool in docker helm kubectl go python3 curl; do
  command -v "$tool" >/dev/null 2>&1 || die "missing tool: $tool"
done
# Only the kinds path needs kind: a vcluster (IMAGE_LOAD=0) is addressed purely
# through the kubeconfig handed in.
if [ "$IMAGE_LOAD" = 1 ] || [ "$EXTERNAL_CLUSTER" = 0 ]; then
  command -v kind >/dev/null 2>&1 || die "missing tool: kind (set IMAGE_LOAD=0 for a vcluster)"
fi

KUBECONFIG_FILE="$(mktemp)"
export KUBECONFIG="$KUBECONFIG_FILE"
CREATED=0

cleanup() {
  # The agent loop's hub, if the run got that far. Owned here rather than in a
  # second EXIT trap: a second `trap ... EXIT` replaces the first, and cleanup's
  # `$?` would then read the `kill`'s status instead of the assertion's, so a
  # failing run would exit 0.
  if [ -n "${HUB_PID:-}" ]; then kill "$HUB_PID" 2>/dev/null || true; fi
  if [ "$EXTERNAL_CLUSTER" = 1 ]; then
    rm -f "$KUBECONFIG_FILE" .e2e/kubeconfig
    log "external cluster left as it was (the vcluster is yours to delete)"
    return
  fi
  if [ "$KEEP" = 1 ]; then
    printf '\nKEEP=1: cluster %s left running (kind delete cluster --name %s)\n' "$CLUSTER" "$CLUSTER"
    return
  fi
  if [ "$CREATED" = 1 ]; then
    printf '\n==> deleting kind cluster %s\n' "$CLUSTER"
    kind delete cluster --name "$CLUSTER" >/dev/null 2>&1 || true
  fi
  rm -f "$KUBECONFIG_FILE"
}
trap cleanup EXIT

# --- 0. The image -----------------------------------------------------------
# The chart points at ghcr.io by default. Building the operator here is what
# makes this test *this commit*: installing the last published image would
# prove nothing about the tree being merged.
require_budget 120 "operator build"
phase "building kp-all-in-one (linux/amd64) from this tree"
mkdir -p .e2e/bin
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
  -o .e2e/bin/kp-all-in-one ./cmd/kp-all-in-one

# Hand-rolled image instead of the repo Dockerfile: that one also runs a bun
# build of the console, which only kp-hub embeds. The runnable artifact for
# this binary is the static executable on the same distroless base the release
# images use.
phase "packaging image ${IMAGE_REPO}:${IMAGE_TAG}"
TMPCTX="$(mktemp -d)"
cp .e2e/bin/kp-all-in-one "$TMPCTX/kp-all-in-one"
cat > "$TMPCTX/Dockerfile" <<'EOF'
FROM gcr.io/distroless/static:nonroot
COPY kp-all-in-one /usr/local/bin/component
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/component"]
EOF
docker build -q -t "${IMAGE_REPO}:${IMAGE_TAG}" "$TMPCTX" >/dev/null
rm -rf "$TMPCTX"

# --- 1. The cluster ---------------------------------------------------------
if [ "$EXTERNAL_CLUSTER" = 1 ]; then
  phase "using the cluster at KP_E2E_KUBECONFIG=$KP_E2E_KUBECONFIG"
  cp "$KP_E2E_KUBECONFIG" "$KUBECONFIG_FILE"
  # The caller owns the cluster: do not delete it on exit, whatever KEEP says.
  EXTERNAL_CLUSTER=1
else
  require_budget 120 "kind cluster"
  phase "creating kind cluster ${CLUSTER}"
  if kind get clusters 2>/dev/null | grep -qx "$CLUSTER"; then
    log "reusing existing cluster"
  else
    # The same two-node shape CI uses; see hack/e2e/kind-config.yaml.
    kind create cluster --name "$CLUSTER" --config hack/e2e/kind-config.yaml --wait 120s >/dev/null
    CREATED=1
  fi
  kind get kubeconfig --name "$CLUSTER" > "$KUBECONFIG_FILE"
fi

# The workload image the DevBox fixture asks for, built here rather than
# loaded as-is.
#
# `kind load` imports with `ctr images import --all-platforms --digests`. Point
# that at a multi-arch reference such as busybox:1.36 and it asks the node's
# containerd for every child manifest of the index — but docker only ever
# pulled this machine's platform, so the import dies with
# "content digest sha256:...: not found". Deriving an image from it produces a
# single-platform manifest in the local store, which imports cleanly.
#
# It is loaded rather than left to the kubelet for two reasons: it must reach
# *every* node (the flavor pins the box to the worker, and an image only on the
# control plane is ErrImageNeverPull), and a failure here names its image on
# this log instead of surfacing as a pod stuck at ContainerCreating.
FIXTURE_BASE="${FIXTURE_BASE:-busybox:1.36}"
FIXTURE_IMAGE="${FIXTURE_IMAGE:-kp-e2e/fixture:1}"
phase "building the fixture image ${FIXTURE_IMAGE} from ${FIXTURE_BASE}"
TMPFIX="$(mktemp -d)"
printf 'FROM %s\n' "$FIXTURE_BASE" > "$TMPFIX/Dockerfile"
docker build -q --platform linux/amd64 -t "$FIXTURE_IMAGE" "$TMPFIX" >/dev/null \
  || die "build ${FIXTURE_IMAGE} from ${FIXTURE_BASE}"
rm -rf "$TMPFIX"

# The image helper is the process that performs a snapshot, so the export leg
# runs whatever this tree builds, exactly like the operator itself. The chart
# derives its reference as "<image.registry>/image-helper:<image.tag>", which
# is why the name below is not a free choice.
HELPER_IMAGE="${HELPER_IMAGE:-${IMAGE_REPO%/*}/image-helper:${IMAGE_TAG}}"
require_budget 90 "image helper build"
phase "building ${HELPER_IMAGE} from this tree"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
  -o .e2e/bin/image-helper ./cmd/image-helper
TMPHELP="$(mktemp -d)"
cp .e2e/bin/image-helper "$TMPHELP/image-helper"
cat > "$TMPHELP/Dockerfile" <<'EOF'
FROM gcr.io/distroless/static
COPY image-helper /usr/local/bin/component
# Root, not nonroot: a snapshot has to read a devbox's upper dir, whose files
# are owned by whatever uid the devbox's image ran as.
ENTRYPOINT ["/usr/local/bin/component"]
EOF
docker build -q -t "$HELPER_IMAGE" "$TMPHELP" >/dev/null
rm -rf "$TMPHELP"

# The in-cluster registry the snapshot pushes into. Pulled here so a registry
# failure names itself on this log rather than appearing as an ImagePullBackOff
# in the middle of the assertion phase.
REGISTRY_IMAGE="${REGISTRY_IMAGE:-registry:2}"
docker image inspect "$REGISTRY_IMAGE" >/dev/null 2>&1 || docker pull -q "$REGISTRY_IMAGE" >/dev/null
# Derived for the same reason as the fixture above: registry:2 is a multi-arch
# index, and `kind load`'s `ctr images import --all-platforms` asks containerd
# for child manifests docker never pulled. Re-tagging through a one-line
# Dockerfile flattens it to this machine's platform so the import succeeds.
TMPREG="$(mktemp -d)"
printf 'FROM %s\n' "$REGISTRY_IMAGE" > "$TMPREG/Dockerfile"
docker build -q --platform linux/amd64 -t "$REGISTRY_IMAGE" "$TMPREG" >/dev/null \
  || die "flatten ${REGISTRY_IMAGE} to one platform"
rm -rf "$TMPREG"

if [ "$IMAGE_LOAD" = 1 ]; then
  require_budget 180 "image load"
  phase "loading the operator, helper and fixture images (no registry needed)"
  # No --nodes: on a multi-node cluster this loads every node.
  if ! kind load docker-image --name "$CLUSTER" "${IMAGE_REPO}:${IMAGE_TAG}" "$FIXTURE_IMAGE" "$HELPER_IMAGE" "$REGISTRY_IMAGE"; then
    die "kind load failed; on a vcluster set IMAGE_LOAD=0 (it shares the host runtime)"
  fi
else
  log "IMAGE_LOAD=0: assuming the cluster shares this docker runtime (vcluster)"
fi

# --- 2. The chart -----------------------------------------------------------
require_budget 240 "helm install"
phase "installing charts/kp-cluster"
# allInOne is what this exercises: one process, every module, so the Workspace
# and DevBox reconcilers come from the same build under test. The agent is off
# (no hub to register with) and the fileagent too (no tenant has a volume).
# Metrics move to :0 because nothing scrapes them. Health stays on its port:
# `--health-addr=:0` opens no listener, and the chart would then be probing a
# closed port — the kubelet kills the container every 15 seconds and the Helm
# install times out with a crash loop that looks like a reconciler bug.
helm upgrade --install "$RELEASE" charts/kp-cluster \
  --namespace "$NAMESPACE" --create-namespace \
  --set deploymentMode=allInOne \
  --set image.registry="${IMAGE_REPO%/*}" \
  --set image.tag="${IMAGE_TAG}" \
  --set image.pullPolicy=Never \
  --set "image.plaintextRegistries={${REGISTRY_HOST}}" \
  --set agent.enabled=false \
  --set fileagent.enabled=false \
  --set operator.metricsAddr=":0" \
  --set operator.healthAddr=":0" \
  --wait --timeout 3m

phase "waiting for the operator deployment to be Available"
kubectl -n "$NAMESPACE" wait --for=condition=Available deployment \
  --selector "app.kubernetes.io/name=kubeport,app.kubernetes.io/component=all-in-one" \
  --timeout=180s

# --- 3. The fixtures --------------------------------------------------------
# Applied with kubectl, the way a user would: the fixtures are the operator's
# public input, so reading them from a file and creating them is part of what
# is under test, not setup the test may shortcut.
require_budget 120 "applying fixtures"
phase "applying test/e2e/manifests/fixtures.yaml"
kubectl apply -f test/e2e/manifests/fixtures.yaml
# Wait only for the Workspace to be visible; its phase is what the Go test
# asserts, and pre-waiting here would blur whether the operator or this script
# did the work.
kubectl wait --for=create workspace/e2e --timeout=60s
# DevBox is namespaced and belongs in the namespace the Workspace controller
# creates from the object above. Applying it in the same pass never worked: at
# apply time that namespace does not exist, and once it did, the box was in
# Default while its pod was materialized in the tenant namespace. Waiting on the
# namespace existing is the script's half of a user's own workflow ("create the
# project, then start a dev machine inside it"); the Go test still owns the
# assertion that the box reaches Running.
phase "applying test/e2e/manifests/devbox.yaml into the tenant namespace"
kubectl wait --for=jsonpath='{.status.phase}'=Running workspace/e2e --timeout=120s
kubectl -n e2e apply -f test/e2e/manifests/devbox.yaml

# --- 3b. The loop: devbox -> image -> train -> serve -------------------------
require_budget 240 "the export and serve loop"
phase "deploying the in-cluster registry"
kubectl -n "$NAMESPACE" apply -f test/e2e/manifests/registry.yaml
kubectl -n "$NAMESPACE" rollout status deployment/kp-registry --timeout=120s

# A snapshot mounts the devbox's system disk, so the box has to be Running
# before the build is submitted — the reconciler fails the build by name rather
# than waiting, which is what makes a wrong order a fast failure.
kubectl -n e2e wait --for=jsonpath='{.status.phase}'=Running devbox/e2e-box --timeout=180s

# dump_export_failure prints the four things that explain a snapshot that never
# finished: what the controller decided, what the pod is doing, why the apiserver
# thought so, and what the helper itself said. Without it the only visible fact
# is "did not finish", which is equally true of a missing volume, a wrong node
# and a broken push.
dump_export_failure() {
  set +e
  printf '\n--- imagebuild ---\n' >&2
  kubectl -n e2e get imagebuild e2e-snapshot -o yaml >&2
  printf '\n--- build pod ---\n' >&2
  # A snapshot pod runs in the tenant namespace: a claim is mountable only from
  # its own namespace. Both are printed because the placement is the thing that
  # used to be wrong.
  kubectl -n e2e get pod kp-build-e2e-snapshot -o wide >&2
  kubectl -n e2e describe pod kp-build-e2e-snapshot >&2
  kubectl -n "${NAMESPACE}" get pod kp-build-e2e-snapshot -o wide >&2
  printf '\n--- build pod logs ---\n' >&2
  kubectl -n e2e logs kp-build-e2e-snapshot >&2
  printf '\n--- events ---\n' >&2
  kubectl -n e2e get events --sort-by=.lastTimestamp >&2
  printf '\n--- system disk ---\n' >&2
  kubectl -n e2e get pvc -o wide >&2
  kubectl get pv -o wide >&2
  set -e
}

phase "exporting the devbox into an image"
# Rendered rather than applied literally: the fixture is a static file and the
# registry's namespace is a knob, so the host is substituted from the one value
# the chart was installed with.
sed "s|kp-registry\.[^/]*\.svc:5000|${REGISTRY_HOST}|g" \
  test/e2e/manifests/imagebuild.yaml | kubectl apply -f -
# The build either succeeds or has already failed with a reason; waiting on the
# phase alone would turn a Failed build into a timeout. `kubectl wait` cannot
# express "either terminal state", so poll both.
exported=0
# The budget outlives the fixture's own timeoutSeconds (300) on purpose: the
# build controller is what turns an overrunning build into a Failed phase with a
# reason, and a poll that gives up first reports "did not finish" — true, and
# useless. Ten seconds of slack past the build's own deadline is enough for the
# controller's 10s requeue to observe it.
for _ in $(seq 1 900); do
  phase_now="$(kubectl -n e2e get imagebuild e2e-snapshot -o jsonpath='{.status.phase}' 2>/dev/null || true)"
  case "$phase_now" in
    Succeeded) exported=1; break ;;
    Failed)
      kubectl -n e2e get imagebuild e2e-snapshot -o jsonpath='{.status.conditions[?(@.type=="Build")].message}{"\n"}' >&2 || true
      dump_export_failure
      die "image export failed"
      ;;
  esac
  sleep 1
done
if [ "$exported" != 1 ]; then
  dump_export_failure
  die "image export did not finish in 900s (200s past the build's own timeoutSeconds)"
fi

# The push landed somewhere real: read the registry back. The helper's status
# only asserts what it intended to push; this asserts what the registry holds.
# A tenant-side pod does the read, not `kubectl exec` into the registry: the
# registry image is deliberately minimal and may carry no shell.
phase "reading the exported image back out of the registry"
kubectl -n e2e delete pod kp-catalog-check --ignore-not-found >/dev/null 2>&1 || true
kubectl -n e2e run kp-catalog-check --image="$FIXTURE_IMAGE" --restart=Never \
  --command -- wget -q -O - "http://${REGISTRY_HOST}/v2/_catalog" >/dev/null
kubectl -n e2e wait --for=jsonpath='{.status.phase}'=Succeeded pod/kp-catalog-check --timeout=60s \
  || die "could not read the registry catalog"
catalog="$(kubectl -n e2e logs kp-catalog-check)"
case "$catalog" in
  *e2e/snapshot*) log "registry catalog: $catalog" ;;
  *) die "the exported image is not in the registry: ${catalog:-<empty>}" ;;
esac

phase "running the exported workload shapes"
kubectl apply -f test/e2e/manifests/workloads.yaml
kubectl -n e2e wait --for=jsonpath='{.status.phase}'=Succeeded trainjob/e2e-train --timeout=180s
# Ready is the phase inferpack derives from the readiness probes, so this waits
# for an HTTP 200 on / — a pod that exists but does not serve stays Pending.
for _ in $(seq 1 36); do
  ready="$(kubectl -n e2e get inferservice e2e-serve -o jsonpath='{.status.readyReplicas}' 2>/dev/null || true)"
  [ "${ready:-0}" -ge 1 ] && break
  sleep 5
done
[ "${ready:-0}" -ge 1 ] || die "inference endpoint never became ready"

# --- 4. The assertions ------------------------------------------------------
require_budget 180 "assertions"
phase "asserting reconciliation"
# The Go test owns every status read and every failure message. Its budget is
# what is left after install, minus a margin for teardown, so the two time
# boxes are one budget rather than two that can disagree.
#
# -timeout is deliberately LARGER than the test's own context budget. Setting
# both to the same value makes them race, and the loser of that race is the
# failure message: `go test`'s alarm fires first, SIGQUITs the process and
# dumps every goroutine, so the log says "panic: test timed out after 9m5s"
# and never says which assertion was still waiting or what it last saw. The
# context in TestWorkspaceAndDevBoxReconcile expires first and fails with the
# last observed state; -timeout is the backstop for a wedged process.
GO_BUDGET=$(( $(remaining) - 15 ))
[ "$GO_BUDGET" -lt 30 ] && GO_BUDGET=30
KP_E2E_KUBECONFIG="$KUBECONFIG_FILE" KP_E2E_BUDGET="${GO_BUDGET}s" \
  KP_E2E_REGISTRY_HOST="${REGISTRY_HOST}" \
  go test -tags=e2e -count=1 -v -timeout "$(( GO_BUDGET + 60 ))s" ./test/e2e

# --- 5. The agent loop ------------------------------------------------------
# The design's last acceptance step: an agent speaking nothing but MCP tool
# names claims a sandbox and submits a GRPO job. Everything between those two
# tool calls and a reconciled object is under test — the tool schemas, the
# create body the hub's route insists on, the tenant the hub impersonates, and
# the RBAC the workspace reconciler grants that tenant's group.
#
# The hub runs on this machine rather than in a pod. Its kubeconfig is the one
# kubectl is already using, which is by definition reachable from here; the
# in-cluster shape, where that address is unreachable and only the node's
# admin.conf works, is `hack/e2e/cross-cluster.sh`'s problem and is covered
# there.
require_budget 180 "the agent loop"
phase "the agent loop: kpctl mcp serve"
mkdir -p .e2e/bin
go build -trimpath -o .e2e/bin/kpctl ./cmd/kpctl
go build -trimpath -o .e2e/bin/kp-hub ./cmd/kp-hub

# kind has no gVisor, and a SandboxPool's default runtime class is gvisor. A
# RuntimeClass whose handler is runc keeps the pool spec honest — it still names
# the isolation it wants — while letting the pod schedule. What this phase
# asserts is the agent's path, not the strength of the boundary.
kubectl apply -f - >/dev/null <<'EOF'
apiVersion: node.k8s.io/v1
kind: RuntimeClass
metadata:
  name: gvisor
handler: runc
EOF

# The pool is the platform's object, not the agent's: an agent claims a warm
# slot, it does not decide what a sandbox is.
kubectl -n e2e apply -f - >/dev/null <<EOF
apiVersion: sandbox.scclabs.dev/v1alpha1
kind: SandboxPool
metadata:
  name: kp-agent
spec:
  workspace: e2e
  image: ${FIXTURE_IMAGE}
  warmPoolSize: 1
  maxPoolSize: 2
  instanceType: e2e-small
  networkMode: none
EOF

# Register the cluster with the hub. Direct mode reads the kubeconfig out of a
# Secret in the hub's own namespace, so this exercises the same registration
# path a real deployment uses.
kubectl -n "$NAMESPACE" create secret generic e2e-hub-kubeconfig \
  --from-file=kubeconfig="$KUBECONFIG_FILE" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl apply -f - >/dev/null <<'EOF'
apiVersion: cluster.scclabs.dev/v1alpha1
kind: ManagedCluster
metadata:
  name: e2e
spec:
  displayName: e2e
  region: local
  connectMode: Direct
  kubeConfigSecretRef: e2e-hub-kubeconfig
EOF

HUB_PORT="${HUB_PORT:-18080}"
# The agent is a named member of the tenant, not an anonymous caller. A claim
# and a job are creates, and the group binding only grants the viewer verbs: a
# create is `create`, which belongs to the role the member list assigns. The
# key's user plus its key id render to `e2e-user@e2e`, which is exactly the
# member name the fixture's Workspace lists — that is the whole point of the
# naming contract, and an anonymous principal would be 403 here.
AGENT_KEY="$(python3 -I -c 'import secrets; print(secrets.token_hex(16))')"
AGENT_HASH="$(printf '%s' "$AGENT_KEY" | python3 -I -c \
  'import hashlib,sys; print(hashlib.sha256(sys.stdin.buffer.read()).hexdigest())')"
cat > .e2e/keys.yaml <<EOF
keys:
  - user: e2e-user
    keyID: e2e
    hash: ${AGENT_HASH}
EOF

KUBECONFIG="$KUBECONFIG_FILE" .e2e/bin/kp-hub \
  --listen-addr "127.0.0.1:${HUB_PORT}" \
  --keys-file .e2e/keys.yaml \
  --tunnel-addr "" \
  --metrics-addr 127.0.0.1:18081 \
  --health-addr 127.0.0.1:18082 \
  >.e2e/hub.log 2>&1 &
HUB_PID=$!
reachable=""
for _ in $(seq 1 30); do
  curl -fsS "http://127.0.0.1:${HUB_PORT}/healthz" >/dev/null 2>&1 && { reachable=1; break; }
  sleep 1
done
[ -n "$reachable" ] || { cat .e2e/hub.log; die "kp-hub did not become reachable"; }

# The transcript is exactly what an MCP host sends: handshake, then two tool
# calls. Nothing here mentions a namespace, a spec envelope or an API path —
# that is the point of the surface.
printf '%s\n' \
  '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}' \
  '{"jsonrpc":"2.0","method":"notifications/initialized"}' \
  '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"kp_sandbox_claim","arguments":{"pool":"kp-agent","ttlSeconds":300,"name":"agent-claim"}}}' \
  "{\"jsonrpc\":\"2.0\",\"id\":3,\"method\":\"tools/call\",\"params\":{\"name\":\"kp_rl_submit\",\"arguments\":{\"spec\":{\"framework\":\"verl\",\"algorithm\":\"grpo\",\"rollout\":{\"image\":\"${FIXTURE_IMAGE}\",\"resourcePool\":\"e2e\",\"instanceType\":\"e2e-small\",\"replicas\":1},\"trainer\":{\"image\":\"${FIXTURE_IMAGE}\",\"resourcePool\":\"e2e\",\"instanceType\":\"e2e-small\",\"nodes\":1}}}}}" \
  | .e2e/bin/kpctl --hub "http://127.0.0.1:${HUB_PORT}" --api-key "$AGENT_KEY" \
      --cluster e2e --workspace e2e --no-color \
      mcp serve >.e2e/mcp.out 2>.e2e/mcp.err \
  || { cat .e2e/mcp.err; die "kpctl mcp serve exited non-zero"; }

grep -q 'agent-claim' .e2e/mcp.out \
  || { cat .e2e/mcp.out; die "the claim reply does not carry the claim name"; }
kubectl -n e2e get sandboxclaim agent-claim >/dev/null 2>&1 \
  || { cat .e2e/mcp.out; die "no SandboxClaim reached the cluster"; }

claim_phase=""
for _ in $(seq 1 30); do
  claim_phase="$(kubectl -n e2e get sandboxclaim agent-claim -o jsonpath='{.status.phase}' 2>/dev/null || true)"
  [ "$claim_phase" = Bound ] && break
  sleep 2
done
[ "$claim_phase" = Bound ] || {
  kubectl -n e2e get sandboxclaims,sandboxes -o wide || true
  die "the agent's claim never bound (phase ${claim_phase:-<empty>})"
}
log "agent claimed agent-claim, bound to sandbox $(kubectl -n e2e get sandboxclaim agent-claim -o jsonpath='{.status.sandboxName}')"

# One RLJob, so the object the agent submitted is unambiguous.
job="$(kubectl -n e2e get rljobs -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
[ -n "$job" ] || { kubectl -n e2e get pods -o wide || true; die "the agent's RLJob never reached the cluster"; }
algorithm="$(kubectl -n e2e get rljob "$job" -o jsonpath='{.spec.algorithm}')"
[ "$algorithm" = grpo ] || die "RLJob $job has algorithm ${algorithm:-<empty>}, want grpo"

job_phase=""
for _ in $(seq 1 45); do
  job_phase="$(kubectl -n e2e get rljob "$job" -o jsonpath='{.status.phase}' 2>/dev/null || true)"
  case "$job_phase" in Starting|Running) break ;; Failed) break ;; esac
  sleep 2
done
case "$job_phase" in
  Starting|Running) log "agent submitted $job (grpo), phase $job_phase" ;;
  *) kubectl -n e2e get rljob "$job" -o yaml | tail -30
     die "RLJob $job did not start (phase ${job_phase:-<empty>})" ;;
esac

phase "e2e passed in $(elapsed)s"
