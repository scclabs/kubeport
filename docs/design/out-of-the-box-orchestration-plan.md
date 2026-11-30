# KubePort 开箱即用（Out-of-the-Box）编排网关架构规划与落地方案

> **实施状态：已全面落地与实测通过（Phase 0–3 已完成）**
> - 已交付范围：`pkg/domain/{v1,compiler}` 纯函数编译器、`apiserver/cache`（SharedInformer + `/v1/capabilities` + N 跳 `ownergraph`）、`apiserver/ssa`（分权 `fieldManager` + annotation 级幂等）、`apiserver/reconciler`（Lease 自愈）、`apiserver/handlers` 全部领域组合端点与 `:diagnose`、`apiserver/raw` 管理员隔离、OpenAPI 3.1 `Domain API` + `Raw (Admin)`、Helm `tenant-rbac` Impersonation，以及 `kpctl` 领域子命令与 12 个能力自适应 MCP 工具。
> - `bz1-dev1` 实集群联调关键收敛项：`TrainTask` 初次创建将 `coreSpec + itSpec` 合并为单次原子 SSA Apply 以满足 `vtraintask` 校验 Webhook 对同 `runID` 算力字段不可变约束；`Pending` 态 PVC 调用 `:expand` 前置拦截返回 `409 VOLUME_NOT_BOUND`；`InferenceService` 写操作通过 `ListFresh` 实时读取伴生资源消除 Watch 延迟；`kp_raw_admin` 对空 `kind` 显式返回 `INVALID_PARAMS`。

> **设计边界声明**：本文档完全基于 `scclabs/kubeport` 现网代码库、标准 Kubernetes 原语以及 `charts/kubeport` 聚合的 10 个通用自治 `*.scclabs.dev` Operator 子项目推导，不绑定任何特定商业云产品形态；所有底层算子继续保持**单职责、零横向 CRD 依赖、可独立开关部署**的纯粹云原生设计。

---

## 1. 架构目标与核心演进逻辑

### 1.1 现网透传模式的核心痛点

当前 `kp-apiserver`（`apiserver/kindapi.go`、`apiserver/discovery.go`）采用纯动态 CRD 1:1 透传模式。虽然实现了与底层算子的编译期零耦合，但在实际交付给开发者、前端或 AI Agent 使用时存在四类明显断层：

1. **跨算子协同断层甩给了调用方**：10 个独立 Operator 为保持通用少依赖，彼此不互相导入 CRD、也不编写跨仓库 MutatingWebhook。例如：
   - `InstanceType` 定义在 `workspace.scclabs.dev`，而 `DevBox`、`TrainTask`、`InferenceService` 只消费纯物理算力字段（`cpu`、`memory`、`gpus` 等）；透传模式下调用方必须自行查询规格再手工换算填充，否则只能把底层 Webhook 校验报错直接暴露给终端用户。
   - `FileServer`（`fileserver.scclabs.dev`）仅按显式 `spec.volumeMounts` 挂载 PVC，`voltrash.scclabs.dev` 仅回收无 Pod 挂载且到期的软删 PVC；透传模式下删除存储卷若不联动重写 `FileServer` 挂载列表，不仅 WebDAV 视图仍残留已删卷，还会因 `fileserver` Pod 持续持有挂载锁导致 `voltrash` 永远无法物理回收。
   - 部署一个完整的生产推理入口需要手工串联 `InferenceService`、`ModelRoute`、`TokenRateLimitPolicy`、`LoRABinding` 等多个细粒度 CRD；开发机开启 SSH 直连需要手工同步维护 `DevBox` 与 `SSHRoute`；挂载 `ModelCache` 需要先查状态里的底层 PVC 与 CAS `subPath` 再手写 VolumeMount。
2. **多跳工作负载 Pod 寻址不完整**：现网 `apiserver/stream.go` 的 `collectIntermediateOwners` 仅遍历 `ReplicaSet`、`StatefulSet` 与 `batch/v1 Job`（最多 2 跳），无法覆盖 `TrainTask -> Kubeflow TrainJob -> JobSet -> Job -> Pod`（4 跳）及 `InferenceService -> LeaderWorkerSet -> StatefulSet -> Pod` 链路，导致高层工作负载 `:logs` 与 `:exec` 在分布式训推场景失效。
3. **无缓存直连列表与单机内存幂等隐患**：`kindapi.go` 与 `queries.go` 每次请求直接穿透 `kube-apiserver` 全量 List（无游标分页）；`idempotency.go` 使用单进程内存 Map 保存 24 小时幂等记录，多副本扩容即失效。
4. **单一宽泛 `ClusterRole` 应用层鉴权风险**：`charts/kubeport/templates/apiserver.yaml` 为网关绑定了覆盖 18 个 API Group `*` 资源的单一 `ClusterRole`，仅靠网关进程内 `namespace_scope.go` 拦截越权请求，缺少 Kubernetes 原生 RBAC 二次兜底，且用户可直接通过透传接口绕过平台级资源约束。

### 1.2 新架构核心定位：能力自适应的无状态领域编排层（Capability-Aware Composition Gateway）

在不引入任何外部数据库（零 PostgreSQL / Redis）、不破坏底层 10 个算子正交独立性的前提下，将 `scclabs/kubeport` 升级为 **Kubernetes 之上的无状态开箱即用编排网关与客户端**：

```
┌──────────────────────────────────────────────────────────────────────────────┐
│                     客户端与上游接入层 (Human / Agent / Edge)                   │
│   kpctl 领域子命令   │   kpctl mcp serve   │   内嵌 Web 控制台   │   上游委托 JWT │
└──────────────────────────────────────┬───────────────────────────────────────┘
                                       │ REST / OpenAPI 3.1 + Ed25519 STS
┌──────────────────────────────────────▼───────────────────────────────────────┐
│                  kp-apiserver（零外部数据库 · 无状态领域编排网关）               │
│  ┌────────────────────────────────────────────────────┬───────────────────┐  │
│  │ 产品领域编排层 (/v1/namespaces/{ns}/...)            │ 原语逃生舱         │  │
│  │ workspaces · instancetypes · volumes · devboxes    │ /v1/raw/...       │  │
│  │ imagebuilds · models · traintasks · inferences     │ (仅集群管理员开放) │  │
│  └─────────────────────────┬──────────────────────────┴─────────┬─────────┘  │
│                            ▼                                    │            │
│  ┌──────────────────────────────────────────────────────────────┼─────────┐  │
│  │ 纯函数正向编译器 & 反向视图聚合器 (pkg/domain/compiler)       │         │  │
│  │ • InstanceType 规格展开     • ModelCache 零拷贝 subPath 解析  │         │  │
│  │ • Volume 软删 <-> FileServer 派生投影  • SSHRoute / 推理路由合成 │         │  │
│  └─────────────────────────┬────────────────────────────────────┼─────────┘  │
│                            ▼                                    ▼            │
│  ┌────────────────────────────────────────────────────────────────────────┐  │
│  │ DynamicSharedInformer 只读索引 + 分域 SSA 执行器 + Lease 选主自愈协调器 │  │
│  │            + Kubernetes User Impersonation 租户权限下推                │  │
│  └───────────────────────────────────┬────────────────────────────────────┘  │
└──────────────────────────────────────┼───────────────────────────────────────┘
                                       │ client-go (Unstructured SSA + Watch)
┌──────────────────────────────────────▼───────────────────────────────────────┐
│              独立自治 Kubernetes Operator 层（各自通用、零横向耦合）            │
│  workspace │ devbox │ sshgw │ fileserver │ voltrash │ imgbuild │ modelhub    │
│  metering  │ trainjob (Kubeflow/Kueue)   │ infersvc (LWS/llm-d/Envoy/KEDA)   │
└──────────────────────────────────────────────────────────────────────────────┘
```

