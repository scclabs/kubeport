# kubeport — agent guide

kubeport is a stateless, single-cluster modular monorepo for cloud-native AI compute: dev machines,
training, inference, image dock, storage, catalog, metering, RL and high-density sandboxes — plus
`kp-apiserver`, the stateless single-cluster REST API server & embedded Cluster/OpenAPI Inspector (zero external database),
and `kpctl`. Multi-cluster federation, commercial billing/wallets, unified IAM, and the full React Web
Console live in the independent nested subproject [`kubeport-cloud/`](kubeport-cloud/README.md).
Module path `github.com/scclabs/kubeport` (Go 1.26; nested `apis` module targets Go 1.25).

## The one rule that matters

**Modules never import each other.** `modules/{A}` may import `apis/` and `pkg/` and nothing
else — not `modules/{B}`, not `apiserver/`. `depguard` in `make lint` and `test/boundary` in
`go test ./...` both enforce it, so a violation fails the build, not a review. The design's
point is that `train` can change without re-validating `rl`.

| Need | Home |
| --- | --- |
| A typed object both sides produce/consume | `apis/{group}/v1alpha1` |
| A stateless helper (retry, patch, client) | `pkg/{name}` |
| Shared business logic | **refactor** — usually a missing CRD or controller |

## Layout

```
apis/                    its own Go module: github.com/scclabs/kubeport/apis
  go.mod                 k8s.io/apimachinery only — no controller-runtime
  {group}/v1alpha1/      CRD types — the only cross-module contract
  wellknown/             labels, annotations, finalizers, fixed names
  scheme/, internal/scheme/   one registration point; typed SchemeBuilder
pkg/                     stateless libraries (kubeutil, harbor, testenv, operators, kinds, schema, identity, volumeio, sshacl, version)
modules/{name}/          one module: controller/ + pkg/ + AGENTS.md
apiserver/               kp-apiserver: stateless single-cluster semantic REST API & console host
  server/                HTTP mechanics only: router, middleware, MapError, console
  http_table.go          the one place a Routes table is built from Server methods
cli/                     kpctl (ui = shared types, apiclient = API client, cmd = commands)
cmd/                     thin entrypoints; they compose modules, nothing else
charts/kp-cluster/       single Helm chart (operators + optional kp-apiserver API server; CRDs live here and envtest loads them)
kubeport-cloud/          independent multi-cluster commercial control plane & Web Console (own go.mod)
test/boundary/           architecture tests
```

### apis/ is a separate module

Its own `go.mod` lets an external SDK `go get github.com/scclabs/kubeport/apis@v...`
and receive CRD types, DeepCopy and `wellknown` — nothing else. It must stay free of
controller-runtime and client-go (CI fails if either enters its graph), which is why
group builders come from `apis/internal/scheme`. Consequences the Makefile handles
but that are easy to trip over:

- Root `go build/vet/test ./...` and `golangci-lint run ./...` **skip `apis/`** — a
  nested module is its own world. Use `make vet|test|lint`, or `cd apis` first.
- `controller-gen` from the root cannot see `./apis/...`; `make generate manifests`
  run it from inside `apis/`.
- Root `go.mod` pins `replace .../apis => ./apis`; bump both, and `gofmt -l` each.

### The eleven modules

Read a module's own `AGENTS.md` before changing it: that is its local contract.

- [workspace](modules/workspace/AGENTS.md) — unified workspaces, pools, queues, instance types, SSH keys
- [image](modules/image/AGENTS.md) — the image dock: build, commit, import, inspect, warm
- [storage](modules/storage/AGENTS.md) — cloud disks, parallel volumes, object mounts, public data
- [catalog](modules/catalog/AGENTS.md) — model and dataset versions
- [gateway](modules/gateway/AGENTS.md) — Shared/Dedicated SSH & HTTP gateways, Gateway API L7 routes, and workspace network policies
- [metering](modules/metering/AGENTS.md) — pure physical usage records (pricing-free)
- [devbox](modules/devbox/AGENTS.md) — the AI dev machine, SSH-key injected
- [train](modules/train/AGENTS.md) — TrainJob, groups, sweeps, benchmarks
- [infer](modules/infer/AGENTS.md) — InferService and its rollouts
- [rl](modules/rl/AGENTS.md) — RLJob: rollout + sandbox env + trainer roles
- [sandbox](modules/sandbox/AGENTS.md) — warm SandboxPools and claims

`apiserver/` is the stateless REST API server (cluster-level auth, inventory cache, STS, console), not a
module. `cmd/` is where composition happens: `kp-operator-core` wires six control-plane modules,
`kp-operator-workload` five workload modules, `kp-all-in-one` eleven. A module's
`controller.Register` is its only entry point.

