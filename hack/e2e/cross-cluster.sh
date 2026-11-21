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

# The multi-cluster acceptance: two kind compute clusters registered behind one
# kp-hub, driven through `kpctl --cluster`.
#
# This is the one property a single-cluster e2e cannot reach. `hack/e2e/run.sh`
# proves the twelve modules compose inside one API server; that says nothing
# about whether the hub can authenticate to a second cluster, resolve a tenant
# namespace there, and get an answer back under impersonation. Those three
# failures are all HTTP-shaped and all invisible to a unit test:
#
#   - a kubeconfig Secret the hub cannot read (registration),
#   - an api-server URL that is 127.0.0.1 from the caller's machine but not from
#     a pod (reachability),
#   - an impersonated identity with no RBAC on the spoke (authorization) —
#     which it had, because `kp:workspace:<ws>` was minted and bound nowhere.
#
# Both spokes run the real operator and get nothing but a Workspace. Everything
# that makes the tenant reachable — the namespace, the per-role ClusterRoles,
# and the RoleBinding for `kp:workspace:<ws>` — has to come from the tenancy
# reconciler, because a hand-written copy would pass while the code it copies is
# wrong, and a copy that drifts from the code is how the original gap stayed
# invisible: AGENTS.md promised that binding and nothing emitted it.
#
# Topology (two single-node clusters on docker's shared `kind` bridge):
#
#   kp-cc-az1   kp-hub + operator + Workspace fleet-a, an SSHKey in it
#   kp-cc-az2   operator + Workspace fleet-b
#
# The hub lives in az1 rather than in a third cluster of its own. Three control
# planes on a 4-core runner does not fit: whichever cluster is unlucky loses
# kube-proxy, and its pods then cannot reach their own api-server's service IP,
# so the operator never acquires its lease and the tier fails for a reason that
# has nothing to do with the product. Two clusters is the shape this tier is
# about, and az1 hosting the hub costs one pod, not one control plane.
#
# Usage:  hack/e2e/cross-cluster.sh          # create, assert, delete
#         KP_CC_KEEP=1 hack/e2e/cross-cluster.sh
set -euo pipefail

SPOKES="${KP_CC_SPOKES:-kp-cc-az1 kp-cc-az2}"
HUB_CLUSTER="${KP_CC_HUB_CLUSTER:-kp-cc-az1}"
KEEP="${KP_CC_KEEP:-0}"
IMAGE_REPO="${KP_CC_IMAGE_REPO:-kp-fleet}"
IMAGE_TAG="${KP_CC_IMAGE_TAG:-cc}"
HUB_IMAGE="${IMAGE_REPO}/kp-hub:${IMAGE_TAG}"
HUB_NS="kubeport-system"
HUB_PORT="${KP_CC_HUB_PORT:-18080}"
WORKDIR=".e2e/fleet"

log()  { printf '  %s\n' "$*"; }
phase() { printf '\n==> %s\n' "$*"; }
die()  { printf '\nFAILED: %s\n' "$*" >&2; exit 1; }

created=()
cleanup() {
  local code=$?
  # The port-forward is owned here rather than in a second EXIT trap: a second
  # `trap ... EXIT` replaces the first, and cleanup's `$?` would then read the
  # `kill`'s status instead of the assertion's — a failing run would exit 0 and
  # this job would report green. That is the exact failure mode the tier exists
  # to catch, so it must not be its own.
  if [ -n "${PF_PID:-}" ]; then kill "$PF_PID" 2>/dev/null || true; fi
  if [ "$KEEP" != 1 ]; then
    for c in ${created[@]+"${created[@]}"}; do
      echo "  deleting kind cluster $c"
      kind delete cluster --name "$c" >/dev/null 2>&1 || true
    done
  else
    for c in ${created[@]+"${created[@]}"}; do
      printf '\nKP_CC_KEEP=1: left %s running\n' "$c"
    done
  fi
  # Keep the workdir when the run failed: the CI diagnostics step reads the
  # kubeconfigs out of it, and deleting them on the way out is how the first
  # failure produced no evidence at all.
  if [ "$KEEP" != 1 ] && [ "$code" = 0 ]; then rm -rf "$WORKDIR"; fi
  exit $code
}
trap cleanup EXIT

need() { command -v "$1" >/dev/null || die "$1 is required"; }
for bin in kind kubectl helm docker go; do need "$bin"; done