### 1.3 五条工程约束铁律

1. **底层算子零反向耦合**：10 个子项目算子不感知 `kubeport` 编排规则，各自独立安装于任意原生 K8s 集群均可正常工作；`kubeport` 的 `go.mod` 继续严禁引入 `sigs.k8s.io/controller-runtime` 及任何子项目 Go Module（由 `test/boundary` 强校验）。
2. **能力自适应降级（Capability-Aware Degradation）**：由于 `charts/kubeport` 允许通过 `--set <subchart>.enabled=false` 独立关闭任意子组件，`kp-apiserver` 根据运行时 CRD 发现结果动态裁剪编排行为（见 2.4 节），绝不硬编码假设全部 10 个算子同时存在。
3. **零外部数据库（Kubernetes Etcd 唯一状态源）**：所有编排意图（如原 `instanceType` 名称、存储卷软删状态、跨副本幂等键与摘要）均通过 `pkg/wellknown` 标准标签和注解持久化在主 K8s 资源上。
4. **声明式全量投影替代多步命令式修改**：跨资源联动（如 `Volume` 软删后卸载 `FileServer`、为 `DevBox` 创建 `SSHRoute`）统一采用**纯函数计算期望全集 + Server-Side Apply（独立 `fieldManager`）+ 轻量 Lease 自愈巡检**，杜绝请求中途失败遗留脏状态。
5. **双层 API 隔离（80/20 原则）**：普通命名空间调用方默认仅访问强语义、带前置防呆校验的领域 API；动态发现的原语透传接口收敛至 `/v1/raw/...`，默认仅对集群管理员（`AllowsNamespace("*")`）开放。

---

## 2. 核心编排引擎设计

### 2.1 分域 Server-Side Apply（SSA）`fieldManager` 机制

将高层语义静态展开到底层 CRD 时，最大的难点是**“改配时如何干净清除旧规格残留字段而不误删用户字段或算子控制器字段”**。为此在 `apiserver/ssa` 中严格拆分三类 `fieldManager`：

| `fieldManager` 常量 | 写入时机与管理字段 | 解决的核心问题 |
| --- | --- | --- |
| `kp-apiserver-core` | 管理用户显式声明的业务字段（`image`、`command`、`env`、用户自定义 `volumes`、`kubeport.scclabs.dev/*` 标签与注解） | 锁定用户意图，不与算子控制器维护的运行时字段冲突 |
| `kp-apiserver-instancetype` | 专门管理由 `InstanceType` 展开生成的算力与调度字段（`cpu`、`memory`、`gpus`、`shmRatio`、扩展设备如 RDMA、`nodeSelector`、`tolerations`） | 当用户将 `DevBox` 从带 RDMA/亲和性的 GPU 规格改配为 `0` 卡 CPU 规格（或切换至另一 `InstanceType`）时，以同一 `fieldManager` 重新 Apply 新展开结果，Kubernetes 自动原子移除旧规格残留的全部资源与节点选择器字段 |
| `kp-apiserver-projection` | 管理网关自动派生的伴生资源（命名空间托管 `FileServer`、`DevBox` 伴生 `SSHRoute`、`InferenceService` 伴生 `ModelRoute` / `TokenRateLimitPolicy` / `LoRABinding`） | 支持任意时刻根据主资源最新状态全量重算并幂等覆盖伴生资源 |

### 2.2 受控只读 Informer 缓存与多跳 Pod 拓扑索引（`apiserver/cache`）

1. **受控资源动态缓存**：
   - 基于 `client-go/dynamic/dynamicinformer` 针对已授权的 `allowedAPIGroups` 及安全核心资源（`Namespace`、`Pod`、`Service`、`PersistentVolumeClaim`、`Event`、`ResourceQuota`，外加内部只读脱敏使用的 `Node` 容量快照）建立本地内存索引。
   - 当 `discovery.go` 检测到集群新增安装算子 CRD 时，动态启动对应 GVR Informer，无需重启 `kp-apiserver`。
2. **通用 N 跳 `ownerReferences` 反向图索引**：
   - 在缓存层实时维护 `UID -> []ChildObject` 归属邻接表，并额外覆盖 `trainer.kubeflow.org/TrainJob`、`jobset.x-k8s.io/JobSet`、`leaderworkerset.x-k8s.io/LeaderWorkerSet`、`apps/v1` 与 `batch/v1`。
   - 无论底层经过几层控制器展开（如 `TrainTask -> TrainJob -> JobSet -> Job -> Pod`），`resolveWorkloadPod` 均可在内存中以 `O(1)` 复杂度按 `role`、`rank`（匹配 `batch.kubernetes.io/job-completion-index`、`leaderworkerset.sigs.k8s.io/worker-index`、`kubeport.scclabs.dev/rank`）与 `replica` 精确定位目标 Pod，彻底修复分布式训练与多机推理的 `:logs` / `:exec` 寻址问题。

### 2.3 基于 Lease 选主的轻量投影自愈器（`apiserver/reconciler`）

多资源 HTTP 同步编排如果仅靠请求链路顺序调用，一旦写完第 1 个对象后网关 Pod 重启或遇到瞬时网络超时，就会出现状态不一致（例如 PVC 已打软删标，但 `FileServer` 未完成卸载）。为此在 `kp-apiserver` 进程内嵌入极简自愈循环（不引入 `controller-runtime`）：

