# hub — multi-cluster aggregation plane

`kp-hub` is the global plane: it terminates the reverse tunnel from every
compute cluster, aggregates `ManagedCluster` state, exposes one semantic HTTP
API over all of them, and hosts the web console.

## Boundary

`hub/` imports `apis/`, `pkg/` and `cli/ui`. It does **not** import `modules/`,
and `modules/` do not import `hub/`. Both directions are enforced by `depguard`
and `test/boundary`.

That is not bookkeeping. The hub has no business logic of its own: a request
becomes an API call in a spoke, and the spoke's controllers decide what
happens. The moment the hub imported `modules/train`, it would start growing a
second opinion about what a TrainJob means.

## Shape

```
hub.go       Config, Hub, New, authenticate, Start, dial/dialFor, config builders
routes.go    the route table + cluster/workspace overviews
api.go       generic CRUD: serveKind, create, actions-as-merge-patch, errors
apply.go     server-side apply + `clusters/join`
stream.go    pod log resolution and streaming
proxy.go     /k8s/clusters/{cluster}/... with impersonation
remote.go    per-caller scoped dynamic client
cluster.go   kubeconfig secrets, health probes, status writes
tunnel.go    session table (attach / watch / hasTunnel)
serve.go     console hosting, access log, transports
aggregator/  cross-cluster SharedInformer cache + per-flavor startable counts
inventory.go the cache's lifecycle hooks and its two HTTP endpoints
```

## Inventory cache

`aggregator` holds the two *inventory* kinds (`InstanceType`,
`ResourcePool`) for every reachable cluster, so `/api/v1/inventory` and
`kpctl cluster capacity` answer "where can this start" from memory instead of
fanning out to N API servers per poll.

Rules that keep it correct:

- **Per-kind informer.** A client-go informer is bound to one resource and its
  store only holds that resource. Subscribing two kinds means two informers,
  each with its own store — sharing one silently returns the wrong kind.
- **Generation, not reuse.** `Subscribe` is called whenever a cluster's route
  changes (tunnel attached, direct config rebuilt) with a bumped generation. The
  old informers are cancelled first: their reflector would otherwise retry
  forever against a dead tunnel.
- **Base identity.** Informers authenticate as the hub's base config, never an
  impersonated caller — an informer tied to one key would die when it rotated.
- **Cold is not zero.** An unsynced cluster reports `synced: false`; a caller
  must not read a `0` before the first list as "no capacity".
- **Hub may not import `modules/`.** So the cache reads objects as
  `unstructured`, and the hub never learns what a `ResourcePool` means beyond
  the two fields it divides.

Workload listings (jobs, services, sandboxes) deliberately stay on the live
path: a stale pod count is worse than a slow one.

## Two connection modes

| Mode | How the hub reaches the spoke | Credential |
| --- | --- | --- |
| `Tunnel` | yamux session over the mTLS listener on `--tunnel-addr`; one stream per HTTP exchange | agent client certificate, pinned to the cluster name |
| `Direct` | the kubeconfig in `spec.kubeConfigSecretRef`, in the hub namespace | that kubeconfig's own identity |

Direct mode has **no in-cluster fallback** on purpose. Falling back to the hub's
ServiceAccount would grant the hub its own rights at every spoke, which is
exactly what impersonation exists to prevent.

## Identity

1. The caller presents `Authorization: Bearer kp_sk_...`.
2. `pkg/identity` hashes it and compares in constant time (SHA-256, no bcrypt:
   the keys are 256-bit random, so the hash is not the weak link).
3. The principal is checked against the cluster and workspace it named.
4. Every upstream request is sent with `Impersonate-User:
   <user>@<keyID>#<workspace>` and `Impersonate-Group: kubeport:relay,
   kp:workspace:<ws>`.

The spoke's API server then authorizes that identity against its own RBAC. The
hub cannot widen a caller's rights, and a stolen hub database does not contain
anything usable at a spoke beyond the hashes it already needs.

Never add a code path that calls a spoke without an impersonated client for a
user request. `h.scope(...)` exists so that is the only easy way to build one.

## Adding an endpoint

The hub has one handler per *shape*, not per kind. To make a new CRD reachable:

1. Add it to `pkg/kinds/kinds.go` — name, kind, group, plural, scope, aliases.
2. That is all: `/{kind}`, `/{kind}/{name}`, `/{kind}/{name}:{action}` and
   `/{kind}/{name}/logs` all resolve from the table.

Only add a bespoke route when the operation is not a CRUD verb on one object
(overview, join, apply, log streaming). New *actions* go in
`actionPatch` in `api.go`, and they must be spec/status patches — the hub never
mutates derived resources (pods, services) directly.

## Errors

Every failure is `{"code","message","hint","retryable"}` with a stable code.
Codes kpctl and agents branch on: `UNAUTHENTICATED`, `FORBIDDEN`,
`CLUSTER_REQUIRED`, `NO_CLUSTER`, `NOT_FOUND`, `ALREADY_EXISTS`, `CONFLICT`,
`CLUSTER_UNAVAILABLE`, `CLUSTER_BUSY`. `hint` is written for a model reading
it: name the next command, not the internal cause alone.

## Testing

`go test ./hub/...` for unit tests; the tunnel has an end-to-end test in
`pkg/tunnel`. There is no envtest here — the hub is tested through its HTTP
surface with a fake `client.Client`, because the interesting behavior is
routing and identity, not reconciliation.