## Daily loop

```bash
make generate manifests   # after touching apis/ (runs controller-gen inside apis/)
make test                 # unit only: no cluster, no API server (MOD=devbox scopes)
make lint                 # depguard firewall + static checks, both modules
make build                # bin/kpctl, bin/kp-apiserver, ...
make test-integration     # envtest: real apiserver + the chart's CRDs
make e2e                  # kind + Helm + this tree's operator, end to end
```

`make verify` fails if generated code or CRDs are stale; commit generated files.

### The three test tiers

Selected by build tags, not `t.Skip` — a skip still reports `ok` and runs nowhere.

| Tier | Tag | Command | Sees |
| --- | --- | --- | --- |
| unit | — | `make test` | reconciler logic; no API object store |
| integration | `integration` | `make test-integration` | envtest apiserver, chart CRDs, no kubelet |
| e2e | `e2e` | `make e2e` | chart + image + **RBAC** + a real kubelet |

A new envtest test starts with `//go:build integration` and calls `pkg/testenv.Start`.
`make test-integration` derives its package list from `go list` and fails if the tag
selects nothing, so a forgotten tag is a red build. The e2e tier covers what envtest
structurally cannot: envtest's identity is cluster-admin, so a missing rule in
`charts/kp-cluster/templates/rbac.yaml` looks green there and leaves every Workspace
in Pending on a real cluster. `hack/e2e/run.sh` drives the whole loop — Workspace →
DevBox → snapshot into an in-cluster registry → TrainJob → InferService — and
`test/e2e/e2e_test.go` asserts on status fields only.

## Conventions

- **Single `Workspace` isolation unit.** `Workspace` is cluster-scoped and is the sole
  tenancy/project boundary: it owns a namespace, resource/storage pool allowlists
  (multi-tenant users and RBAC live upstream in `kubeport-cloud/`), quota ceilings (`maxStorageGiB`, `maxPods`, `maxDedicatedGateways`), workspace
  network policy (`spec.network`: `egressMode`, `isolateCrossWorkspace`, `gatewayAccessMode`),
  logical GPU quotas (`spec.computeQuotas`, `spec.spotQuota`), and Kueue-projected queues
  (`"ondemand"`, `"spot"`, plus optional `spec.subQueues`, reflected in `status.queues`).
  Every namespaced object lives in its namespace. Use
  `apis/wellknown` helpers (`WorkspaceNamespace`, `WorkloadLabels`) rather than
  formatting names by hand.
- **API groups**: `{module}.scclabs.dev/v1alpha1`. One group per module, owned by
  that module. Never put another module's types in your group.
- **Status, not logs.** Reconcilers report through `status.phase`/`status.conditions`;
  `pkg/kubeutil.SetCondition` is canonical. Nothing waits by scraping logs — `kpctl
  --wait` polls status.
- **Idempotency.** Create paths honour the `kubeport.scclabs.dev/idempotency-key`
  annotation and `Idempotency-Key` HTTP header (24h in-memory cache in `kp-apiserver`),
  so an agent may retry a `kpctl` call after a timeout.
- **Fixed secret names** (`ImagePullSecretName`, `DevBoxAuthorizedKeysSecret`, …) live
  in `apis/wellknown`. Read the constant; never retype the string.
- **Never prompt in agent mode.** `KP_AGENT=1` means no y/N, no colour, JSON output,
  structured errors on stderr: `{"code","message","hint","retryable"}`.

## Adding a module

1. `apis/{name}/v1alpha1/` — types + `groupversion_info.go`, register in `apis/scheme`.
2. `modules/{name}/controller/register.go` — `Register(ctrl.Manager) error` + kind list.
3. `modules/{name}/AGENTS.md` — scope, boundary rules, deps (the boundary test needs it).
4. Wire it into the right `cmd/*` entrypoint, then `make generate manifests && make test lint`.

Adding a kind: edit the group's `types.go`, `make generate manifests`, add the
reconciler, and update `pkg/kinds/kinds.go` and `pkg/schema/schema.go` so `kpctl schema`,
MCP tools, and `/v1/openapi.json` know it — an agent that cannot introspect a kind will
invent its fields.

## Delivery and credentials

Source is private; artifacts are public: `ghcr.io/scclabs/kubeport/{component}:{tag}` and Helm
`oci://ghcr.io/scclabs/charts/kp-cluster`. Consumers set `GOPRIVATE=github.com/scclabs/*` and
authenticate to GHCR. Client config is `~/.kubeport/config.yaml` (0600); `KP_API_KEY`,
`KP_SERVER` and `KP_WORKSPACE` override it per process, which is how parallel
agents target different workspaces without racing on the file.
