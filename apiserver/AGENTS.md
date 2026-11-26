# apiserver — stateless single-cluster REST API server & inspector host

`kp-apiserver` serves two complementary scenarios from one stateless
single-cluster binary and one REST-only HTTP API (`/v1` and `/api/v1`),
deployed directly inside a compute cluster (`charts/kp-cluster` with
`api.enabled=true`) with zero external databases, zero API-server CRDs, and
zero reverse tunnels:

1. **Standalone single-cluster engineering & private deployments**: hosts an
   embedded zero-build Cluster & OpenAPI 3.1 Inspector at `/` and `/docs`
   (disable with `--enable-console=false`), unified `Workspace` isolation,
   static API keys / accounts / OIDC, and raw physical metering.
2. **Managed compute plane behind `kubeport-cloud`**: validates short-lived
   delegated Bearer JWTs via `--trusted-jwks-url` / `--trusted-jwt-issuer`,
   issues short-lived Ed25519 STS tokens, passes opaque `externalLabels`
   through, and exposes cursor-paginated physical usage outbox endpoints
   (`/v1/metering/records`, `/v1/workspaces/{ws}/meteringRecords`). Users,
   wallets, pricing rules, paid pool orders, and multi-cluster fan-out live
   in `./kubeport-cloud/`.

## Boundary

`apiserver/` imports `apis/`, `pkg/` and `cli/ui`. It does **not** import
`modules/`, and `modules/` do not import `apiserver/`. Both directions are
enforced by `depguard` and `test/boundary`.

That is not bookkeeping. The API server has no business logic of its own: a
request becomes an API call on the local Kubernetes API server, and the
cluster's controllers decide what happens. The moment `apiserver/` imported
`modules/train`, it would start growing a second opinion about what a TrainJob
means.

## Contract

- Zero API-server-owned CRDs: the local cluster is exposed directly (named by
  `--cluster-name`, default `"local"`).
- Emits, per request, the identity Kubernetes authorizes: `Impersonate-User` and
  `Impersonate-Group` derived from the caller's `*identity.Principal`. The API
  server says who is calling and the cluster's RBAC decides what that may do —
  no verb is checked here, or the platform would grow a second, divergent policy.
- Emits the kind table and the OpenAPI document generated from it. A kind missing
  from the table is invisible to `kpctl schema`, the console and MCP even though
  the cluster serves it, which is why adding a kind is a change here too.
- Zero external DB: holds an in-memory inventory informer cache (`inventory`),
  in-memory login sessions (plus optional stateless HMAC-signed session tokens when
  `--sts-signing-key` / `STSSigningKey` is set), and a 24-hour in-memory idempotency cache
  (`idempotency.go`).

## Shape

```
apiserver.go      Config, Server, New, Start, local cluster synthesis, version probe
idempotency.go    24h in-memory Idempotency-Key cache for POST /v1/*
auth/             caller authentication: bearer token -> *identity.Principal (API key, OIDC, password login, Trusted JWKS JWT)
inventory/        SharedInformer cache for InstanceType + ResourcePool -> per-flavor startable counts
sts/              Ed25519 (EdDSA) data-plane STS JWT issuer/verifier and RFC 8037 OKP JWKS
server/           the wire layer: REST-only route table (/v1, /api/v1, /.well-known/jwks.json), middleware chain, and embedded Cluster/OpenAPI Inspector (/, /docs).
                  Owns no state and no handler — apiserver hands it a Routes table built in http_table.go.
api/              the HTTP contract: structured errors + codes, response writers, and OpenAPI 3.1 generated from the kind table
v1.go             canonical Google AIP /v1 REST handlers, /.well-known/jwks.json, POST /v1/sts/token (& /v1/iam:mintScopedToken), and Idempotency-Key middleware
authmethods.go    public GET /v1/auth/methods handler
authverify.go     GET|POST /v1/auth/verify edge forward-auth check for GatewayRoute AuthModeWorkspaceMember
login.go          password login / logout / OIDC start & callback handlers
devbox_commit.go  POST /v1/workspaces/{ws}/devboxes/{name}:commitImage (and :commit) -> ImageBuild CR
routes.go         cluster/workspace overviews, /whoami, the kind-path adapters
http_table.go     the endpoint table as data: one named function per URL, handed to server.New
httpapi.go        handler adapters wired into http_table.go
kindapi.go        generic CRUD: serveKind, create, actions-as-merge-patch, fromAPI, enforceSSHKeyOwner
apply.go          server-side apply (strips status/server metadata; Platform Admin for create & ResourcePool, sanitized workspace admin updates)
stream.go         pod log resolution and streaming
exec.go           exec into a sandbox claim, or into one TrainJob rank resolved by job+rank labels
stackdump.go      :dumpStacks -- concurrent per-rank stack sampling across a TrainJob's workers, grouped by stack
sandboxxfer.go    tar-over-exec file transfer for sandbox claims (:upload, :download)
files.go          the volume file relay to the per-workspace kp-fileagent (service proxy)
remote.go         per-caller scoped dynamic client over local rest.Config
metering.go       exact-decimal (math/big.Rat) physical usage aggregations + raw meteringRecords outbox
queries.go        shared read projections called by /v1 and /api/v1 REST handlers
serve.go          the build string
inventory.go      the cache's lifecycle hooks and its two HTTP endpoints
```

