# apiserver — stateless single-cluster REST API server & inspector host

`kp-apiserver` is a stateless single-cluster REST API server deployed inside a
Kubernetes cluster (`charts/kp-cluster`) with zero external database, zero
embedded operators, and zero compile-time CRD dependencies:

1. **Dynamic CRD & OpenAPI v3 Discovery**: Discovers built-in core resources
   (`Namespace`, `Pod`, `Service`, `PersistentVolumeClaim`, read-only `Event`)
   and installed non-secret/non-RBAC CRDs with a 30s TTL + refresh-on-miss
   cache, synthesizing `/v1/kinds` and `/v1/openapi.json` dynamically.
2. **Fail-Closed AuthN + Namespace AuthZ**: Authenticates callers with static API
   keys (`--keys-file`), Trusted JWKS Bearer JWTs (`--trusted-jwks-url` /
   `--trusted-jwt-issuer`), or explicit `--allow-anonymous`. Restricts callers to
   `identity.Principal.AllowedNamespaces()` (and verifies namespace existence).
3. **Embedded Zero-Build Inspector**: Serves a single-file Cluster & OpenAPI 3.1
   Inspector at `/` and `/docs` (disable with `--enable-console=false`).

## Boundaries

`apiserver/` imports `pkg/` only (`apiserver/` must never import `cli/` or
`sigs.k8s.io/controller-runtime`), enforced by `depguard` and `test/boundary`.

## Key Files

```
apiserver.go         Server wiring, dynamic client/discovery setup, graceful shutdown
discovery.go         30s-TTL + refresh-on-miss CRD & OpenAPI v3 catalog builder
namespace_scope.go   Fail-closed Principal namespace authorization & existence checks
kindapi.go           Dynamic CRUD, label selectors, :suspend / :unsuspend / :scale actions
apply.go             Multi-document YAML/JSON Server-Side Apply (with --allow-raw-pods guard)
stream.go            Pod log streaming (generic 2-hop ownerReferences + label Pod lookup)
exec.go              Non-interactive container exec (:exec)
authverify.go        GET|POST /v1/auth/verify edge forward-auth endpoint
v1.go                /v1/sts/token, /.well-known/jwks.json, Idempotency-Key cache
http_table.go        Route table builder passed to server/
queries.go           Cluster and namespace overview projections
api/                 Response envelopes, error mapping, dynamic OpenAPI 3.1 generator
auth/                Bearer API key & Trusted JWKS JWT verification
sts/                 Ed25519 STS JWT issuer/verifier and JWKS endpoint
server/              chi router, middleware, embedded inspector.html
```
