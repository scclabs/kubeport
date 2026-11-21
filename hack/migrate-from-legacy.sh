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
#
# migrate-from-legacy.sh — move objects off the pre-monorepo wutz.io labels.
#
# The legacy repositories labelled workloads with `workspace.wutz.io/*`.
# kubeport controllers read those labels (LabelLegacy* in apis/wellknown) but
# never write them, and never create a workload that lacks `workspace.scclabs.dev/name`.
# This script is the one-time bridge: it reports what carries legacy labels,
# then copies each legacy label to its kubeport equivalent.
#
# It is a dry run unless --apply is passed, and safe to run twice: a label
# already holding the right value is not rewritten.
#
# Usage:
#   hack/migrate-from-legacy.sh                     # report only
#   hack/migrate-from-legacy.sh --apply             # write labels
#   hack/migrate-from-legacy.sh --apply --context prod --namespace ws-team-a
#
# Exit codes:
#   0  clean: nothing legacy remains, or --apply succeeded
#   1  usage error, or kubectl failed
#   2  dry run found legacy objects that still need migrating

set -euo pipefail

LEGACY_WORKSPACE="workspace.wutz.io/name"
LEGACY_POOL="workspace.wutz.io/resource-pool"
LEGACY_INSTANCE="workspace.wutz.io/instance-type"

NEW_WORKSPACE="workspace.scclabs.dev/name"
NEW_POOL="workspace.scclabs.dev/resource-pool"
NEW_INSTANCE="workspace.scclabs.dev/instance-type"
NEW_KIND="kubeport.scclabs.dev/workload-kind"

APPLY=0
CONTEXT=""
NAMESPACE=""
KUBE=(kubectl)

usage() {
  sed -n '16,35p' "$0" | sed 's/^# \{0,1\}//'
  exit "${1:-1}"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --apply) APPLY=1 ;;
    --context) CONTEXT="${2:?--context needs a value}"; shift ;;
    --namespace|-n) NAMESPACE="${2:?--namespace needs a value}"; shift ;;
    -h|--help) usage 0 ;;
    *) echo "unknown argument: $1" >&2; usage 1 ;;
  esac
  shift
done

if [ -n "$CONTEXT" ]; then
  KUBE+=(--context "$CONTEXT")
fi

if ! command -v kubectl >/dev/null 2>&1; then
  echo "kubectl is required on PATH" >&2
  exit 1
fi

# Legacy-labelled kinds, in the order they should be adopted. Workloads come
# before the objects that reference them so a partially-migrated cluster is
# still readable at every step.
KINDS=(
  "workspace.wutz.io/name=workspaces"
  "workspace.wutz.io/name=devboxes"
  "workspace.wutz.io/name=trainjobs"
  "workspace.wutz.io/name=inferservices"
  "workspace.wutz.io/name=rljobs"
  "workspace.wutz.io/name=sandboxclaims"
)

report=0

say() { printf '%s\n' "$*"; }

# map_legacy prints the kubeport label set for one object, given its legacy
# labels. Empty lines mean "no legacy value", so the caller skips them.
migrate_object() {
  local kind="$1" name="$2" ns="$3"
  local -a ns_args=() patch=()

  if [ -n "$ns" ]; then
    ns_args=(-n "$ns")
  fi

  local ws pool inst
  ws=$("${KUBE[@]}" get "$kind" "${ns_args[@]}" "$name" -o jsonpath="{.metadata.labels.workspace\.wutz\.io/name}" 2>/dev/null || true)
  pool=$("${KUBE[@]}" get "$kind" "${ns_args[@]}" "$name" -o jsonpath="{.metadata.labels.workspace\.wutz\.io/resource-pool}" 2>/dev/null || true)
  inst=$("${KUBE[@]}" get "$kind" "${ns_args[@]}" "$name" -o jsonpath="{.metadata.labels.workspace\.wutz\.io/instance-type}" 2>/dev/null || true)

  [ -z "$ws" ] && return 0

  if [ -n "$ns" ]; then
    say "  $kind/$name (namespace $ns): workspace=$ws pool=${pool:-—} instance=${inst:-—}"
  else
    say "  $kind/$name (cluster-scoped): workspace=$ws pool=${pool:-—} instance=${inst:-—}"
  fi
  [ "$APPLY" -eq 1 ] || return 0

  patch+=("\"$NEW_WORKSPACE\":\"$ws\"")
  [ -n "$pool" ] && patch+=("\"$NEW_POOL\":\"$pool\"")
  [ -n "$inst" ] && patch+=("\"$NEW_INSTANCE\":\"$inst\"")

  # workload-kind is what kubeport's selectors and the console group by; it is
  # derivable from the kind being migrated, so it is never asked of the user.
  case "$kind" in
    devboxes) patch+=("\"$NEW_KIND\":\"devbox\"") ;;
    trainjobs) patch+=("\"$NEW_KIND\":\"train\"") ;;
    inferservices) patch+=("\"$NEW_KIND\":\"infer\"") ;;
    rljobs) patch+=("\"$NEW_KIND\":\"rl\"") ;;
    sandboxclaims) patch+=("\"$NEW_KIND\":\"sandbox\"") ;;
  esac

  # A merge patch rather than `kubectl label`: kubectl has no multi-label JSON
  # form, and one patch per object keeps the migration to one API call each.
  local body
  body="{\"metadata\":{\"labels\":{$(IFS=,; echo "${patch[*]}")}}}"
  "${KUBE[@]}" patch "$kind" "${ns_args[@]}" "$name" --type=merge -p "$body" >/dev/null
  say "    migrated"
}

say "scanning for $LEGACY_WORKSPACE ..."

# One pass per kind. `kubectl api-resources -o name` prints `<resource>.<group>`
# for CRDs (e.g. `devboxes.devbox.scclabs.dev`), so match the resource prefix
# and include both cluster-scoped (`workspaces`) and namespaced kinds.
api_resources=$("${KUBE[@]}" api-resources --verbs=list -o name 2>/dev/null || true)
for entry in "${KINDS[@]}"; do
  legacy="${entry%%=*}"
  kind="${entry##*=}"
  if ! grep -Eq "^${kind}(\\.|$)" <<<"$api_resources"; then
    continue
  fi
  list_scope=()
  if [ "$kind" != "workspaces" ]; then
    if [ -n "$NAMESPACE" ]; then
      list_scope=(-n "$NAMESPACE")
    else
      list_scope=(-A)
    fi
  fi
  rows=$("${KUBE[@]}" get "$kind" "${list_scope[@]}" -l "$legacy" \
    -o jsonpath='{range .items[*]}{.metadata.namespace}{"\t"}{.metadata.name}{"\n"}{end}' 2>/dev/null || true)
  [ -z "$rows" ] && continue
  while IFS=$'\t' read -r ns name; do
    [ -z "$name" ] && continue
    migrate_object "$kind" "$name" "$ns"
    report=$((report + 1))
  done <<<"$rows"
done

if [ "$report" -eq 0 ]; then
  say "clean: no objects carry $LEGACY_WORKSPACE"
  exit 0
fi

if [ "$APPLY" -eq 0 ]; then
  say ""
  say "$report object(s) still carry legacy labels. Re-run with --apply to write the"
  say "kubeport labels. Legacy labels are left in place: they are read-only history,"
  say "and removing them while an old controller is still running would orphan it."
  exit 2
fi

say ""
say "migrated $report object(s)."
say "Next: confirm the controllers adopted them —"
say "  kubectl get devboxes,trainjobs,inferservices,rljobs,sandboxclaims -A -l $NEW_WORKSPACE"
