# kubeport — agent guide

kubeport is a single-cluster-first modular monorepo for cloud-native AI compute: dev machines,
training, inference, image dock, storage, catalog, metering, RL and high-density sandboxes — plus
`kp-hub`, the REST API gateway & embedded console (`--mode=standalone` for zero-DB single-cluster
deployments, with `--mode=fleet` as an optional multi-cluster aggregation extension), and `kpctl`.
Module path `github.com/scclabs/kubeport` (Go 1.26; nested `apis` module targets Go 1.25).

## The one rule that matters

**Modules never import each other.** `modules/{A}` may import `apis/` and `pkg/` and nothing
else — not `modules/{B}`, not `hub/`. `depguard` in `make lint` and `test/boundary` in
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
pkg/                     stateless libraries (kubeutil, tunnel, harbor, testenv, operators, kinds, schema)
modules/{name}/          one module: controller/ + pkg/ + AGENTS.md
hub/                     kp-hub: semantic API, console host, tunnel server
  server/                HTTP mechanics only: router, middleware, MapError, console
  http_table.go          the one place a Routes table is built from Hub methods
cli/                     kpctl (ui = shared types, hubapi = API client, cmd = commands)
cmd/                     thin entrypoints; they compose modules, nothing else
charts/                  kp-hub, kp-cluster (CRDs live here, and envtest loads them)
web/                     React console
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

- [workspace](modules/workspace/AGENTS.md) — tenants, pools, queues, instance types, SSH keys
- [image](modules/image/AGENTS.md) — the image dock: build, commit, import, inspect, warm
- [storage](modules/storage/AGENTS.md) — cloud disks, parallel volumes, object mounts, public data
- [catalog](modules/catalog/AGENTS.md) — model and dataset versions
- [gateway](modules/gateway/AGENTS.md) — SSH routes into dev boxes
- [metering](modules/metering/AGENTS.md) — usage records and billing rules
- [devbox](modules/devbox/AGENTS.md) — the AI dev machine, SSH-key injected
- [train](modules/train/AGENTS.md) — TrainJob, groups, sweeps, benchmarks
- [infer](modules/infer/AGENTS.md) — InferService and its rollouts
- [rl](modules/rl/AGENTS.md) — RLJob: rollout + sandbox env + trainer roles
- [sandbox](modules/sandbox/AGENTS.md) — warm SandboxPools and claims

`hub/` is the aggregation plane (auth, tunnel, inventory), not a module. `cmd/` is
where composition happens: `kp-operator-core` wires six control-plane modules,
`kp-operator-workload` five workload modules, `kp-all-in-one` eleven. A module's
`controller.Register` is its only entry point.

## Daily loop

```bash
make generate manifests   # after touching apis/ (runs controller-gen inside apis/)
make test                 # unit only: no cluster, no API server (MOD=devbox scopes)
make lint                 # depguard firewall + static checks, both modules
make build                # bin/kpctl, bin/kp-hub, ...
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

- **The tunnel negotiates its own framing.** `pkg/tunnel` offers `h2` and a yamux label
  over ALPN on one port; an agent sending no ALPN is served as yamux, so an old fleet
  keeps connecting. One `RoundTrip` is one exchange. The hub is the only HTTP/2 client
  and the agent the only server, which is why liveness is a hub-issued poll of
  `HeartbeatPath`, not a push. The ALPN label must stay exactly `"h2"` (`net/http`
  refuses anything else before it reads a byte), and the hub's client must never be an
  `*http.Client` over the tunnel conn: the pool keys by address, sees a duplicate, and
  closes the tunnel.
- **API groups**: `{module}.scclabs.dev/v1alpha1`. One group per module, owned by
  that module. Never put another module's types in your group.
- **Workspaces are namespaces.** `Workspace` is cluster-scoped; every namespaced object
  lives in its namespace. Use `apis/wellknown` helpers (`WorkspaceNamespace`,
  `WorkloadLabels`) rather than formatting names by hand.
- **Status, not logs.** Reconcilers report through `status.phase`/`status.conditions`;
  `pkg/kubeutil.SetCondition` is canonical. Nothing waits by scraping logs — `kpctl
  --wait` polls status.
- **Idempotency.** Create paths honour the `kubeport.scclabs.dev/idempotency-key`
  annotation, so an agent may retry a `kpctl` call after a timeout.
- **Fixed secret names** (`ImagePullSecretName`, `DevBoxDockerConfigSecret`, …) live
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
`oci://ghcr.io/scclabs/charts/{chart}`. Consumers set `GOPRIVATE=github.com/scclabs/*` and
authenticate to GHCR. Client config is `~/.kubeport/config.yaml` (0600); `KP_API_KEY`,
`KP_HUB_URL`, `KP_CLUSTER` and `KP_WORKSPACE` override it per process, which is how parallel
agents target different tenants without racing on the file.
