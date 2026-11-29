# API Server 与客户端设计（`apiserver` & `cli`）

## `kp-apiserver`

- **动态发现（`apiserver/discovery.go`）**：每 30 秒 TTL 定期并支持未知资源查询时按需刷新 Kubernetes Discovery 与 OpenAPI v3 Schema，自动过滤敏感核心资源、RBAC 与准入相关 API Group。
- **HTTP 路由表（`apiserver/server/server.go`、`apiserver/http_table.go`）**：
  - `/healthz`、`/readyz`、`/version`、`/.well-known/jwks.json`
  - `/v1/overview`、`/v1/namespaces/{namespace}/overview`
  - `/v1/kinds`、`/v1/openapi.json`
  - `/v1/apply`、`/v1/namespaces/{namespace}/apply`
  - `/v1/{collection}`、`/v1/{collection}/{name}`（集群级资源及未受限管理员全量查询）
  - `/v1/namespaces/{namespace}/{collection}[/{name}[:action]]`
  - `/v1/workspaces/{workspace}/...` 三段及以上兼容路径别名，透明映射至对应命名空间处理逻辑
  - `/v1/sts/token`、`/v1/auth/verify`
- **Pod 定位解析（`apiserver/stream.go`、`apiserver/exec.go`）**：支持直接定位 `Pod`，或通过最多 2 跳 `ownerReferences` 溯源结合标准工作负载/Rank 标签定位高层 CRD 背后的目标 Pod。

## `kpctl` 与 MCP（`cli/`）

- **配置与上下文（`cli/ui`）**：支持多上下文 `~/.kubeport/config.yaml`、环境变量 `KP_SERVER`、`KP_API_KEY`、`KP_NAMESPACE`（兼支持 `KP_WORKSPACE`）以及代理/脚本模式 `KP_AGENT=1`。
- **动态 CLI（`cli/cmd`、`cli/schema.go`）**：通过实时 `/v1/kinds` 目录（及离线 `CoreKinds` 兜底）解析资源单复数与短名称，驱动 `get`、`describe`、`delete`、`apply`、`logs`、`exec`、`kinds`、`schema`。
- **MCP 服务端（`cli/mcp`）**：`kpctl mcp serve` 基于 STDIO 提供 9 个通用动态工具：`kp_kinds`、`kp_schema`、`kp_list`、`kp_get`、`kp_apply`、`kp_delete`、`kp_action`、`kp_logs`、`kp_exec`。