- **选主机制**：使用 `client-go/tools/leaderelection` 竞争 `kubeport-system` 命名空间下的 `Lease/kp-apiserver-reconciler`，确保多副本部署时仅有 1 个网关副本执行后台补齐写操作。
- **两条核心幂等收敛规则**（由 Informer 事件去抖触发 + 60 秒周期巡检兜底）：
  1. **`ReconcileManagedFileServer(ns)`**：当命名空间内启用了托管文件服务且集群已安装 `fileserver.scclabs.dev` 时，扫描该命名空间全部 PVC，筛除处于删除中（`deletionTimestamp != nil`）、已标记软删除（`kubeport.scclabs.dev/volume-state == "Trashed"` 或带 `voltrash.scclabs.dev/*` 软删标记）及系统内部专用卷（如 `DevBox` 私有 rootdisk PVC），生成确定性排序的 `spec.volumeMounts` 并通过 `kp-apiserver-projection` SSA 更新托管 `FileServer`；若活跃可挂载卷数量为 0，则将 `volumeMounts` 清空触发缩容闲置。
  2. **`ReconcileCompanionResources(ns)`**：检查带 `kubeport.scclabs.dev/managed-by=kp-apiserver` 的 `DevBox` 与 `InferenceService`，若对应伴生 `SSHRoute` 或 `ModelRoute`/`TokenRateLimitPolicy`/`LoRABinding` 因瞬时故障缺失或代际落后（`observedParentGen != metadata.generation`），自动重跑纯函数编译器执行 SSA 补齐；所有伴生资源均设置 `controller: false, blockOwnerDeletion: false` 的 `ownerReferences` 指向主资源，主资源删除时由 Kubernetes GC 自动级联回收。

### 2.4 子项目开关与能力自适应矩阵（Capability Matrix）

`GET /v1/capabilities`（及 `/v1/overview`）实时返回当前集群已激活的编排能力，`kpctl` 与前端据此自动适配参数提示：

| 依赖的独立算子 / CRD | 算子开启时的开箱即用增强行为 | 算子关闭（`enabled=false`）时的优雅降级行为 |
| --- | --- | --- |
| `workspace.scclabs.dev` | 支持 `Workspace` 开户、`InstanceType` 按名展开规格、实时节点可调度槽位计算与 Kueue 队列自动注入 | 工作负载创建接口要求直接显式传入 `resources: {cpu, memory, gpus}`，基于原生 `Namespace` 运行 |
| `fileserver.scclabs.dev` | 创建/软删/恢复 `Volume` 自动同步托管 `FileServer` 挂载，开放 `:file-session` STS WebDAV/HTTPS 直传与 `kpctl volume cp` | `Volume` 接口仍正常管理 `PVC` 生命周期，`:file-session` 返回明确的 `CAPABILITY_DISABLED` 提示 |
| `voltrash.scclabs.dev` | `DELETE /volumes/{name}` 默认执行软删除进回收站（打保留期标 + 卸载 `FileServer`），支持 `:restore` 恢复 | `DELETE /volumes/{name}` 先从 `FileServer`（若开启）卸载该卷，随后直接物理删除 `PVC` |
| `sshgw.scclabs.dev` | 创建含公钥的 `DevBox` 自动派生 `SSHRoute`，详情直接返回外部统一 `ssh` 登录命令与 `known_hosts` 指纹 | 不生成 `SSHRoute`，保留 `kpctl exec`、日志与集群内 Service 访问 |
| `modelhub.scclabs.dev` | `DevBox`、`TrainTask`、`InferenceService` 均支持 `modelMounts` 按模型名自动解析 `ModelCache` 零拷贝只读 `subPath` 挂载 | 禁用 `modelMounts` 字段校验并提示直接通过 `volumes` 挂载已有模型 PVC |

### 2.5 标准元数据常量扩展（`pkg/wellknown`）

在不污染底层算子 API 的前提下，统一在 `pkg/wellknown` 定义编排层元数据契约：

```go
const (
	// 归属与高层规格溯源标签
	LabelManagedBy    = "kubeport.scclabs.dev/managed-by"    // "kp-apiserver"
	LabelInstanceType = "kubeport.scclabs.dev/instance-type" // 记录展开前的 InstanceType 名称
	LabelResourcePool = "kubeport.scclabs.dev/resource-pool" // 记录关联 ResourcePool 名称
	LabelVolumeState  = "kubeport.scclabs.dev/volume-state"  // "Active" | "Trashed"
	LabelVolumeRole   = "kubeport.scclabs.dev/volume-role"   // "data" | "rootdisk" | "modelcache"

	// 无状态跨副本幂等与伴生同步注解
	AnnotationIdempotencyKey  = "kubeport.scclabs.dev/idempotency-key"
	AnnotationIdempotencyHash = "kubeport.scclabs.dev/idempotency-hash"
	AnnotationParentGen       = "kubeport.scclabs.dev/parent-generation"
	AnnotationSpecSnapshot    = "kubeport.scclabs.dev/spec-input" // 可选保存高层复合输入摘要供无损回读

	// 回收站协同标准元数据（对齐 voltrash 与 fileserver）
	AnnotationTrashedAt     = "voltrash.scclabs.dev/trashed-at"
	AnnotationTrashTTL      = "voltrash.scclabs.dev/retention"
	LabelFileServerIgnore   = "fileserver.scclabs.dev/ignore" // "true" 双重保险防止挂载软删卷

	// 命名空间内托管单例默认资源名
	ManagedFileServerName = "default"
	UserSSHKeysConfigMap  = "kubeport-ssh-keys"

	// 分域 Server-Side Apply FieldManagers
	FieldManagerCore         = "kp-apiserver-core"
	FieldManagerInstanceType = "kp-apiserver-instancetype"
	FieldManagerProjection   = "kp-apiserver-projection"
)
```

---

## 3. 全功能域“开箱即用” API 与编排详细设计

所有产品编排路由均遵循统一前缀 `/v1/namespaces/{namespace}/...`（集群级资源位于 `/v1/...`，并保留 `/v1/workspaces/{workspace}/...` 兼容别名），彻底隐藏底层多 CRD 拼装与 Webhook 细节。

### 3.1 工作空间与算力规格目录（`workspaces` & `instancetypes`）

#### 1. 规格目录与实时可调度余量：`GET /v1/namespaces/{ns}/instancetypes`
- **功能目标**：让用户和 AI Agent 在创建工作负载前，一次请求看清当前命名空间可用的规格参数及集群真实剩余可调度台数。
- **网关编排逻辑**：
  1. 读取集群 `InstanceType` 与 `ResourcePool` 缓存；若当前命名空间存在对应 `Workspace` CR，则按 `Workspace` 允许的资源池与 Kueue `LocalQueue` 过滤可用规格。
  2. **节点级槽位计算（`pkg/domain/compiler/fitcalc.go`）**：遍历池内 `Ready` 且未 `Unschedulable` 的节点快照，用 `Node.status.allocatable` 减去该节点上所有非 `Succeeded`/`Failed` Pod 的资源 Requests 总和，对每台物理节点单独计算 `min(availCPU/specCPU, availMem/specMem, availGPU/specGPU)` 并跨节点求和得出 `schedulableCount`（准确反映多卡碎片情况，例如两台 8 卡机各剩 4 卡时，4 卡规格返回 `2`，8 卡规格返回 `0`）。
