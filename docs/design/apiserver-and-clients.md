# API Server & Client Design (`apiserver` & `cli`)

## `kp-apiserver`

- **Discovery (`apiserver/discovery.go`)**: Refreshes non-secret, non-RBAC CRD metadata from Kubernetes Discovery + OpenAPI v3 schemas on a 30s TTL and on-demand upon unknown resource lookups.
- **Routing (`apiserver/server/server.go`, `apiserver/http_table.go`)**:
  - `/healthz`, `/readyz`, `/version`, `/.well-known/jwks.json`
  - `/v1/overview`, `/v1/namespaces/{namespace}/overview`
  - `/v1/kinds`, `/v1/openapi.json`
  - `/v1/apply`, `/v1/namespaces/{namespace}/apply`
  - `/v1/{collection}`, `/v1/{collection}/{name}` (for cluster-scoped and cluster-wide admin reads)
  - `/v1/namespaces/{namespace}/{collection}[/{name}[:action]]`
  - `/v1/workspaces/{workspace}/...` 3+-segment compatibility aliases mapped to the namespace handlers
  - `/v1/sts/token`, `/v1/auth/verify`
- **Pod Resolution (`apiserver/stream.go`, `apiserver/exec.go`)**: Resolves pods either directly (`Pod`) or via 2-hop `ownerReferences` traversal + standard workload/rank labels.

## `kpctl` & MCP (`cli/`)

- **Configuration (`cli/ui`)**: Supports multi-context `~/.kubeport/config.yaml`, `KP_SERVER`, `KP_API_KEY`, `KP_NAMESPACE` (and `KP_WORKSPACE`), and `KP_AGENT=1`.
- **Dynamic CLI (`cli/cmd`, `cli/schema.go`)**: Resolves singular/plural/short names against live `/v1/kinds` (`CoreKinds` offline fallback) for `get`, `describe`, `delete`, `apply`, `logs`, `exec`, `kinds`, and `schema`.
- **MCP (`cli/mcp`)**: `kpctl mcp serve` serves 9 dynamic tools: `kp_kinds`, `kp_schema`, `kp_list`, `kp_get`, `kp_apply`, `kp_delete`, `kp_action`, `kp_logs`, `kp_exec`.