mkdir -p "$WORKDIR/bin"

# --- 1. Images --------------------------------------------------------------
# Built from this tree, for the same reason run.sh does: installing a published
# image would test the registry, not the commit.
TARGET_ARCH="${TARGET_ARCH:-$(go env GOARCH 2>/dev/null || echo amd64)}"
phase "building kp-hub and kp-all-in-one (linux/${TARGET_ARCH})"
CGO_ENABLED=0 GOOS=linux GOARCH="$TARGET_ARCH" go build -trimpath -o "$WORKDIR/bin/kp-hub" ./cmd/kp-hub
CGO_ENABLED=0 GOOS=linux GOARCH="$TARGET_ARCH" go build -trimpath -o "$WORKDIR/bin/kp-all-in-one" ./cmd/kp-all-in-one
# kpctl runs on the runner, not in a cluster, so it is built for the host.
CGO_ENABLED=0 go build -trimpath -o "$WORKDIR/bin/kpctl" ./cmd/kpctl

for c in kp-hub kp-all-in-one; do
  ctx="$WORKDIR/ctx-$c"; mkdir -p "$ctx"
  cp "$WORKDIR/bin/$c" "$ctx/component"
  cat > "$ctx/Dockerfile" <<'EOF'
FROM gcr.io/distroless/static:nonroot
COPY component /usr/local/bin/component
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/component"]
EOF
  docker build -q --platform "linux/${TARGET_ARCH}" -t "${IMAGE_REPO}/${c}:${IMAGE_TAG}" "$ctx" >/dev/null
done

# --- 2. Clusters ------------------------------------------------------------
# Every kind cluster defaults to pod 10.244.0.0/16 and service 10.96.0.0/16.
# Both of these share one docker bridge, so two of them put the same pod and
# service addresses on the same L2 segment: ARP for 10.244.0.2 resolves to
# whichever node answers first, and a pod reaches an api-server in a different
# cluster — or none. The symptom is a controller that cannot acquire its lease
# against 10.96.0.1 and retries until the job dies. Each cluster therefore gets
# its own pair of ranges.
kind_config() {
  local idx=$1 out="$WORKDIR/$2.yaml"
  cat > "$out" <<EOF
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
networking:
  podSubnet: 10.24${idx}.0.0/16
  serviceSubnet: 10.9${idx}.0.0/16
EOF
  printf '%s' "$out"
}

phase "creating kind clusters ${SPOKES}"
idx=5
for c in $SPOKES; do
  if kind get clusters 2>/dev/null | grep -qx "$c"; then
    log "reusing existing cluster $c"
  else
    created+=("$c")
    kind create cluster --name "$c" --config "$(kind_config "$idx" "$c")" --wait 180s >/dev/null &
  fi
  idx=$((idx + 1))
done
wait || die "a kind cluster failed to come up"

for c in $SPOKES; do
  kind get kubeconfig --name "$c" > "$WORKDIR/$c.kubeconfig" || die "no kubeconfig for $c"
  chmod 600 "$WORKDIR/$c.kubeconfig"
done

spoke() {
  local s=$1; shift
  kubectl --kubeconfig "$WORKDIR/$s.kubeconfig" "$@"
}

# Every pod in kube-system Running and Ready, before anything is installed on
# top. A cluster whose kube-proxy lost the race for CPU still answers `kind
# create --wait` — the apiserver is healthy, only the dataplane is not — and
# then every pod in it fails on a service IP. Waiting here turns that into a
# clear failure in twenty seconds instead of a five-minute lease-retry timeout
# that reads like an operator bug.
phase "waiting for kube-system on each cluster"
for c in $SPOKES; do
  spoke "$c" wait --for=condition=Ready pods --all -n kube-system --timeout=240s >/dev/null \
    || { spoke "$c" -n kube-system get pods -o wide || true; die "$c never got a healthy kube-system"; }
  log "$c dataplane ready"
done

phase "loading images"
for s in $SPOKES; do
  kind load docker-image "${IMAGE_REPO}/kp-all-in-one:${IMAGE_TAG}" --name "$s" >/dev/null &
done
kind load docker-image "$HUB_IMAGE" --name "$HUB_CLUSTER" >/dev/null &
wait || die "loading an image into a kind cluster failed"

hub() { spoke "$HUB_CLUSTER" "$@"; }
HUB_KUBECONFIG="$WORKDIR/$HUB_CLUSTER.kubeconfig"