- **响应结构示例**：
```json
{
  "items": [
    {
      "name": "gpu.h100.1x",
      "cpu": "16",
      "memory": "128Gi",
      "gpus": 1,
      "gpuModel": "NVIDIA-H100-80GB",
      "rdma": false,
      "resourcePools": ["default-gpu"],
      "schedulableCount": 5
    }
  ],
  "total": 1
}
```

#### 2. 工作空间一键初始化：`POST /v1/workspaces`（集群管理员）
- 创建或更新 `workspace.scclabs.dev/v1alpha1` `Workspace` CR，并在底层 Namespace 就绪后由协调器自动初始化托管 `FileServer/default`（若集群已启用 `fileserver` 算子，自动写入 `/v1/auth/verify?namespace={ns}` 前向鉴权地址与 `scaleToZero` 配置）。

#### 3. 免数据库 SSH 公钥偏好：`GET | PUT /v1/namespaces/{ns}/ssh-keys`
- 将当前认证用户（`Principal.QualifiedUser()`）的常用 SSH 公钥经格式与强度校验（仅允许 `ssh-ed25519`、`ecdsa-*`、`ssh-rsa >= 2048`，剥离危险 `command=` 选项）后存入命名空间内受控 `ConfigMap/kubeport-ssh-keys`（该 ConfigMap 不通过动态发现对外暴露）。后续创建 `DevBox` 若未显式传公钥，自动读取注入。

---

### 3.2 存储卷、回收站 GC 与 `FileServer` 自动协调（`volumes`）

#### 1. 核心数据流与状态机

```
POST /volumes ──► PVC (volume-state=Active) ──► SSA 同步挂载至 FileServer/default
                        │                                    ▲
         DELETE /volumes/{name}                   POST /volumes/{name}:restore
        (校验无运行中工作负载挂载)                             │
                        ▼                                    │
             PVC 打标 volume-state=Trashed ──────────────────┘
             + voltrash.scclabs.dev/trashed-at
             + SSA 从 FileServer.spec.volumeMounts 移除卸载
                        │
             (fileserver Pod 释放挂载锁，到期后由 voltrash 安全物理删除 PVC)
```

#### 2. REST 接口契约
- **`POST /v1/namespaces/{ns}/volumes`**：
  - 请求体：`{"name": "datasets", "size": "500Gi", "storageClass": "fast-rwx", "accessMode": "ReadWriteMany", "exposeInFileServer": true}`（`storageClass` 与 `accessMode` 可省略，自动取 `workspace-platform` 默认值或集群默认 StorageClass + `ReadWriteOnce`）。
  - 动作：创建带 `kubeport.scclabs.dev/volume-state: Active` 与 `volume-role: data` 标签的 `PVC`，立即执行 `ReconcileManagedFileServer(ctx, ns)` 将其加入 `FileServer/default` 的 `spec.volumeMounts`（挂载路径 `/volumes/{name}`）。
- **`GET /v1/namespaces/{ns}/volumes?state=active|trashed|all`**：
  - 默认 `state=active`（仅返回非软删数据卷，自动隐藏 `DevBox` 私有 `rootdisk` PVC 与软删卷，并附带 `mountedBy: ["devbox/my-box"]` 实时占用反查列表）；`state=trashed` 专门查看回收站卷及剩余保留时间 `purgeAfter`。
- **`DELETE /v1/namespaces/{ns}/volumes/{name}`（默认安全软删除，`?purge=true` 物理直删）**：
  1. **占用拦截**：从 Informer 索引检查是否有非终止态工作负载（排除 `FileServer/default` 自身）正引用该 PVC；若有，返回 `409 VOLUME_IN_USE`（`hint` 列出具体 `DevBox`/`TrainTask`/`InferenceService` 名称）。
  2. **软删标记**：若集群已安装 `voltrash`，通过 SSA Patch 目标 `PVC`：设置 `kubeport.scclabs.dev/volume-state: Trashed`、`fileserver.scclabs.dev/ignore: "true"` 以及 `voltrash.scclabs.dev/trashed-at: <RFC3339>`（保留时长继承 `workspace-platform` 的 `trashRetention` 或请求参数）。
  3. **联动卸载 `FileServer`**：同步执行 `ReconcileManagedFileServer(ctx, ns)` 重写 `FileServer/default` 的 `spec.volumeMounts` 移除该 PVC，确保在线文件服务立即不可见且释放 Pod 挂载引用。
- **`POST /v1/namespaces/{ns}/volumes/{name}:restore`**：
  - 校验 PVC 仍存在且处于 `Trashed` 状态，移除 `voltrash` 软删注解与 `fileserver` 忽略标签，恢复 `volume-state: Active`，并重跑 `ReconcileManagedFileServer(ctx, ns)` 自动恢复挂载。
- **`POST /v1/namespaces/{ns}/volumes/{name}:expand`**：校验新容量大于当前 `spec.resources.requests.storage` 后更新 PVC 扩容。
- **`POST /v1/namespaces/{ns}/volumes:file-session`**：
  - 自动确保 `FileServer/default` 存在，签发限定 `{ns}`、`audience="fileserver"` 的 15 分钟 Ed25519 STS 令牌，返回 WebDAV/HTTPS 访问根地址与各活跃卷子路径，直接驱动 `kpctl volume ls/cp` 与前端文件管理。

---

### 3.3 交互式开发机编排（`devboxes`）

底层 `scclabs/devbox` 继续只关心容器资源数值、OverlayFS 系统盘、SSH 守护进程与快照提交；`kubeport` 在 API 层把 `InstanceType`、`Volume`、`ModelCache` 与 `SSHRoute` 合成为单一开箱即用对象。

#### 1. 创建接口：`POST /v1/namespaces/{ns}/devboxes`
```json
{
  "name": "pt-dev",
  "image": "nvcr.io/nvidia/pytorch:24.09-py3",
  "instanceType": "gpu.h100.1x",
  "resourcePool": "default-gpu",
  "preemptible": false,
  "rootDiskSize": "80Gi",
  "persistWorkspace": true,
  "volumes": [
    { "name": "datasets", "mountPath": "/workspace/datasets", "readOnly": false }
  ],
  "modelMounts": [
    { "modelCache": "qwen2.5-72b", "mountPath": "/models/qwen2.5-72b" }
  ],
  "ssh": {
    "enabled": true,
    "authorizedKeys": [],
    "sourceCIDRs": ["0.0.0.0/0"]
  },
  "ports": [
    { "name": "jupyter", "port": 8888, "protocol": "HTTP" }
  ],
  "idleShutdownMinutes": 120
}
```
> 若集群未安装 `workspace` 算子（无 `InstanceType`），接口兼容直接传入 `"resources": {"cpu": "8", "memory": "32Gi", "gpus": 1}`。

