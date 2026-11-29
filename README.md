# KubePort (`kp-apiserver` & `kpctl`)

**KubePort** is a lightweight, zero-database, stateless Kubernetes REST API gateway (`kp-apiserver`), embedded OpenAPI 3.1 Inspector (`/` & `/docs`), and AI-friendly CLI / MCP server (`kpctl`).

Rather than hardcoding or vendoring cluster operators, `kp-apiserver` **dynamically discovers** installed CRDs and OpenAPI v3 schemas from `kube-apiserver`, pairs them with essential core resources (`Namespace`, `Pod`, `Service`, `PersistentVolumeClaim`, read-only `Event`), enforces fail-closed namespace/workspace authorization and raw-Pod protections, and exposes a clean `/v1/namespaces/{namespace}/{collection}` REST contract.

## Architecture Overview

- **`kp-apiserver` (`cmd/kp-apiserver`, `apiserver/`)**:
  - Uses `k8s.io/client-go` (`discovery`, `dynamic`, `openapi`, `typed`) — zero `controller-runtime` or operator dependencies.
  - Dynamically discovers CRDs and OpenAPI v3 schemas (30s TTL + refresh on unknown kind/collection), automatically skipping sensitive core resources (`Secret`, `Node`, etc.) and security groups (`rbac.authorization.k8s.io`, `admissionregistration.k8s.io`, etc.).
  - Enforces `--allow-raw-pods=false` by default (preventing direct Pod creation/mutation while allowing Delete, `:logs`, and `:exec`).
  - Supports static API keys (`--keys-file`), Trusted JWKS Bearer JWTs (`--trusted-jwks-url`, `--trusted-jwt-issuer`), Ed25519 STS token minting (`POST /v1/sts/token` + `/.well-known/jwks.json`), and `/v1/auth/verify` edge forward-auth.
- **`kpctl` (`cmd/kpctl`, `cli/`)**:
  - Universal resource commands (`get`, `describe`, `delete`, `apply`, `logs`, `exec`, `kinds`, `schema`) driven dynamically by `/v1/kinds` and `/v1/openapi.json`.
  - First-class `-n`/`--namespace` targeting (`KP_NAMESPACE`), retaining `--workspace` / `KP_WORKSPACE` compatibility aliases.
  - Built-in STDIO MCP Server (`kpctl mcp serve`) exposing `kp_kinds`, `kp_schema`, `kp_list`, `kp_get`, `kp_apply`, `kp_delete`, `kp_action`, `kp_logs`, and `kp_exec`.
- **Decoupled Operator Ecosystem**:
  - Standalone operators (`workspace`, `devpilot`, `sshgateway`, `fileserver`, `kubemeter`, `trainpilot`, `imagebuild`, `modeldock`, `inferpilot`, `volumetrash`) live in separate repositories and expose standard `*.wutz.dev/v1alpha1` CRDs discovered automatically by `kp-apiserver`.
  - Multi-cluster federation and commercial IAM/billing live in `scclabs/kubeport-cloud`.

## Quick Start

```bash
# Verify, build kpctl & kp-apiserver, run unit/boundary tests, and lint
make verify build test lint

# Render and validate the Helm chart
helm lint charts/kp-cluster
helm template kp charts/kp-cluster >/dev/null
```

Deploy `kp-apiserver` via Helm:

```bash
helm install kp charts/kp-cluster -n kubeport-system --create-namespace \
  --set api.clusterName=local \
  --set api.keysSecret=kp-api-keys
```

Drive the cluster with `kpctl`:

```bash
kpctl auth login --server https://api.example.com --api-key kp_sk_...
kpctl kinds
kpctl schema DevBox
kpctl apply -f devbox.yaml -n team-a --wait
kpctl get pods -n team-a
kpctl logs devbox/my-box -n team-a --tail 100
kpctl exec pod/worker-0 -n team-a -- nvidia-smi
```

## Documentation

- [Documentation Index](./docs/README.md)
- [Architecture Overview](./docs/architecture/overview.md)
- [Security & Admission](./docs/architecture/security-and-admission.md)
- [API Integration Reference](./docs/deployment/api-integration-reference.md)
- [Agent Development Guide](./AGENTS.md)
