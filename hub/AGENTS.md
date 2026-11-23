# hub — REST API gateway & private-deployment console

`kp-hub` serves two complementary scenarios from one binary and one REST-only HTTP
API (`/v1` and `/api/v1`):

1. **Private / on-premises deployments**: hosts the embedded Web console plus
   built-in flat multi-tenancy (`tenants`), three-tier RBAC user management
   (`/v1/users` — Super Admin manages tenants, workspaces, users, and spec
   pricing; Tenant Admin manages users and workspaces in their own tenant), and
   per-spec reference pricing (`/v1/pricing`) for usage statistics (`/v1/metering`).
2. **Headless external API for Layer 3 public-cloud integration** (`--enable-console=false`
   optional): exposes the canonical Google AIP `/v1` OpenAPI 3.1 contract,
   short-lived Ed25519 STS tokens, opaque `externalLabels` pass-through, and
   strictly pricing-free raw physical metering outbox endpoints
   (`/v1/metering/records`, `/v1/workspaces/{ws}/meteringRecords`,
   `/v1/tenants/{tenant}/meteringRecords`).

Both scenarios run in either runtime mode (the CLI `--mode` flag and `charts/kp-hub`
default to `fleet` for backward compatibility, while single-cluster deployments
enable `standalone` via `charts/kp-cluster` `api.enabled=true` or `--mode=standalone`):

- **`--mode=standalone`** (recommended single-cluster stateless API gateway): runs
  directly inside a single compute cluster (`charts/kp-cluster` with
  `api.enabled=true`), talks to the local Kubernetes API server under per-caller
  impersonation, and needs no `ManagedCluster` CRD, no reverse-tunnel server,
  and no external database (uses in-memory store unless `--database-url` is provided).
- **`--mode=fleet`** (optional multi-cluster aggregation extension):
  terminates reverse mTLS tunnels from remote compute clusters, aggregates
  `ManagedCluster` state, runs the Level-Triggered Sync Engine, and exposes one
  semantic HTTP API across all registered clusters.

## Boundary

`hub/` imports `apis/`, `pkg/` and `cli/ui`. It does **not** import `modules/`,
and `modules/` do not import `hub/`. Both directions are enforced by `depguard`
and `test/boundary`.

That is not bookkeeping. The hub has no business logic of its own: a request
becomes an API call in a spoke, and the spoke's controllers decide what
happens. The moment the hub imported `modules/train`, it would start growing a
second opinion about what a TrainJob means.

## Contract

- In `fleet` mode, owns `ManagedCluster` — the aggregation plane's only CRD. In
  `standalone` mode, zero hub CRDs are required: the local cluster is exposed
  directly as a synthetic `Local` cluster and fleet-only routes (`join`,
  `enroll`) return `501 STANDALONE_MODE`.
- Emits, per request, the identity the spoke authorizes: `Impersonate-User` and
  `Impersonate-Group` derived from the caller's `*identity.Principal`. The hub
  says who is calling and the spoke's RBAC decides what that may do — no verb is
  checked here, or the platform would grow a second, divergent policy.
- Emits enrollment material (fleet mode): a single-use token exchanged for a
  CSR and a CA-signed agent certificate, so adding a cluster needs no shared
  secret.
- Emits the kind table and the OpenAPI document generated from it. A kind missing
  from the table is invisible to `kpctl schema`, the console and MCP even though
  the spoke serves it, which is why adding a kind is a change here too.
- Holds no per-cluster state past the route pool: drop the session and the next
  request re-derives everything.

## Shape

```
hub.go        Config, Hub, New, Start, dial/dialFor
standalone.go Mode (fleet|standalone), local cluster synthesis, version probe, 501 guards
auth/         caller authentication: bearer token -> *identity.Principal (API key, OIDC, password login)
clustermgr/   the route pool: Direct kubeconfig or live tunnel per cluster, invalidation on session drop
aggregator/   cross-cluster SharedInformer cache + per-flavor startable counts
store/        single-PostgreSQL persistence store (tenants, users, spec_prices, workspaces, queues, workloads, metering_records, idempotency_keys) + in-memory dev store
sts/          Ed25519 (EdDSA) data-plane STS JWT issuer/verifier and RFC 8037 OKP JWKS
sync/         Level-Triggered Sync Engine (fleet mode): reconciles desired Hub store state to spokes and prunes terminal CRDs after archival
server/       the wire layer: REST-only route table (/v1, /api/v1, /.well-known/jwks.json), middleware chain, and console host (optional via DisableConsole).
              Owns no state and no handler — hub hands it a Routes table built in http_table.go.
api/          the HTTP contract: structured errors + codes, response writers, and OpenAPI 3.1 generated from the kind table
v1.go         canonical Google AIP /v1 REST handlers, /.well-known/jwks.json, POST /v1/sts/token, and 24h Idempotency-Key middleware
tenants.go    flat tenant CRUD + :suspend/:resume + tenant-scoped meteringRecords (standalone CRD & fleet store)
users.go      Super Admin & Tenant Admin user CRUD + :enable/:disable/:resetPassword + live auth.Store AccountLookup bridge
pricing.go    Super Admin per-spec reference pricing CRUD (/v1/pricing) + specificity matcher & big.Rat decimal multiplication
routes.go     cluster/workspace overviews, /whoami, the kind-path adapters
http_table.go the endpoint table as data: one named function per URL, handed to server.New
kindapi.go    generic CRUD: serveKind, create, actions-as-merge-patch, fromAPI
apply.go      server-side apply (with Tenant Admin scoping) + `clusters/join` (platform admin only)
bootstrap.go  enrollment: single-use token -> CSR -> CA-signed agent certificate
stream.go     pod log resolution and streaming
exec.go       exec/attach attachment
sandboxxfer.go tar-over-exec file transfer for sandbox claims (:upload, :download)
files.go      the volume file relay to the per-tenant kp-fileagent (service proxy)
remote.go     per-caller scoped dynamic client
cluster.go    kubeconfig secrets, health probes, status writes
heartbeat.go  the hub's poll-driven liveness: answered beats -> ManagedCluster status
tunnel.go     the tunnel listener wrapper + the cluster health loop
metering.go   exact-decimal (math/big.Rat) cross-cluster usage & per-spec cost statistics + pricing-free raw meteringRecords outbox
queries.go    shared read projections called by /v1 and /api/v1 REST handlers
serve.go      the hub build string and the per-cluster RoundTripper
inventory.go  the cache's lifecycle hooks and its two HTTP endpoints
```

## REST-only external gateway

External callers (`kpctl`, console, third-party SaaS platforms, CI) integrate
exclusively with `kp-hub` over HTTP/JSON REST (`/v1/...` canonical Google AIP
REST API and `/api/v1/...` console/CLI compatibility routes).

- **No ConnectRPC / gRPC / Protobuf**: external RPC protocols are intentionally
  absent so there is only one wire contract to maintain and document.
- **No external Kubernetes API passthrough**: `/k8s/clusters/*` and
  `kpctl auth kubeconfig` are intentionally absent; spoke Kubernetes API servers
  and operators are internal execution planes only.
- **Data-plane STS direct access**: `POST /v1/sts/token` mints short-lived
  Ed25519 JWTs strictly bounded to the caller's authorized cluster/workspace;
  spoke gateways verify them offline against `GET /.well-known/jwks.json`.
- **Single read projection**: shared queries live in `queries.go` so `/v1` and
  `/api/v1` never answer the same question differently.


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