# --- 3. The spokes ----------------------------------------------------------
# Each spoke runs the real operator, because the assertion below is about what
# the product's own tenancy reconciler grants — not about what this script can
# write by hand.
for s in $SPOKES; do
  phase "installing the operator on $s"
  helm upgrade --install kp ./charts/kp-cluster \
    --kubeconfig "$WORKDIR/$s.kubeconfig" \
    --namespace "$HUB_NS" --create-namespace \
    --set deploymentMode=allInOne \
    --set image.registry="$IMAGE_REPO" \
    --set image.tag="$IMAGE_TAG" \
    --set image.pullPolicy=Never \
    --set agent.enabled=false \
    --set fileagent.enabled=false \
    --set operator.metricsAddr=:0 \
    --set operator.healthAddr=:0 \
    --wait --timeout 5m >/dev/null
done

ws_for() { case "$1" in *az1) echo fleet-a;; *) echo fleet-b;; esac; }

for s in $SPOKES; do
  ws="$(ws_for "$s")"
  # Only the Workspace is applied. The namespace, the per-role ClusterRoles and
  # both RoleBindings — including the one for kp:workspace:<ws> — have to come
  # from the reconciler, or the assertion proves nothing about the code.
  cat <<EOF | spoke "$s" apply -f - >/dev/null
apiVersion: workspace.scclabs.dev/v1alpha1
kind: Workspace
metadata:
  name: $ws
spec:
  displayName: $ws
  members:
    - name: alice@$ws
      role: owner
EOF

  phase "waiting for $s to reconcile $ws"
  ready=""
  for _ in $(seq 1 60); do
    if spoke "$s" get rolebinding kp-group -n "$ws" >/dev/null 2>&1; then ready=1; break; fi
    sleep 5
  done
  [ -n "$ready" ] || {
    spoke "$s" get workspaces -o wide || true
    spoke "$s" -n "$HUB_NS" logs -l app.kubernetes.io/name=kubeport --tail=80 || true
    die "$s never produced the kp-group RoleBinding in $ws"
  }
  # The subject must be the group the hub impersonates. A binding to Users only
  # authorizes the per-member path and leaves every proxied call a 403.
  spoke "$s" get rolebinding kp-group -n "$ws" -o jsonpath='{.subjects[*].name}' \
    | grep -qx "kp:workspace:$ws" \
    || die "$s bound kp-group to the wrong subject; want kp:workspace:$ws"
  log "$s reconciled $ws, group binding present"
done

# On az1 only, an object inside the tenant namespace: the one thing that makes
# the two clusters distinguishable, so "az2 does not answer with az1's object"
# cannot pass by accident.
spoke "$HUB_CLUSTER" apply -f - >/dev/null <<'EOF'
apiVersion: workspace.scclabs.dev/v1alpha1
kind: SSHKey
metadata:
  name: fleet-key
  namespace: fleet-a
spec:
  owner: alice@fleet-a
  publicKey: ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl fleet@test
EOF

# --- 4. The hub -------------------------------------------------------------
# Installed from its chart, so this tier also covers the chart's own values, but
# into the hub cluster rather than a cluster of its own.
phase "installing kp-hub into $HUB_CLUSTER"
helm upgrade --install hub ./charts/kp-hub \
  --kubeconfig "$HUB_KUBECONFIG" \
  --namespace "$HUB_NS" --create-namespace \
  --set image.registry="$IMAGE_REPO" \
  --set image.tag="$IMAGE_TAG" \
  --set image.pullPolicy=Never \
  --set api.allowAnonymous=true \
  --set tunnel.enabled=false \
  --wait --timeout 5m >/dev/null
log "hub running in $HUB_NS on $HUB_CLUSTER"

# --- 5. Registration --------------------------------------------------------
# Direct mode: the hub reads a kubeconfig out of a Secret in its own namespace
# and dials the api-server itself. The address has to be one a *pod* can reach,
# so the node's own admin.conf is used rather than the 127.0.0.1 kubeconfig
# kind hands the caller.
for s in $SPOKES; do
  phase "registering $s"
  docker exec "${s}-control-plane" cat /etc/kubernetes/admin.conf > "$WORKDIR/$s.admin.conf" \
    || die "could not read admin.conf from ${s}-control-plane"
  hub create secret generic "$s-kubeconfig" -n "$HUB_NS" \
    --from-file=kubeconfig="$WORKDIR/$s.admin.conf" >/dev/null
  cat <<EOF | hub apply -f - >/dev/null