#### 2. 网关编译与校验流程（`pkg/domain/compiler/devbox.go`）
1. **规格编译**：查询 `InstanceType/gpu.h100.1x`，生成 `kp-apiserver-instancetype` 归属的算力与节点调度结构，并在 `DevBox` 打上 `kubeport.scclabs.dev/instance-type: gpu.h100.1x` 标签。
2. **存储与模型校验**：检查 `volumes[]` 对应的 PVC 均存在且 `volume-state != Trashed`（若为 `ReadWriteOnce` 块卷，额外检查未被同命名空间其他运行中 `DevBox` 挂载）；查询每个 `modelMounts[]` 对应的 `ModelCache` CR，提取其就绪 CAS PVC 与 `subPath` 编译为只读挂载项。
3. **SSH 公钥与 `SSHRoute` 自动合成**：若 `ssh.enabled` 为真，合并请求公钥与命名空间 `kubeport-ssh-keys` 中当前用户的托管公钥；在 `DevBox` Apply 成功后，若集群存在 `sshgw.scclabs.dev/SSHRoute`，自动以 `kp-apiserver-projection` Apply 同名 `SSHRoute`（带 `ownerReferences` 指向 `DevBox`）。
4. **聚合读取视图（`GET /v1/namespaces/{ns}/devboxes/{name}`）**：一次性返回高层 `instanceType`、`powerState`（`Running`/`Stopped`）、细粒度阶段、挂载卷状态、以及由 `SSHRoute` 聚合出的即用型 `sshCommand`（如 `ssh acme-pt-dev@ssh.example.com -p 2222`）。

#### 3. 生命周期与环境固化动作端点
- **`POST .../devboxes/{name}:stop` / `:start` / `:restart` / `:reset-rootdisk`**：由网关统一翻译为 `devbox.scclabs.dev` 对应的电源状态字段或单次动作注解，屏蔽底层控制字段差异。
- **`POST .../devboxes/{name}:resize`**：接收新的 `{"instanceType": "cpu.4c16g"}`（例如切换至 `gpus: 0` 无卡省资源模式调试代码，或升级为 4 卡规格），通过 `kp-apiserver-instancetype` SSA 覆盖算力段，自动摘除旧规格多余字段。
- **`POST .../devboxes/{name}:commit`**：接收 `{"repository": "pt-custom", "tag": "v1", "mode": "OnlineSnapshot", "compression": "zstd", "prewarm": true}`，自动结合 `workspace-platform` 镜像仓库前缀与推送凭据构造 `DevBoxCommit` CR（若 `prewarm: true` 则在提交成功后联动创建或更新 `ImagePrewarm`），返回 `commitName` 供轮询或 `--wait` 阻塞等待镜像 Digest 产出。

---

### 3.4 集群内镜像构建与预热（`imagebuilds`）

对接 `imgbuild.scclabs.dev/v1alpha1`（`ImageBuild`）与 `devbox.scclabs.dev/v1alpha1`（`ImagePrewarm`）：

- **`POST /v1/namespaces/{ns}/imagebuilds`**：
  - 支持三种开箱即用输入模式：(1) `dockerfile` 内联文本、(2) `git` 仓库地址与上下文路径、(3) 免 Dockerfile 的 `baseImage` + `script` Shell 命令构建。
  - **免配置补全**：调用方允许仅传短镜像名（如 `"outputImage": "my-trainer:v2"`），网关自动按命名空间补全配置的 OCI Registry 路径与默认推送 Secret 引用，生成底层 `ImageBuild` CR。
  - **日志与预热联动**：直接通过 `GET .../imagebuilds/{name}:logs` 流式读取无根 BuildKit 构建输出；支持 `"prewarm": true` 在镜像推送完成后自动创建 `ImagePrewarm`。

---

### 3.5 模型资产注册、CAS 预热与导出（`models`）

对接 `modelhub.scclabs.dev/v1alpha1`（`ModelRepository`、`ModelArtifact`、`ModelCache`、`ModelExport`）：

- **`GET /v1/namespaces/{ns}/models`**：聚合可见的 `ModelRepository` / `ModelArtifact` 与对应的 `ModelCache` 就绪状态（`Cached` / `Caching` / `Uncached`），直接展示可传入 `devboxes`/`traintasks`/`inferenceservices` `modelMounts` 的标准引用名。
- **`POST /v1/namespaces/{ns}/models/{name}:cache`**：幂等创建或更新 `ModelCache`，将 Harbor OCI v1.1 / ModelPack 模型权重拉取预热至集群 CAS 共享存储卷。
- **`POST /v1/namespaces/{ns}/models:export`**：接收 `{"sourceVolume": "datasets", "subPath": "checkpoints/step-1000", "targetArtifact": "llama3-ft:v1"}`，校验源存储卷未处于 `Trashed` 状态后创建 `ModelExport` CR，将训练产出一键归档回 OCI 模型仓库。

---

### 3.6 分布式训练、超参扫描与基准压测（`traintasks` · `traintaskgroups` · `benchmarks`）

对接 `trainjob.scclabs.dev/v1alpha1`（`TrainTask`、`TrainTaskGroup`、`BenchmarkSuite`）：

- **`POST /v1/namespaces/{ns}/traintasks`**：
  - 输入：`runtime`（对应 Kubeflow `TrainingRuntime`）、`workers`、`instanceType`（或显式资源）、`resourcePool`、`preemptible`、`image`、`command`、`env`、`volumes[]`、`modelMounts[]`、`maxRetries`。
  - 编排动作：展开每个 Worker 的 `InstanceType` 资源与 RDMA/拓扑字段（`kp-apiserver-instancetype`），拦截 `Trashed` 存储卷，注入 `ModelCache` 只读 `subPath` 挂载与 Kueue `LocalQueue`。
  - 诊断与多跳运维：依托 2.2 节升级的 N 跳归属图索引，`GET .../traintasks/{name}:logs?rank=0&previous=true` 与 `POST .../traintasks/{name}:exec`（`{"rank": 0, "command": ["nvidia-smi"]}`）无需用户感知底层 JobSet 或 Pod 名称即可直达目标 Worker。
- **`POST /v1/namespaces/{ns}/traintaskgroups`**：同样支持在超参搜索模板中使用 `instanceType` 与 `modelMounts` 高层语义自动展开。
- **`POST /v1/namespaces/{ns}/benchmarks`**：封装 `BenchmarkSuite` 常用预设（如多机 `nccl` 集合通信或共享存储带宽压测），仅需指定 `nodes` 与 `instanceType` 即可填充默认测试参数提交运行。

---

### 3.7 分布式推理服务与 MaaS 网关五合一编排（`inferenceservices`）

对接 `infer.scclabs.dev/v1alpha1`（`InferenceService`、`ModelRoute`、`TokenRateLimitPolicy`、`LoRABinding`、`RolloutChannel`）：

