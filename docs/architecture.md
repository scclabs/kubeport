# 架构与边界设计

`kubeport` 定位为面向单集群 Kubernetes 与 11 个自治 AI 算力 Operator（`*.scclabs.dev`）的**纯无状态、零外部数据库、零业务逻辑**管理与聚合 REST 网关（`kp-apiserver`）及运维客户端（`kpctl`）。

## 1. 职责划分：管理聚合 vs 业务下沉

| 维度 | `kubeport` 网关（本仓库） | 下游 11 个 Operator 子项目 / 上游平台 |
| --- | --- | --- |
| **认证与鉴权** | 静态 API Key、JWKS JWT、命名空间作用域、K8s Impersonation、Ed25519 STS、`/v1/auth/verify` | 消费 JWKS / ExtAuthz 头 |
| **原生 CRD 聚合与 OpenAPI 3.1** | 编译期嵌入 `contracts/crds/` 自动生成强类型 OpenAPI 3.1；暴露简洁路径 `/v1/[namespaces/{ns}/]{plural}` 及 `/v1/k8s/...` 别名，零字段翻译透传 | 以 `contracts/crds/` 为唯一契约执行声明式 CRUD 与 SDK 生成 |
| **业务编排与默认值** | **不参与**（无业务编译器、无 SSA 编排、无后台 Reconciler、无 Lease） | 各算子原生实现 `instanceTypeRef`、模型挂载、路由/访问投影、预热、FileServer 单例、卷护栏与 Workspace 生命周期 |
| **只读聚合与脱敏目录** | `/v1/capabilities`、`/v1/overview`、脱敏 `StorageClass` 目录、多卡碎片感知实时 `InstanceType` 槽位、时间窗 `ResourceUsage` 汇总 | 提供底层 CR / Node / Pod / StorageClass 状态 |
| **跨多级拓扑排障** | 8 跳 `ownerReferences` 图 `:logs`/`:exec`/`:diagnose`（Conditions + Kueue + Pods/CrashLog + Warning Events） | 维护标准 `ownerReferences` / 标签与状态条件 |
| **数据面 STS 会话** | `POST /v1/namespaces/{ns}/volumes:file-session`（唤醒既有 `FileServer/default` 并签发短期 JWT） | `fileserver` 算子维护 `FileServer/default` 生命周期与 RWX PVC 自动发现 |

## 2. 请求处理链路

1. **认证与作用域校验（`apiserver/auth` + `apiserver/namespace_scope.go`）**：
   - 解析 Bearer API Key 或可信 JWKS JWT 得到 `identity.Principal`。
   - 校验 `?cluster=` / `X-Kubeport-Cluster` 与本网关 `--cluster-name` 一致。
   - 命名空间路由强制校验 `Principal.AllowsNamespace(ns)` 及目标 `Namespace` 存在性；集群级管理/透传路由仅 `Principal.IsClusterAdmin()` 可访问。
   - 开启 `--enable-impersonation` 时为受限租户注入 `Impersonate-User`/`Impersonate-Group`。
2. **白名单零翻译聚合与透传（`apiserver/k8sproxy` + `contracts/`）**：
   - 同时支持简洁路径 `/v1/[namespaces/{namespace}/]{plural}[/{name}[/status]]`（由 `LookupByResource` 解析为唯一 GVR）与原生路径 `/v1/k8s/{api,apis}/...`。
   - 严格查表校验 GVR、命名空间/集群作用域、跨命名空间管理员读权限、`AdminWriteOnly` 与 `status` 只读约束，并在转发前校验目标 `Namespace` 存在性。
   - 校验写请求体中 `metadata.name`/`metadata.namespace` 与 URL 路径一致；支持 `application/json`、`application/apply-patch+yaml`、`application/merge-patch+json`、`application/json-patch+json` 与 `application/strategic-merge-patch+json`；仅 `POST` 注入 `kubeport.scclabs.dev/created-by`，`PUT`/`PATCH` 保持原创建者不变，随后将请求流原样转发给 `kube-apiserver`（支持 `watch=true` 流式响应）。
3. **只读 Informer 缓存与纯函数计算核（`apiserver/cache` + `pkg/domain/compiler`）**：
   - `Store` 通过 `DynamicSharedInformerFactory` 只读订阅非敏感核心资源（`Namespace`、`Pod`、`Service`、`PVC`、`Event`、`Node`、`ConfigMap`、`StorageClass`、`apps`/`batch`）以及已发现的 `*.scclabs.dev`、`kueue.x-k8s.io`、`trainer.kubeflow.org`、`jobset.x-k8s.io`、`leaderworkerset.x-k8s.io` 资源。
   - `pkg/domain/compiler` 为零 IO 纯函数计算库，仅承担 5 项只读计算：
     - `instancetype.go`：基于 `Node.status.allocatable` 减去活跃 `Pod` 申请量计算多卡碎片感知 `schedulableCount`。
     - `storageclass.go`：脱敏裁剪 `StorageClass.parameters`，按 `kp-storage-config` 与 `Workspace.spec.storagePools` 过滤目录。
     - `usage.go`：按 `[from, to]` 时间窗与 `workload`/`kind`/`instanceType` 维度聚合 `ResourceUsage`。
     - `diagnose.go`：4 维诊断模型拼装与根因提示推导。
     - `volume.go`：PVC 只读分类（Trashed / System / RWX）与活跃挂载消费方识别（供概览与 `volumes/{name}:diagnose` 使用）。
4. **8 跳 OwnerReference 拓扑图（`apiserver/cache/ownergraph.go`）**：
   - 从任意工作负载 CR 沿 `ownerReferences` 最多展开 8 跳（覆盖 `TrainTask -> TrainJob -> JobSet -> Job -> Pod`、`InferenceService -> LeaderWorkerSet/Deployment -> StatefulSet/ReplicaSet -> Pod`、`DevBox -> Pod`、`ImageBuild -> Job -> Pod`），结合 `kubeport.scclabs.dev/{job,service,role,rank,replica}` 标签精准定位 Pod 执行 `:logs`、`:exec` 与 `:diagnose`。

## 3. CRD 契约与边界门禁

- **零算子 Go 依赖**：`go.mod` 不导入 11 个算子仓库的 Go API 模块，也不引入 `sigs.k8s.io/controller-runtime`。
- **静态契约锁止**：`make sync-crds` 从 `charts/kubeport/Chart.yaml` 锁定的 11 个子 Chart 提取全部 CRD YAML 至 `contracts/crds/`；`test/boundary` 强制校验：
  1. `contracts/crds/manifest.yaml` 与 `Chart.yaml` 版本零漂移；
  2. 每个已锁定的 CRD 都必须在 `apiserver/k8sproxy/rules.go` 中显式归类（可写或只读），否则测试失败；
  3. `apiserver/reconciler`、`apiserver/ssa`、`apiserver/deprecation`、`apiserver/raw`、`pkg/schema` 永久保持删除；
  4. Helm `ClusterRole` 严禁包含 `secrets`、`rbac.authorization.k8s.io`、`leases` 或 `sshgw-identity`。