## REST-only external gateway

External callers (`kpctl`, console, third-party SaaS platforms, CI) integrate
exclusively with `kp-apiserver` over HTTP/JSON REST (`/v1/...` canonical Google
AIP REST API and `/api/v1/...` console/CLI compatibility routes).

- **No ConnectRPC / gRPC / Protobuf**: external RPC protocols are intentionally
  absent so there is only one wire contract to maintain and document.
- **No external Kubernetes API passthrough**: `/k8s/clusters/*` and
  `kpctl auth kubeconfig` are intentionally absent; the Kubernetes API server
  and operators are internal execution planes only.
- **Data-plane STS direct access**: `POST /v1/sts/token` mints short-lived
  Ed25519 JWTs strictly bounded to the caller's authorized cluster/workspace;
  edge gateways verify them offline against `GET /.well-known/jwks.json`.
- **Single read projection**: shared queries live in `queries.go` so `/v1` and
  `/api/v1` never answer the same question differently.

## Authentication

`auth.New` **fails closed**: with no `--keys-file` and no explicit
`--allow-anonymous`, building the API server returns an error instead of
serving every caller as an unrestricted anonymous principal.

Two credentials resolve to the same `*identity.Principal`:

| Credential | Where it lives | Lifetime | Who uses it |
| --- | --- | --- | --- |
| API key `kp_sk_…` | the operator's keys file | until rotated | agents, CI, scripts |
| Session `kp_sess_…` | minted by `POST /v1/auth/login` (or `/api/v1/auth/login`) or an SSO callback | 12 h (in-memory, or stateless signed when `STSSigningKey` is set) | people, via the console or `kpctl auth login --user` |

In-memory sessions ensure a stolen disk holds no live credential; when `STSSigningKey` is
configured, signed session tokens also remain verifiable across API server restarts.
Accounts live in `--accounts-file` as bcrypt hashes; `kpctl account hash`
produces the stanza without the plaintext touching argv or history.

`GET /v1/auth/methods` (`/api/v1/auth/methods`) is public and answers `{password, oidc}` so
the console can render a sign-in form before anyone has a credential. `GET|POST /v1/auth/verify`
(`/api/v1/auth/verify`) checks bearer tokens and optional `workspace` membership for edge
GatewayRoute forward-auth.

### SSO

`--oidc-issuer` + `--oidc-client-id` + `--external-url` enable authorization
code with PKCE (`apiserver/auth/oidc.go`, stdlib only). `--external-url` is required
because the finished login redirects back to the console. The provider must
register `<external-url>/v1/auth/oidc/callback` (or `/api/v1/auth/oidc/callback`).

`GET /v1/whoami` (`/api/v1/whoami`) returns the `principal` string (`user@domain`), which is
exactly the impersonated Kubernetes user — `kpctl sshkey add` uses it as the
key owner without asking.

`GET /v1/openapi.json` (`/api/v1/openapi.json`) describes the semantic API in OpenAPI 3.1.
It is generated from `pkg/kinds` plus `pkg/schema`, never hand-written, so a kind
added to the table appears in the document with no second edit. The same
catalog backs `kpctl schema` and the MCP tool descriptions — one copy, three
readers.