- **`POST /v1/namespaces/{ns}/inferenceservices`**：
  - 将原本分散在 5 个 CRD 的推理服务上线流程收敛为单次声明式请求：
    - **计算与模型层**：`instanceType`、`replicas`、分布式多机参数（`workersPerReplica` 映射 `LeaderWorkerSet`，或 Prefill/Decode 分离规格）、`image` / 引擎参数、`modelMounts[]`、`volumes[]`、弹性扩缩容（KEDA 最小/最大副本及缩容至 0 配置）。
    - **内联网关路由与治理层（可选组合块）**：`route`（暴露域名/路径、是否开启 `/v1/auth/verify` Bearer/API-Key 鉴权）、`rateLimit`（每用户/全局 `requestsPerMinute`、`tokensPerMinute`）、`loraAdapters[]`（动态挂载的 LoRA 权重列表）。
  - **原子投影协调**：编译器主写 `InferenceService`（`kp-apiserver-core` + `kp-apiserver-instancetype`），同时通过 `kp-apiserver-projection` 自动生成并绑定带 `ownerReferences` 的 `ModelRoute`、`TokenRateLimitPolicy` 与 `LoRABinding`；当后续 PATCH 关闭 `rateLimit` 或增删 `loraAdapters` 时，协调器自动清理多余伴生 CR。
  - **聚合详情返回**：`GET .../inferenceservices/{name}` 直接合并返回底层副本就绪数、`llm-d` / Gateway 访问 URL、当前生效限流阈值及已加载 LoRA 列表。
  - **发布控制动作**：提供 `:scale`、`:suspend`/`:unsuspend` 及对接 `RolloutChannel` 的 `:rollout` 灰度推进接口。

---

### 3.8 资源计量聚合与工作负载统一诊断（`usage` & `:diagnose`）

1. **计量账单聚合查询：`GET /v1/namespaces/{ns}/usage`**
   - 直接从内存缓存或按标签筛选读取 `metering.scclabs.dev/v1alpha1` 生成的 `ResourceUsage` 小时窗口对象，按查询参数 `from`、`to`、`groupBy`（`workload` | `kind` | `instanceType`）在服务端完成精确浮点/十进制汇总，返回 CPU 核时、内存 GiB·时、GPU 卡时、RDMA 卡时与存储容量账单摘要。
2. **工作负载一键聚合诊断：`GET /v1/namespaces/{ns}/{domain}/{name}:diagnose`**
   - 适用于 `devboxes`、`traintasks`、`inferenceservices`、`imagebuilds`：一次请求聚合并返回 (a) 主 CRD Conditions 与子阶段状态、(b) 关联 Kueue `Workload` 的排队录取状态与未调度原因、(c) 底层关联 Pod 的容器状态（退出码、`OOMKilled`、重启次数）与上一次崩溃容器最后 50 行日志、(d) 关联资源树上的全部近期 `Warning` 级 Kubernetes `Event`。

---

## 4. 安全模型升级与 100% 无状态幂等改造

### 4.1 双层权限边界与 Kubernetes Impersonation 最小特权演进

为彻底解决现网“单一宽泛 `ClusterRole` + 纯应用层 `namespace_scope.go` 拦截”的安全短板，实施三层加固：

1. **锁定 `/v1/raw/...` 管理员边界**：
   - 将原 `kindapi.go` 动态透传路由迁入 `/v1/raw/...`（含 `/v1/raw/namespaces/{ns}/{collection}` 与 `/v1/raw/apply`）。
   - 仅当调用方具备集群管理员权限（`Principal.AllowsNamespace("*")`）时放行 `/v1/raw/...`；普通命名空间受限 API Key / JWT 访问 `/v1/raw/...` 一律返回 `403 FORBIDDEN_RAW_ACCESS`，强制所有普通用户与业务 Agent 流量经过领域编排层（从而无法绕过 `InstanceType` 配比、无法挂载或篡改 `Trashed` PVC、无法创建裸 `Pod`）。
2. **引入 Kubernetes User Impersonation 二次强隔离**：
   - 在 `charts/kubeport` 中新增可选开启（推荐生产默认开启）的租户聚合 `ClusterRole`（`kubeport:namespace-member`，仅包含工作负载与 PVC 的命名空间内常规动词，物理排除 `secrets`、`resourcequotas`、`limitranges` 与裸 `Pod` 写入），由 `Workspace` 控制器或命名空间引导逻辑绑定至组 `kubeport:ns:{namespace}`。
   - `kp-apiserver` 执行租户主资源读写时，构造携带 `Impersonate-User: kubeport:{user}` 与 `Impersonate-Group: kubeport:ns:{namespace}` 的客户端请求 `kube-apiserver`；网关自身的 ServiceAccount 权限仅用于只读 Informer 同步（集群级 `InstanceType`/`ModelCache` 目录查询）与受控伴生投影（如同步 `FileServer/default`），实现应用层与 K8s RBAC 双重纵深防御。
3. **继续严守 `Secret` 与 RBAC 零暴露红线**：保留 `test/boundary` 中的 `TestChartLeastPrivilegeClusterRole`，确保网关 `ClusterRole` 永不包含 `secrets` 或 `rbac.authorization.k8s.io`。

### 4.2 废除单机内存缓存，切换至 K8s 注解无状态幂等

移除 `apiserver/idempotency.go` 中的进程内 `sync.Mutex` Map，改为跨任意副本一致的资源注解幂等协议：

1. 客户端在 `POST` 创建请求头传入 `Idempotency-Key` 时，网关对规范化 JSON 请求体计算 `SHA-256` 摘要，通过编译器将 `kubeport.scclabs.dev/idempotency-key` 与 `kubeport.scclabs.dev/idempotency-hash` 注入目标主资源的 `metadata.annotations`。
2. 若目标资源已存在，网关从缓存/集群读取现有对象的上述两个注解：
   - 若 `idempotency-key` 相同且 `idempotency-hash` 一致：直接经反向视图聚合器返回当前对象（状态码 `200 OK`，附 `X-Idempotency-Replayed: true`）。
   - 若 `idempotency-key` 相同但 `idempotency-hash` 不同：返回 `409 IDEMPOTENCY_CONFLICT`。
   - 若现有对象无该 `idempotency-key`：正常返回 `409 ALREADY_EXISTS`。

---

## 5. `kpctl` CLI 与 MCP 服务端配套演进设计

### 5.1 `kpctl` 领域子命令设计（零 YAML 开箱即用）

将高频操作从手写多份 CRD YAML 升级为直觉化的领域命令，同时将原有动态通用命令完整保留在 `kpctl raw`（及向后兼容顶层只读 `get`/`logs`/`exec`）：

