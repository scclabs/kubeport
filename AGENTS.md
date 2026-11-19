# kubeport — agent guide

kubeport is a modular monorepo for cloud-native AI compute: dev machines,
distributed training, inference, image dock, parallel/object storage, catalog,
metering, reinforcement learning, high-density sandboxes — plus `kubeport-hub`,
the multi-cluster aggregation plane, and `kpctl`, the agent-native CLI.

Module path: `github.com/scclabs/kubeport`. Go 1.25. The API contract is a
nested module, `github.com/scclabs/kubeport/apis`.

## The one rule that matters

**Modules never import each other.** `modules/{A}` may import `apis/` and
`pkg/` and nothing else. It may not import `modules/{B}`, and it may not import
`hub/`. This is enforced twice — by `depguard` in `make lint` and by
`test/boundary` in `go test ./...` — so a violation fails the build, not a
review.

Why: two modules that import each other are one module with two names. The
design's whole point is that `train` can be developed, tested and upgraded
without re-validating `rl`.

When two modules need the same thing:

| Need | Home |
| --- | --- |
| A typed object both sides produce/consume | `apis/{group}/v1alpha1` |
| A stateless helper (retry, patch, client) | `pkg/{name}` |
| Shared business logic | **refactor**: usually it is a missing CRD or a missing controller |

## Layout

```
apis/                    its own Go module: github.com/scclabs/kubeport/apis
  go.mod                 depends on k8s.io/apimachinery only — no controller-runtime
  {group}/v1alpha1/      CRD types — the only cross-module contract
  wellknown/             labels, annotations, finalizers, fixed names
  scheme/                one registration point for every binary
  internal/scheme/       typed SchemeBuilder (replaces controller-runtime's)
pkg/                     stateless libraries (kubeutil, tunnel, harbor, testenv, operators)
modules/{name}/          one module: controller/ + pkg/ + AGENTS.md
hub/                     kp-hub: semantic API, console host, tunnel server
  server/                HTTP mechanics only: router, middleware, MapError, console
  http_table.go          the one place a Routes table is built from Hub methods
cli/                     kpctl (cli/ui = shared types, cli/hubapi = API client, cli/cmd = commands)
cmd/                     thin entrypoints; they compose modules, nothing else
charts/                  kubeport-hub, kubeport-cluster (CRDs live here, and envtest loads them)
web/                     React console
test/boundary/           architecture tests
```

### apis/ is a separate module

`apis/` has its own `go.mod` (`github.com/scclabs/kubeport/apis`) so an
external SDK can `go get github.com/scclabs/kubeport/apis@v...` and receive
CRD types, DeepCopy and `wellknown` — and nothing else. It must stay free of
controller-runtime and client-go; CI fails if either appears in its
dependency graph. That is why the group builders come from
`apis/internal/scheme` rather than `sigs.k8s.io/controller-runtime/pkg/scheme`.

Consequences, all handled by the Makefile but easy to trip over:

- Root `go build ./...`, `go vet ./...`, `go test ./...` and `golangci-lint
  run ./...` **do not descend into `apis/`** — a nested module is its own
  world. Use `make vet`, `make test`, `make lint`, or `cd apis` first.
- `controller-gen` from the repo root cannot see `./apis/...`. `make
  generate` and `make manifests` run it from inside `apis/`.
- The root `go.mod` pins `replace github.com/scclabs/kubeport/apis => ./apis`,
  so in-repo builds use the working tree. Bump both modules together.
- `gofmt -l .` from the root also skips `apis/`; run it in both.

### The twelve modules, one line each

Read a module's own `AGENTS.md` before changing it: it is that module's local
contract.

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
- [hub](hub/AGENTS.md) — the aggregation plane (auth, tunnel, inventory), not a module

`cmd/` is where composition happens: `kp-operator-core` wires six control-plane
modules, `kp-operator-workload` five workload modules, `kp-all-in-one` eleven. A
module's `controller.Register` is its only entry point.

## Daily loop

```bash
make generate manifests   # after touching apis/ (runs controller-gen inside apis/)
make test                 # unit only: no cluster, no API server
make lint                 # depguard firewall + static checks, both modules
make build                # bin/kpctl, bin/kp-hub, ...
make test-integration     # envtest: real apiserver + the chart's CRDs
make e2e                  # kind + Helm + this tree's operator, end to end
```

