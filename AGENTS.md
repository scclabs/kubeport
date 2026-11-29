# kubeport — agent guide

kubeport is the stateless single-cluster REST API server (`kp-apiserver`), embedded zero-build OpenAPI 3.1 Inspector, and CLI/MCP client (`kpctl`) for cloud-native Kubernetes & AI compute clusters. It discovers core Kubernetes resources (`Namespace`, `Pod`, `Service`, `PersistentVolumeClaim`, read-only `Event`) and non-secret/non-RBAC CRDs dynamically at runtime via Kubernetes Discovery & OpenAPI v3 without bundling or importing cluster operators.

Standalone operator subprojects ([`workspace`](https://github.com/wutz/workspace), [`devpilot`](https://github.com/wutz/devpilot), [`sshgateway`](https://github.com/wutz/sshgateway), [`fileserver`](https://github.com/wutz/fileserver), [`kubemeter`](https://github.com/wutz/kubemeter), [`trainpilot`](https://github.com/wutz/trainpilot), [`imagebuild`](https://github.com/wutz/imagebuild), [`modeldock`](https://github.com/wutz/modeldock), [`inferpilot`](https://github.com/wutz/inferpilot), [`volumetrash`](https://github.com/wutz/volumetrash)) live in their own repositories with independent `*.wutz.dev/v1alpha1` APIs; multi-cluster federation and commercial billing/IAM live in [`scclabs/kubeport-cloud`](https://github.com/scclabs/kubeport-cloud). See [`docs/architecture/ecosystem.md`](./docs/architecture/ecosystem.md) for the complete subproject & OSS catalog.

Module path `github.com/scclabs/kubeport` (Go 1.26).

## Architectural boundaries

`test/boundary` and `depguard` (`make lint`) enforce strict layering:

- `pkg/` — stateless libraries (`wellknown`, `identity`, `kinds`, `schema`, `version`). May NOT import `apiserver/` or `cli/`.
- `apiserver/` — stateless single-cluster REST API server, dynamic CRD/OpenAPI v3 discovery, fail-closed namespace/workspace authz, Ed25519 STS, Server-Side Apply, Pod logs/exec, and embedded Inspector (`/` & `/docs`). May NOT import `cli/` or `sigs.k8s.io/controller-runtime`.
- `cli/` — `kpctl` CLI and `kpctl mcp serve` STDIO MCP server (`ui`, `apiclient`, `cmd`, `mcp`).
- `cmd/` — thin binary entrypoints (`kp-apiserver`, `kpctl`) linking `pkg/version.{Version,Commit,BuildDate}`.
- `charts/kp-cluster/` — Helm chart deploying `kp-apiserver` with configurable `api.rbac.allowedAPIGroups` (never `secrets` or `rbac.authorization.k8s.io`).

## Layout

```
pkg/               stateless libraries (wellknown, identity, kinds, schema, version)
apiserver/         kp-apiserver REST server, dynamic discovery, STS, auth, inspector
  api/             HTTP response helpers + dynamic OpenAPI 3.1 builder
  auth/            fail-closed bearer API key & trusted JWKS JWT verifier
  sts/             Ed25519 STS JWT minter & JWKS publisher
  server/          chi HTTP router, middleware, embedded inspector.html
cli/               kpctl CLI + MCP server
  ui/              flags, ~/.kubeport/config.yaml contexts, table/json/yaml renderers
  apiclient/       HTTP/streaming REST client (X-Kubeport-Namespace + X-Kubeport-Workspace)
  cmd/             Cobra subcommands (auth, config, cluster, get, describe, delete, apply, logs, exec, version)
  mcp/             STDIO JSON-RPC MCP server (kp_kinds, kp_schema, kp_list, kp_get, kp_apply, kp_delete, kp_action, kp_logs, kp_exec)
cmd/               kp-apiserver & kpctl main entrypoints
charts/kp-cluster/ Helm chart for kp-apiserver
test/boundary/     architectural & linker version-stamp tests
```

## Daily verification loop

```bash
make fmt        # gofmt across repository
make vet        # go vet ./...
make verify     # enforce gofmt clean + go vet
make build      # build bin/kpctl & bin/kp-apiserver
make test       # unit + boundary tests
make lint       # golangci-lint (includes depguard)
helm lint charts/kp-cluster && helm template kp charts/kp-cluster >/dev/null
```

## Conventions

- **Namespace-canonical REST routes**: Canonical routes use `/v1/namespaces/{namespace}/{collection}`, with 3+-segment `/v1/workspaces/{workspace}/*` aliases mapped to the namespace handler, and fail-closed `identity.Principal.AllowsNamespace(ns)` authorization.
- **No Secret or RBAC exposure**: Dynamic discovery explicitly skips core `secrets`, `nodes`, RBAC (`rbac.authorization.k8s.io`), admission webhooks, and certificate APIs; ClusterRole rules in `charts/kp-cluster` must never include `secrets` or `rbac.authorization.k8s.io`.
- **Raw Pod protection**: Direct Pod create/patch/apply mutations are rejected (`403`) unless `--allow-raw-pods=true` (chart `api.allowRawPods: true`). Delete, `:logs`, and `:exec` remain available for debugging.
- **Machine mode (`KP_AGENT=1`)**: `kpctl` suppresses prompts/color, defaults `-o json`, and prints structured errors `{"code","message","hint","retryable"}`.