```text
kpctl
├── auth          # login / whoami / token（登录配置与 STS 票据签发）
├── capabilities  # 查看当前集群已安装的算子模块与可用编排特性
├── types         # 列出当前命名空间可用 InstanceType 及实时可调度台数
├── volume        # create / list / trash(rm) / restore / expand / ls / cp（含免配置 WebDAV/HTTPS 流式传文件）
├── devbox        # create / list / get / ssh / start / stop / restart / resize / reset-rootdisk / commit / logs / exec
├── image         # build (--dockerfile | --git | --base-image + --script) / list / logs
├── model         # list / cache / export
├── train         # submit / list / get / logs (--rank) / exec (--rank) / stop / benchmark
├── infer         # deploy / list / get / scale / rollout / suspend / unsuspend / logs
├── usage         # 按时间窗口与维度汇总查询当前命名空间算力/存储计量数据
├── diagnose      # 一键聚合输出任意工作负载的四维排障诊断信息（如 kpctl diagnose traintask/run-1）
├── raw           # get / describe / apply / delete / kinds / schema（集群管理员原语逃生舱）
└── mcp           # kpctl mcp serve（启动面向 AI Agent 的 STDIO MCP 服务）
```

### 5.2 `kpctl mcp serve` 工具集演进（高内聚领域工具 + 自适应过滤）

`kpctl mcp serve` 启动或响应 `tools/list` 时，先查询 `/v1/capabilities` **仅暴露当前集群实际已启用算子对应的领域工具**（避免向 AI Agent 暴露未安装算子的无效工具），每个工具均输出确定性 JSON 并在失败时附带可执行修复建议 `hint`：

| MCP 工具名 | 覆盖职责 | 相比原透传 `kp_apply` 的核心改进 |
| --- | --- | --- |
| `kp_capabilities` | 查询集群启用的能力模块与当前命名空间配额概览 | 让 Agent 第一步获知集群边界（是否支持 `InstanceType`、`SSHRoute`、`ModelCache` 等） |
| `kp_instancetypes_list` | 查询可用 `InstanceType` 规格与实时节点可调度余量 | Agent 按真实剩余槽位选规格，避免提交无库存规格导致无限期 Pending |
| `kp_volume_manage` | 创建、列表（含回收站视图）、软删、恢复与扩容存储卷 | 自动联动 `FileServer` 装卸与活跃负载占用保护，消除脏挂载与误删 |
| `kp_volume_transfer` | 自动换取临时 STS 令牌向存储卷读写代码/配置/小结果文件 | Agent 无需依赖本地挂载或额外凭据即可传入训练入口脚本 |
| `kp_devbox_manage` | 创建、查询（含 SSH 命令）、启停、改配（含 0 卡切换）、重置与镜像固化 | 单次调用自动展开规格、挂载模型缓存并合成 `SSHRoute` 或 `DevBoxCommit` |
| `kp_imagebuild_manage` | 提交 Dockerfile / Git / 脚本构建并流式获取构建结果 | 自动补全命名空间仓库目标与推送凭据 |
| `kp_model_manage` | 查询模型缓存列表、触发 `ModelCache` 预热与提交 `ModelExport` | 消除手工查阅底层 CAS PVC 与 `subPath` |
| `kp_traintask_manage` | 提交分布式 `TrainTask` / `BenchmarkSuite`、查询进度与停止任务 | 自动展开 Worker `InstanceType` 与队列，支持一键基准压测 |
| `kp_infer_manage` | 单次调用组合部署 `InferenceService` + 路由 + 限流 + LoRA 及扩缩容 | 将最多 5 个关联 CRD 的编排压缩为 1 个自洽工具调用 |
| `kp_workload_diagnose` | 对任意异常负载一次性提取状态、排队原因、崩溃日志与 Warning Events | 1 次调用替代原本多次跨资源排查，且自动穿透多跳 JobSet/LWS 拓扑 |
| `kp_workload_logs_exec` | 按工作负载名、`role`、`rank` 读取日志或执行非交互排障命令 | 原生支持 Kubeflow Trainer / JobSet / LWS 多跳 Pod 定位 |
| `kp_raw_admin` | 仅当当前凭证拥有管理员权限时暴露：底层动态 CRD 查询与 SSA Apply | 保留平台运维 Agent 对 `ResourcePool`、`ClusterQueue` 等管理原语的完整操控力 |

---

## 6. 代码仓库目录重构方案与边界守卫

在现有 `github.com/scclabs/kubeport` 目录树上做增量演进，把所有复杂跨资源拼装收敛为**无网络依赖的纯函数包**，最大化单元测试速度与可维护性：

```text
github.com/scclabs/kubeport/
├── pkg/                                # 纯基础库与纯函数领域模型（严禁导入 client-go/dynamic、net/http、apiserver、cli）
│   ├── wellknown/                      # 全局标签、注解、3 类 SSA fieldManager 与固定资源命名常量
│   ├── identity/                       # Principal 身份与命名空间/管理员权限模型
│   ├── kinds/                          # 动态 CRD 目录数据结构
│   ├── schema/                         # OpenAPI Schema 解析转换工具
│   ├── domain/                         # 【新增】开箱即用产品领域模型与纯函数编译器
│   │   ├── v1/                         # 各领域强类型 Request / Response Go DTO（同步反射生成 OpenAPI 3.1 Schema）
│   │   └── compiler/                   # 零 I/O 纯函数：输入 DTO + 依赖快照(Unstructured) -> 输出 SSA 目标对象列表
│   │       ├── instancetype.go         # InstanceType 规格解析与节点剩余可调度槽位纯函数计算
│   │       ├── volume.go               # PVC 软删/恢复转换与托管 FileServer.spec.volumeMounts 全量派生纯函数
│   │       ├── devbox.go               # DevBox + InstanceType + ModelCache 挂载 + SSHRoute 合成与反向视图聚合
│   │       ├── imagebuild.go           # ImageBuild 构建配方转换与默认仓库补全
│   │       ├── model.go                # ModelCache 挂载解析与 ModelExport 构造
│   │       ├── train.go                # TrainTask / TrainTaskGroup / BenchmarkSuite 规格展开与视图聚合
│   │       ├── infer.go                # InferenceService + ModelRoute + TokenRateLimitPolicy + LoRABinding 合成
│   │       └── diagnose.go             # 聚合 Conditions、Kueue Workload、Pod 状态与 Warning Events 的诊断组装器
│   └── version/
├── apiserver/                          # 无状态 HTTP 网关、缓存索引与自愈协调实现（严禁导入 cli 与 controller-runtime）
│   ├── api/                            # 统一错误响应 + 融合【领域强类型 DTO + 管理员 /v1/raw 动态 Schema】的 OpenAPI 3.1 构建器
│   ├── auth/                           # 静态 API Key、可信 JWKS JWT 校验与 K8s Impersonation RESTConfig 构造器
│   ├── sts/                            # Ed25519 短效 STS JWT 签发与 /.well-known/jwks.json
│   ├── cache/                          # 【新增】DynamicSharedInformer 内存索引、能力探测矩阵与 N 跳 OwnerRef Pod 定位图
│   ├── ssa/                            # 【新增】支持 core / instancetype / projection 三类 fieldManager 与注解幂等的 SSA 执行器
│   ├── reconciler/                     # 【新增】基于 Lease 选主的后台轻量投影自愈协程（FileServer 同步与伴生资源补齐）
│   ├── handlers/                       # 【新增】workspaces / volumes / devboxes / imagebuilds / models / train / infer / usage 路由处理器
│   ├── raw/                            # 原 kindapi.go / apply.go 迁入，收敛服务于管理员 /v1/raw/... 路由
│   └── server/                         # chi HTTP 路由组装与内嵌 OpenAPI 3.1 Web Inspector
├── cli/                                # kpctl 客户端与 MCP 服务端
│   ├── apiclient/                      # REST / 流式日志 / STS WebDAV 文件传输客户端
│   ├── cmd/                            # 新增 capabilities / types / volume / devbox / image / model / train / infer / usage / diagnose / raw 子命令
│   ├── mcp/                            # 基于 /v1/capabilities 动态裁剪的高内聚 MCP 工具集
│   └── ui/
├── cmd/                                # kp-apiserver 与 kpctl 二进制主入口
├── charts/kubeport/                    # 伞状 OCI Helm Chart（补充 Lease RBAC、可选 Impersonation 规则及 10 个可开关算子 Subchart）
└── test/
    ├── boundary/                       # 架构依赖守卫单测（新增 pkg/domain 零 I/O 约束校验）
    └── integration/                    # 基于 envtest 加载静态 CRD YAML 验证跨资源 SSA 编译、软删卸载与后台自愈闭环
```

