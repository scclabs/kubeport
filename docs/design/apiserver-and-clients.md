# API Server 与客户端设计（`apiserver` & `cli`）

## `kp-apiserver`

- **纯函数领域编排与视图投影（`pkg/domain/{v1,compiler}`）**：零 IO 无外部依赖包，将 `DevBoxCreateRequest`、`InferenceCreateRequest`、`TrainTaskCreateRequest` 等高阶意图编译为标准化 Kubernetes 对象，并反向投影为强类型 `*View`。
- **SharedInformer 缓存与能力探针（`apiserver/cache`）**：实时维护核心与领域 GVR 缓存（带 `ListFresh`/`GetFresh` 一致性穿透读），生成 `GET /v1/capabilities` 与 `workspace-platform` 默认配置；缺失可选算子时按契约降级或返回 `501 CAPABILITY_DISABLED`。
- **分权 SSA 与幂等执行器（`apiserver/ssa`）**：不同关注面（核心配置、算力展开、SSH 投影、生命周期挂起/缩容）分别以独立 `fieldManager` 执行 Server-Side Apply；`Idempotency-Key`（SHA-256 + 时间戳）直接持久化于主资源 annotation，多副本天然一致（冲突返回 `409 IDEMPOTENCY_CONFLICT`）。
- **Lease 自愈协调器（`apiserver/reconciler`）**：多副本通过 `coordination.k8s.io/v1` `Lease` 选主后周期修复跨资源投影（如清理被软删 PVC 的 `FileServer/default` 挂载清单）。
- **N 跳工作负载拓扑解析（`apiserver/cache/ownergraph.go`）**：沿 `ownerReferences` 任意深度向下溯源（覆盖 `TrainTask -> TrainJob -> JobSet -> Job -> Pod`、`InferenceService -> LWS/Deployment -> ReplicaSet -> Pod`），结合 Rank / Replica / Role 标签精准定位目标 Pod，驱动 `:logs`、`:exec` 与 `:diagnose`。
- **动态 CRD / OpenAPI 3.1 与管理员 `/v1/raw/...`（`apiserver/{discovery,raw,api}`）**：30 秒 TTL 结合按需刷新发现非 Secret/非 RBAC CRD 与 OpenAPI v3 Schema，在 `/v1/openapi.json` 分组输出 `Domain API` 与 `Raw (Admin)`；`/v1/raw/...` 仅对 `Principal.IsClusterAdmin()` 开放（租户返回 `403 FORBIDDEN_RAW_ACCESS`）。
- **HTTP 路由骨架（`apiserver/server/server.go`、`apiserver/http_table.go`）**：
  - `/healthz`、`/readyz`、`/.well-known/jwks.json`、`/v1/version`、`/v1/capabilities`、`/v1/whoami`、`/v1/kinds`、`/v1/openapi.json`
  - `/v1/workspaces[/{name}]`、`/v1/instancetypes[/{name}]`
  - `/v1/namespaces/{namespace}/{ssh-keys|volumes|devboxes|imagebuilds|models|traintasks|traintaskgroups|benchmarks|inferenceservices|usage}` 及其操作端点（`/v1/workspaces/{workspace}/...` 三段及以上兼容映射）
  - `/v1/raw/...`（集群管理员原始 CRD 读写与多文档 Apply）、`/v1/sts/token`、`/v1/auth/verify`

## `kpctl` 与 MCP（`cli/`）

- **配置与上下文（`cli/ui`）**：支持 `~/.kubeport/config.yaml`、环境变量 `KP_SERVER`、`KP_API_KEY`、`KP_NAMESPACE`（兼支持 `KP_WORKSPACE`），以及机器输出模式 `KP_AGENT=1`（强制 `-o json` 与结构化错误）。
- **领域 CLI 与管理员命令（`cli/cmd`、`cli/apiclient`）**：提供 `capabilities`、`types`、`volume`（含 STS `session`/`ls`/`cp` WebDAV 传输）、`devbox`、`image`、`model`、`train`、`infer`、`usage`、`diagnose` 领域子命令及管理员 `raw` 子命令；所有命令均实现 `--help-json`。
- **能力自适应 MCP 服务端（`cli/mcp`）**：`kpctl mcp serve` 启动时探测 `/v1/capabilities` 与 `/v1/whoami`，按权限与模块可用性动态曝光最多 12 个 STDIO 工具：`kp_capabilities`、`kp_instancetypes_list`、`kp_volume_manage`、`kp_volume_transfer`、`kp_devbox_manage`、`kp_imagebuild_manage`、`kp_model_manage`、`kp_traintask_manage`、`kp_infer_manage`、`kp_workload_diagnose`、`kp_workload_logs_exec`，以及仅对集群管理员可见的 `kp_raw_admin`。
