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

## Contract

- Owns `ManagedCluster` — the aggregation plane's only CRD. Everything else the
  hub knows about a cluster is derived: its tunnel session, its health probe, its
  inventory. A second CRD here would mean the hub had started keeping state a
  spoke should own.
- Emits, per request, the identity the spoke authorizes: `Impersonate-User` and
  `Impersonate-Group` derived from the caller's `*identity.Principal`. The hub
  says who is calling and the spoke's RBAC decides what that may do — no verb is
  checked here, or the platform would grow a second, divergent policy.
- Emits enrollment material: a single-use token exchanged for a CSR and a
  CA-signed agent certificate, so adding a cluster needs no shared secret.
- Emits the kind table and the OpenAPI document generated from it. A kind missing
  from the table is invisible to `kpctl schema`, the console and MCP even though
  the spoke serves it, which is why adding a kind is a change here too.
- Holds no per-cluster state past the route pool: drop the session and the next
  request re-derives everything.

## Shape

```
hub.go        Config, Hub, New, Start, dial/dialFor
auth/         caller authentication: bearer token -> *identity.Principal (API key today, OIDC/account login plug in here)
clustermgr/   the route pool: Direct kubeconfig or live tunnel per cluster, invalidation on session drop
aggregator/   cross-cluster SharedInformer cache + per-flavor startable counts
server/       the wire layer: the route table, middleware chain and console host.
              Owns no state and no handler — hub hands it a Routes table built
              in http_table.go. server never imports a handler implementation.
api/          the HTTP contract: structured errors + codes, the response writers,
              and the OpenAPI 3.1 document generated from the kind table
routes.go     cluster/workspace overviews, /whoami, the kind-path adapters
http_table.go the endpoint table as data: one named function per URL, handed
              to server.New. Read this to see the whole API surface at once.
kindapi.go    generic CRUD: serveKind, create, actions-as-merge-patch, fromAPI
apply.go      server-side apply + `clusters/join`, which mints the enrollment token
bootstrap.go  enrollment: single-use token -> CSR -> CA-signed agent certificate
stream.go     pod log resolution and streaming
exec.go       exec/attach attachment
sandboxxfer.go tar-over-exec file transfer for sandbox claims (:upload, :download)
files.go      the volume file relay to the per-tenant kp-fileagent (service proxy)
proxy.go      /k8s/clusters/{cluster}/... with impersonation
remote.go     per-caller scoped dynamic client
cluster.go    kubeconfig secrets, health probes, status writes
heartbeat.go  the hub's poll-driven liveness: answered beats -> ManagedCluster
              status (every third beat), and AgentSilent judged from the
              transport rather than from the timestamp it writes
tunnel.go     the tunnel listener wrapper + the cluster health loop
metering.go   cross-cluster usage rollups
queries.go    the read projections BOTH protocols call (one implementation)
rpc.go        ConnectRPC at /api/v1/rpc, same auth and scope as REST
serve.go      the hub build string and the per-cluster RoundTripper
inventory.go  the cache's lifecycle hooks and its two HTTP endpoints
```

## Two protocols, one implementation

`kpctl` and the console speak REST; agents also get ConnectRPC at
`/api/v1/rpc/...`, defined in `hub/api/proto/kubeport/v1` and generated into
`hub/api/gen` (`buf generate`; the commands are in `hub/api/buf.gen.yaml`).
Services: `ClusterService` (List, Get, Inventory), `WorkspaceService`
(Overview, Quota), `KindService` (List, Get), `MeteringService` (Usage).

This is not a second API. Every RPC method authenticates through `rpcAuth`,
which calls the same `h.authenticate` every REST handler calls, then resolves
its target through the same `resolveScope`, and finally calls the projection in
`queries.go` that the REST handler also calls. **A new query goes in
`queries.go`, never in an RPC method** — otherwise the two protocols begin
answering the same question differently. An unauthenticated RPC call is
rejected before the handler runs (`hub/rpc_test.go` pins this).


## Authentication

`auth.New` **fails closed**: with no `--keys-file` and no explicit
`--allow-anonymous`, building the hub returns an error instead of serving every
caller as an unrestricted anonymous principal. A scoped key cannot see a
cluster it was not granted — listings filter, they do not merely refuse writes.

Two credentials resolve to the same `*identity.Principal`:

| Credential | Where it lives | Lifetime | Who uses it |
| --- | --- | --- | --- |
| API key `kp_sk_…` | the operator's keys file | until rotated | agents, CI, scripts |
| Session `kp_sess_…` | minted by `POST /api/v1/auth/login` or an SSO callback | 12 h (in memory) | people, via the console or `kpctl auth login --user` |

Sessions are in memory on purpose: a stolen hub disk holds no live credential,
and a restart logging everyone out is the right trade for a control plane.
Accounts live in `--accounts-file` as bcrypt hashes; `kpctl account hash`
produces the stanza without the plaintext touching argv or history.

`GET /api/v1/auth/methods` is public and answers `{password, oidc}` so the
console can render a sign-in form before anyone has a credential. It names no
account, provider or policy.

### SSO

`--oidc-issuer` + `--oidc-client-id` + `--external-url` enable authorization
code with PKCE (`hub/auth/oidc.go`, stdlib only). `--external-url` is required
because the finished login redirects back to the console. The provider must
register `<external-url>/api/v1/auth/oidc/callback`.

The ID token is accepted only when its signature verifies against the
provider's JWKS with `RS256`, its `iss` equals the discovered issuer, its `aud`
names this client, and it has not expired. Claims become the same
`*identity.Principal` a password login produces: `user@tenant` from
`preferred_username`/`email`/`sub` plus a `tenant` claim or the email domain,
with optional `groups` and `kubeport.{workspaces,clusters}` scopes. The token
returned to the browser rides in the URL **fragment** (`#/settings?token=…`),
which browsers never send to a server; the console reads it once and rewrites
the URL.


The hub decides *who* the caller is; the spoke's RBAC decides what that
identity may do, via impersonation (`pkg/identity.For`). Do not add workload
authorization here: a second policy would be a second answer.

`GET /api/v1/whoami` returns the `principal` string (`user@tenant`), which is
exactly the impersonated Kubernetes user — `kpctl sshkey add` uses it as the
key owner without asking.

`GET /api/v1/openapi.json` describes the semantic API in OpenAPI 3.1. It is
generated from `pkg/kinds` plus `pkg/schema`, never hand-written, so a kind
added to the table appears in the document with no second edit. The same
catalog backs `kpctl schema` and the MCP tool descriptions — one copy, three
readers.

## Enrollment and the tunnel

An agent installs with one `--bootstrap-token`, generated by `kpctl cluster
join` (`POST /api/v1/clusters/join`). The token is single-use and expires in an
hour; the agent generates its own key and sends only a CSR, so the private key
never crosses the wire. The hub signs with the tunnel client CA and sets the
certificate's DNS SAN to the cluster name — that SAN is what
`certAllowsCluster` pins, so an agent cannot impersonate another cluster.

Enrollment needs `--enroll-ca-key`; without it `POST /api/v1/clusters/enroll`
answers with a hint rather than issuing anything.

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
