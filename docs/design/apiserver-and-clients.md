# API Server 与客户端设计（`apiserver` & `cli`）

## `kp-apiserver`

- **纯函数领域编排与视图投影（`pkg/domain/{v1,compiler}`）**：零 IO 无外部依赖包，将 `DevBoxCreateRequest`、`InferenceCreateRequest`、`TrainTaskCreateRequest` 等高阶意图编译为标准化 Kubernetes 对象，并反向投影为强类型 `*View`。
- **SharedInformer 缓存与能力探针（`apiserver/cache`）**：实时维护核心与领域 GVR 缓存（带 `ListFresh`/`GetFresh` 一致性穿透读），生成 `GET /v1/capabilities` 与 `workspace-platform` 默认配置；缺失可选算子时按契约降级或返回 `501 CAPABILITY_DISABLED`。
- **分权 SSA 与幂等执行器（`apiserver/ssa`）**：`kp-apiserver-core`（用户字段）、`kp-apiserver-instancetype`（算力与调度展开）、`kp-apiserver-projection`（伴生资源）三个独立 `fieldManager` 各自执行 Server-Side Apply；`Idempotency-Key`（SHA-256 + 时间戳）直接持久化于主资源 annotation，多副本天然一致（冲突返回 `409 IDEMPOTENCY_CONFLICT`）。
- **Lease 自愈协调器（`apiserver/reconciler`）**：多副本通过 `coordination.k8s.io/v1` `Lease` 选主后周期修复跨资源投影（如清理被软删 PVC 的 `FileServer/default` 挂载清单、补齐 DevBox 访问伴生对象）。
- **N 跳工作负载拓扑解析（`apiserver/cache/ownergraph.go`）**：沿 `ownerReferences` 向下溯源（最多 8 跳，覆盖 `TrainTask -> TrainJob -> JobSet -> Job -> Pod`、`InferenceService -> LWS/Deployment -> ReplicaSet -> Pod`），结合 Rank / Replica / Role 标签精准定位目标 Pod，驱动 `:logs`、`:exec` 与 `:diagnose`。
- **能力探测与静态 Domain OpenAPI 3.1（`apiserver/{discovery,api}`）**：30 秒 TTL 结合按需刷新发现已安装算子 CRD（排除核心 v1、身份、RBAC、准入与证书 API），仅用于 `/v1/capabilities` 与处理器能力选择；`/v1/openapi.json` 完全由 `pkg/domain/v1` DTO 静态生成。网关不提供 `/v1/raw/...`、`/v1/apply`、`/v1/kinds` 或通用集合路由。
- **HTTP 路由骨架（`apiserver/server/server.go`、`apiserver/http_table.go`）**：
  - `/healthz`、`/readyz`、`/.well-known/jwks.json`、`/v1/version`、`/v1/capabilities`、`/v1/whoami`、`/v1/openapi.json`、`/v1/overview`、`/v1/namespaces/{namespace}/overview`
  - `/v1/workspaces[/{name}]`、`/v1/instancetypes[/{name}]`
  - `/v1/namespaces/{namespace}/{volumes|devboxes|imagebuilds|models|traintasks|traintaskgroups|benchmarks|inferenceservices|usage}` 及其操作端点（`/v1/workspaces/{workspace}/...` 三段及以上兼容映射）
  - `/v1/sts/token`、`/v1/auth/verify`；`/` 与 `/docs` 托管内嵌 Inspector（`--enable-console=false` 关闭）；未知路径返回结构化 `404 NOT_FOUND`

## `kpctl` 与 MCP（`cli/`）

- **配置与上下文（`cli/ui`）**：支持 `~/.kubeport/config.yaml`、环境变量 `KP_SERVER`、`KP_API_KEY`、`KP_NAMESPACE`（兼支持 `KP_WORKSPACE`），以及机器输出模式 `KP_AGENT=1`（强制 `-o json` 与结构化错误）。
- **领域 CLI（`cli/cmd`、`cli/apiclient`）**：提供 `capabilities`、`types`、`volume`（含 STS `session`/`ls`/`cp` WebDAV 传输）、`devbox`、`image`、`model`、`train`、`infer`、`usage`、`diagnose`、`logs`、`exec` 领域子命令；不存在通用 `get`/`describe`/`delete`/`apply`/`raw` 命令；所有命令均实现 `--help-json`。
- **能力自适应 MCP 服务端（`cli/mcp`）**：`kpctl mcp serve` 启动时探测 `/v1/capabilities` 与 `/v1/whoami`，按权限与模块可用性动态曝光最多 11 个 STDIO 工具：`kp_capabilities`、`kp_instancetypes_list`、`kp_volume_manage`、`kp_volume_transfer`、`kp_devbox_manage`、`kp_imagebuild_manage`、`kp_model_manage`、`kp_traintask_manage`、`kp_infer_manage`、`kp_workload_diagnose`、`kp_workload_logs_exec`。