## Inventory cache

`inventory` holds the two *inventory* kinds (`InstanceType`,
`ResourcePool`) for the local cluster, so `/v1/inventory` (`/api/v1/inventory`) and
`kpctl cluster capacity` answer "what can start right now" from memory.

Rules that keep it correct:

- **Per-kind informer.** Subscribing two kinds means two informers, each with
  its own store.
- **Base identity.** Informers authenticate as the API server's base config,
  never an impersonated caller.
- **Cold is not zero.** An unsynced cluster reports `synced: false`; a caller
  must not read a `0` before the first list as "no capacity".
- **apiserver may not import `modules/`.** So the cache reads objects as
  `unstructured`.

Workload listings (jobs, services, sandboxes) deliberately stay on the live
path: a stale pod count is worse than a slow one.

## Identity

1. The caller presents `Authorization: Bearer kp_sk_...`.
2. `pkg/identity` hashes it and compares in constant time (SHA-256).
3. The principal is checked against the cluster and workspace it named.
4. Every upstream request is sent with `Impersonate-User` (`wellKnownUID`:
   `p.User` verbatim when it already contains `@`, otherwise `<user>@<keyID>`
   or `<user>@<workspace>`) and `Impersonate-Group: kubeport:relay,
   kp:workspace:<ws>` (plus `kp:platform-admin` only for platform admins).

The local API server then authorizes that identity against its own RBAC. Never
add a code path that calls Kubernetes without an impersonated client for a user
request. `s.scope(...)` exists so that is the only easy way to build one.

## Adding an endpoint

The API server has one handler per *shape*, not per kind. To make a new CRD reachable:

1. Add it to `pkg/kinds/kinds.go` — name, kind, group, plural, scope, aliases.
2. Register its spec struct and kind metadata in `pkg/schema/schema.go` so
   `/v1/openapi.json`, `kpctl schema`, and MCP expose its schema.
3. All `/{kind}`, `/{kind}/{name}`, `/{kind}/{name}:{action}`, and
   `/{kind}/{name}:logs` routes then resolve from the table automatically.

## Errors

Every failure is `{"code","message","hint","retryable"}` with a stable code.
Codes `kpctl` and agents branch on (`apiserver/api/api.go`): `UNAUTHENTICATED`,
`FORBIDDEN`, `NOT_FOUND`, `ALREADY_EXISTS`, `CONFLICT`, `IDEMPOTENCY_CONFLICT`,
`BAD_REQUEST`, `INVALID`, `METHOD_NOT_ALLOWED`, `CLUSTER_REQUIRED`, `NO_CLUSTER`,
`CLUSTER_BUSY`, `CLUSTER_ERROR`.

## Testing

`go test ./apiserver/...` for unit tests. The API server is tested through its
HTTP surface with fake dynamic clients, because the interesting behavior is
routing, impersonation, idempotency, and projection, not reconciliation.

### Local hot-reload development

Two-layer live reload keeps both Go handlers and the embedded Inspector UI fast to iterate on:

1. **Full Go + UI hot reload (`make dev-apiserver`)**:
   - Uses [`.air.apiserver.toml`](../.air.apiserver.toml) to watch Go source under `cmd/kp-apiserver`, `apiserver`, `apis`, `pkg`, and `cli/ui` (rebuilding `./bin/air/kp-apiserver` and gracefully restarting on save).
   - Passes `KP_APISERVER_INSPECTOR_FILE=apiserver/server/inspector.html` so edits to `inspector.html` take effect immediately on reload without waiting for a Go recompile or dropping in-memory state.
   - Enables `/__dev/inspector-meta` so open `/` or `/docs` browser tabs auto-refresh when either `inspector.html` changes or the `air` process restarts.
   - Override flags via `DEV_APISERVER_ARGS`, for example:
     `make dev-apiserver DEV_APISERVER_ARGS="--keys-file=./keys.yaml --debug --listen-addr=127.0.0.1:8080"`
2. **UI-only zero-restart reload**:
   - Run `go run ./cmd/kp-apiserver --inspector-file=apiserver/server/inspector.html ...` to serve and live-reload `inspector.html` directly from disk.