apiVersion: cluster.scclabs.dev/v1alpha1
kind: ManagedCluster
metadata:
  name: $s
spec:
  displayName: $s
  region: local
  connectMode: Direct
  kubeConfigSecretRef: $s-kubeconfig
EOF
done

hub -n "$HUB_NS" rollout status deploy/hub-kp-hub --timeout=180s >/dev/null
kubectl --kubeconfig "$HUB_KUBECONFIG" -n "$HUB_NS" port-forward svc/hub-kp-hub "$HUB_PORT":80 \
  >"$WORKDIR/port-forward.log" 2>&1 &
PF_PID=$!
for _ in $(seq 1 30); do
  curl -fsS "http://127.0.0.1:${HUB_PORT}/healthz" >/dev/null 2>&1 && break
  sleep 1
done
curl -fsS "http://127.0.0.1:${HUB_PORT}/healthz" >/dev/null || die "kp-hub did not become reachable"

KPCTL="$WORKDIR/bin/kpctl"
# Every kpctl call is bounded. /api/v1/clusters fans out to each registered
# cluster for health and inventory, and the hub's dynamic clients carry no
# request timeout of their own — so one unresponsive spoke makes the call
# block forever, and a caller that just waits hangs the whole job until CI
# kills it 25 minutes later. A timeout names the failure instead.
KP_CC_CALL_TIMEOUT="${KP_CC_CALL_TIMEOUT:-45}"
kp() { timeout "$KP_CC_CALL_TIMEOUT" "$KPCTL" --hub "http://127.0.0.1:${HUB_PORT}" --no-color "$@"; }
# kp_soft is the same call with the timeout made legible to the retry loops.
kp_soft() {
  local out
  out="$(kp "$@" 2>&1)" && { printf '%s' "$out"; return 0; }
  case $? in 124) printf '{"code":"TIMEOUT","message":"kpctl %s exceeded %ss"}' "$*" "$KP_CC_CALL_TIMEOUT" ;; *) printf '%s' "$out" ;; esac
  return 1
}

# --- 6. Assertions ----------------------------------------------------------
phase "asserting both clusters are registered and healthy"
missing=""
for attempt in $(seq 1 15); do
  listed="$(kp_soft cluster list -o json 2>/dev/null || true)"
  missing=""
  for s in $SPOKES; do
    printf '%s' "$listed" | grep -q "\"$s\"" || missing="$missing $s"
  done
  [ -z "$missing" ] && break
  # A bounded call that times out is retried, but the log says so: otherwise a
  # slow fan-out looks identical to a hang from the outside.
  log "attempt $attempt: clusters not yet listed (${missing# })"
  sleep 2
done
if [ -n "$missing" ]; then
  hub -n "$HUB_NS" get managedclusters -o wide || true
  hub get pods -A -o wide || true
  die "cluster list never showed:$missing
$listed"
fi
log "kpctl cluster list sees $(echo $SPOKES)"

phase "asserting a proxied read reaches the right cluster"
# fleet-key exists on az1 alone. Asking the hub for it by workspace must find it
# on az1 (impersonated, inside the tenant namespace) and find nothing on az2.
first="$(echo $SPOKES | awk '{print $1}')"
second="$(echo $SPOKES | awk '{print $2}')"
ws1="$(ws_for "$first")"
ws2="$(ws_for "$second")"

got=""
for _ in $(seq 1 30); do
  got="$(kp_soft --cluster "$first" --workspace "$ws1" get sshkeys -o json || true)"
  printf '%s' "$got" | grep -q 'fleet-key' && break
  sleep 2
done
printf '%s' "$got" | grep -q 'fleet-key' \
  || die "kpctl --cluster $first --workspace $ws1 get sshkeys did not return fleet-key:
$got"
log "$first answered for $ws1"

other="$(kp_soft --cluster "$second" --workspace "$ws2" get sshkeys -o json || true)"
if printf '%s' "$other" | grep -q 'fleet-key'; then
  die "$second returned $ws1's object — the two clusters are not distinct:
$other"
fi
log "$second did not answer with $first's object"

phase "asserting per-cluster status"
kp cluster status "$second" -o json >/dev/null || die "cluster status $second failed"
log "cluster status works for $second"

printf '\nPASS: two clusters behind one hub, driven by kpctl --cluster\n'