`make verify` fails if generated code is stale. Commit generated files.

### The three test tiers

Selected by build tags, not by `t.Skip` — a skipped test still reports `ok`,
which is how the integration suite spent months running nowhere.

| Tier | Tag | Command | Sees |
| --- | --- | --- | --- |
| unit | — | `make test` | reconciler logic; no API object store |
| integration | `integration` | `make test-integration` | envtest apiserver, chart CRDs, no kubelet |
| e2e | `e2e` | `make e2e` | chart + image + **RBAC** + a real kubelet |

A new envtest test goes in a file whose first line is `//go:build integration`
and calls `pkg/testenv.Start`. `make test-integration` derives its package list
from `go list` and fails if the tag selects nothing, so a forgotten tag is a
red build, not a silently empty run.

The e2e tier exists for what envtest structurally cannot see: envtest's identity
is cluster-admin, so a missing rule in `charts/kp-cluster/templates/rbac.yaml`
looks green there and leaves every Workspace in Pending on a real cluster.
`hack/e2e/run.sh` drives it; `test/e2e/e2e_test.go` holds the assertions and
reads status fields only.

## Conventions

- **The tunnel negotiates its own framing.** `pkg/tunnel` offers `h2` and a
  yamux label over ALPN on one port; an agent that sends no ALPN is served as
  yamux, so an old fleet keeps connecting. On either framing one `RoundTrip` is
  one exchange. The hub is the connection's only HTTP/2 client and the agent its
  only server, which is why liveness is a hub-issued poll of `HeartbeatPath` and
  not a push. The ALPN label must stay exactly `"h2"`: `net/http` refuses a
  connection whose negotiated protocol is anything else before it reads a byte.
  Never hand the hub's client an `*http.Client` over the tunnel conn — the pool
  keys connections by address, sees a duplicate, and closes the tunnel.
- **API groups**: `{module}.scclabs.dev/v1alpha1`. One group per module, owned
  by that module. Never put another module's types in your group.
- **Workspaces are namespaces.** `Workspace` is cluster-scoped; every namespaced
  object carries `scclabs.dev/workspace` and lives in the workspace namespace.
  Use `apis/wellknown` helpers (`WorkspaceNamespace`, `WorkloadLabels`) rather
  than formatting names by hand.
- **Status, not logs.** Reconcilers report through `status.phase` and
  `status.conditions`. `pkg/kubeutil.SetCondition` is the canonical helper.
  Nothing waits by scraping logs — `kpctl --wait` polls status.
- **Idempotency.** Create paths honour the `scclabs.dev/idempotency-key`
  annotation, so an agent may retry a `kpctl` call after a timeout.
- **Fixed secret names** (`ImagePullSecretName`, `DevBoxDockerConfigSecret`,
  …) live in `apis/wellknown` as constants. Read them from there; never retype
  the string.
- **Never prompt in agent mode.** `KP_AGENT=1` means no y/N, no colour, JSON
  output, structured errors on stderr: `{"code","message","hint","retryable"}`.

## Adding a module

1. `apis/{name}/v1alpha1/` — types + `groupversion_info.go`, register in
   `apis/scheme`.
2. `modules/{name}/controller/register.go` — `Register(ctrl.Manager) error` and
   the kind list.
3. `modules/{name}/AGENTS.md` — scope, boundary rules, dependencies (the
   boundary test requires it).
4. Wire it into the right `cmd/*` entrypoint.
5. `make generate manifests`, then `make test lint`.

## Adding a kind to an existing module

Edit the group's `types.go`, `make generate manifests`, add the reconciler,
and update `cli/schema.go` so `kpctl schema` knows it — an agent that cannot
introspect a kind will invent its fields.

## Delivery
Source is private; artifacts are public:
`ghcr.io/scclabs/kubeport/{component}:{tag}`, Helm
`oci://ghcr.io/scclabs/charts/{chart}`. Consumers set
`GOPRIVATE=github.com/scclabs/*` and authenticate to GHCR.

## Secrets and credentials

Client config is `~/.kubeport/config.yaml` (0600). `KP_API_KEY`, `KP_HUB_URL`,
`KP_CLUSTER`, `KP_WORKSPACE` override it per process, which is how parallel
agents target different tenants without racing on the file.