### `test/boundary/boundary_test.go` 新增静态约束规则

1. **纯编译器零副作用铁律**：校验 `pkg/domain/...` 不得导入 `k8s.io/client-go/...`、`net/http`、`os/exec`、`apiserver/...` 或 `cli/...`——确保所有规格展开、`FileServer` 挂载列表推导与五合一推理 CRD 合成逻辑 100% 为确定性内存纯函数，毫秒级运行表驱动单元测试。
2. **零算子代码耦合铁律**：维持禁止 `modules/`、`apis/` 目录及禁止 `go.mod` 引入 `sigs.k8s.io/controller-runtime` 或任何 `github.com/scclabs/<operator>` 仓库依赖。

---

## 7. 分阶段代码落地路线图（PR 级拆解）

整套改造拆分为 4 个顺序递进、每步均可独立集成验证的工程阶段：

| 阶段 | 里程碑目标 | 具体改造模块与核心产出 | 验收标准（DoD） |
| --- | --- | --- | --- |
| **Phase 0：缓存、SSA 与安全底座** | 夯实零数据库多副本编排基础设施并补齐多跳寻址 | 1. 扩充 `pkg/wellknown` 标准标签、注解与 3 类 `fieldManager` 常量；<br>2. 实现 `apiserver/cache`（受控 Dynamic Informer、`/v1/capabilities` 能力矩阵、支持 Kubeflow `TrainJob` / `JobSet` / `LWS` 的 N 跳 Pod 反向索引）；<br>3. 实现 `apiserver/ssa` 执行器与双注解无状态幂等，删除单机内存 `apiserver/idempotency.go`；<br>4. 将动态透传接口迁至管理员专属 `/v1/raw/...`，在 `charts/kubeport` 增加 `Lease` 权限与可选 K8s Impersonation 支持。 | `make verify build test lint` 全通过；多副本幂等重放与冲突单测通过；4 跳 `TrainTask -> Pod` `:logs`/`:exec` 寻址单测通过；普通租户调 `/v1/raw` 严格返回 `403`。 |
| **Phase 1：规格展开、Volume 回收站联动与 DevBox 闭环** | 优先落地你最关注的两个核心开箱即用场景 | 1. 实现 `pkg/domain/compiler/{instancetype,volume,devbox}.go` 纯函数及完整边界单测；<br>2. 实现 `apiserver/reconciler`（Lease 选主 + `ReconcileManagedFileServer` 与 `SSHRoute` 伴生自愈）；<br>3. 上线 `workspaces`、`instancetypes`（含实时节点槽位计算）、`ssh-keys`、`volumes`（软删标 + `FileServer` 自动卸载 + `:restore` + `:file-session` STS）与 `devboxes`（`instanceType` 内聚展开 + `:resize` 无残留变配 + `SSHRoute` 合成 + `:commit`）。 | `envtest` 集成测试验证：① 创建 `DevBox` 仅传 `instanceType` 即正确展开资源并自动生成 `SSHRoute`，`:resize` 至 0 卡干净剥离旧 GPU/拓扑字段；② `DELETE /volumes/{x}` 自动标记 `Trashed` 并从 `FileServer.spec.volumeMounts` 移除卸载，`:restore` 自动重挂；③ 模拟写 `FileServer` 失败后后台协调器秒级自愈收敛；④ 关闭任意算子 Subchart 时接口按能力矩阵优雅降级。 |
| **Phase 2：模型挂载、训推编排与可观测诊断闭环** | 完成剩余 5 个算子的开箱即用产品封装与 OpenAPI 融合 | 1. 实现 `pkg/domain/compiler/{imagebuild,model,train,infer,diagnose}.go`；<br>2. 上线 `imagebuilds`、`models`（含全工作负载 `modelMounts` 零拷贝 `subPath` 解析与 `:export`）、`traintasks`/`traintaskgroups`/`benchmarks`、`inferenceservices`（五合一伴生路由/限流/LoRA 投影）以及 `usage` 汇总与通用 `:diagnose` 端点；<br>3. 升级 `apiserver/api/openapi.go` 输出强类型领域 Schema，驱动内嵌 Web Inspector 直接生成表单化调试界面。 | `/v1/openapi.json` 完整呈现全部领域 DTO Schema；单次调用 `POST /inferenceservices` 成功创建主服务与关联 `ModelRoute` / `TokenRateLimitPolicy` / `LoRABinding`，更新移除限流配置时自动清理多余子 CR。 |
| **Phase 3：`kpctl` 领域命令与自适应 MCP 交付** | 打通开发者 CLI、AI Agent 工具集与文档闭环 | 1. 在 `cli/cmd` 新增 `capabilities`、`types`、`volume`（含流式 `cp`/`ls`）、`devbox`、`image`、`model`、`train`、`infer`、`usage`、`diagnose` 与 `raw` 子命令；<br>2. 升级 `cli/mcp` 实现基于 `/v1/capabilities` 自适应暴露的 12 个领域工具；<br>3. 同步更新 `README.md`、`AGENTS.md` 与 `docs/` 全套说明文档。 | 在 K3s / Kind 环境执行 `helm install kp` 后，全程仅用 `kpctl` 与 MCP 工具（零 `kubectl`、零手写底层 CRD YAML）跑通“建卷传文件 -> 按规格起 DevBox -> 固化镜像 -> 训推发布 -> 软删卷自动卸载回收”端到端验收流水线。 |
