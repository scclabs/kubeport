# KubePort 架构与领域编排引擎

`kp-apiserver` 在零外部数据库、零编译期算子依赖的前提下，把 `kpctl` / MCP / REST 调用方的高层意图编译为多份 Kubernetes 对象的声明式写入，并把底层算子状态反向投影为强类型视图。

## 1. 三层拓扑与数据流

- **客户端与 Agent 层**：`kpctl` 领域 CLI、能力自适应 STDIO MCP 服务（`kpctl mcp serve`），以及内嵌于网关 `/` 与 `/docs` 的零构建 OpenAPI 3.1 Inspector。
- **无状态编排网关层（`kp-apiserver`）**：通过 `apiserver/discovery.go`（30 秒 TTL + 按需刷新）探测已安装算子 CRD 以生成 `GET /v1/capabilities`，对外提供由 `pkg/domain/v1` DTO 静态生成的 OpenAPI 3.1 契约（`/v1/openapi.json`）。
- **独立执行面**：11 个自治的 `*.scclabs.dev` Operator（见 [生态目录](./ecosystem.md)）围绕各自 CRD 及上游调度/网络/推理原语独立调谐。

```text
kpctl / MCP / REST client
        │  强类型领域 DTO（pkg/domain/v1）
        ▼
请求校验与能力门控（/v1/capabilities）
        │
        ▼
纯函数编译器（pkg/domain/compiler）
  请求 DTO + 只读依赖快照 → 确定性对象集合
        │
        ▼
分域 Server-Side Apply（apiserver/ssa）──► kube-apiserver
        │
        ▼
SharedInformer 缓存（apiserver/cache）
        ├─► 反向视图投影 → 响应 DTO
        └─► Lease 自愈协调器（apiserver/reconciler）收敛派生资源
```

- **写入路径**：校验请求后，编译器读取缓存中的 `InstanceType`、`PVC`、`ModelCache`、`Workspace` 与 `workspace-platform` 默认配置，产出确定性对象集合；算力规格尽量以 `instanceTypeRef` 引用交给算子解析，SSA 执行器按字段所有权写入主资源与必要的伴生资源。
- **读取路径**：列表与详情视图由缓存对象经投影函数聚合，需要越过 Watch 延迟强一致读取时使用 `ListFresh` / `GetFresh` 穿透读。

## 2. 纯函数编译器（`pkg/domain/compiler`）

编译器包零 IO、零网络、零 `client-go` 依赖，输入请求 DTO 与只读依赖快照，输出待 Apply 对象集合与 `*View` 投影结果，支持毫秒级表驱动单测：

- **算力与槽位**：解析 `InstanceType` 物理规格并按节点可分配资源计算实时可调度槽位。
- **存储与文件服务**：将 `StorageClass` 投影为不含 CSI `parameters` 的安全目录（访问模式、扩容能力、默认块/共享类）；Helm `storageClasses` 为空时自动发现全部类，非空时作为白名单并可覆写展示名与访问模式。据此校验卷请求、生成 PVC 创建/软删/恢复/扩容补丁，并仅确保 `FileServer/default` 单例存在——挂载集合由 fileserver 算子按标签自动发现（D2=B），网关不再派生。
- **DevBox 与接入路由**：展开规格并校验卷/模型挂载，规范化调用方 `ssh.authorizedKeys`，投影 `SSHRoute` 与 Gateway API `HTTPRoute`/`GRPCRoute`，并在读取时合成外部访问视图（DevBox 不创建 Ingress）。
- **构建与模型**：转换 `ImageBuild` 配方并补全默认仓库；解析 `ModelCache` 零拷贝 `subPath` 挂载并构造 `ModelExport`。
- **训练与推理**：编译 `TrainTask` / `TrainTaskGroup` / `BenchmarkSuite`——`instanceTypeRef` 与 `modelMounts` 原生透传（算力规格全部由算子从 flavor 解析，网关不做展开）；`InferenceService` 的 `routing`/`rateLimit`/`loras` 直接写入原生 `spec`，`modelRef` 按 `ModelCache.spec.artifactRef` 的 ModelArtifact 身份写入，缓存绑定由 `infersvc` 算子原生完成，不再拆分 `ModelRoute`/`TokenRateLimitPolicy`/`LoRABinding`；仅 `:rollout` 的 RL 权重同步仍创建伴生 `RolloutChannel`。
- **诊断与用量**：聚合工作负载 Conditions、Kueue `Workload`、Pod 状态与 Warning `Event`；汇总多维 `ResourceUsage` 与请求幂等摘要。

## 3. 分域 Server-Side Apply（`apiserver/ssa`）

网关使用三个独立 `fieldManager` 划分字段所有权，确保改配时清理旧规格残留且不覆盖用户或算子字段：

| `fieldManager` | 管理的字段 | 作用 |
| --- | --- | --- |
| `kp-apiserver-core` | 镜像、命令、环境变量、自定义挂载、网关标签与注解 | 锁定用户意图，不触碰算子控制器维护的运行时字段 |
| `kp-apiserver-instancetype` | `spec.instanceTypeRef` 或显式 `resources`（二选一）、ResourcePool 的 `nodeSelector`/`tolerations`、推理 `topology` | 算力规格由算子从 flavor 解析；`:resize` 只重新 Apply 本 manager 的字段，ref 与显式 resources 互相清除，不留降配残留 |
| `kp-apiserver-projection` | `FileServer/default` 单例与一次性遗留挂载清理、`SSHRoute`、`HTTPRoute`/`GRPCRoute`、`DevBoxCommit`、`ImagePrewarm`、`RolloutChannel` | 按主资源最新状态全量重算，幂等覆盖伴生资源 |

伴生资源通过 `ownerReferences` 指向主资源，且 `controller: false`、`blockOwnerDeletion: false`：主资源删除由 Kubernetes GC 级联回收，同时不与算子控制器争夺 owner 语义；规格不再需要某个伴生对象时由协调器删除。

## 4. 缓存与 8 跳 Pod 拓扑（`apiserver/cache`）

缓存层基于 `client-go/dynamic/dynamicinformer` 建立本地索引，覆盖核心资源（`Namespace`、`Pod`、`Service`、`PersistentVolumeClaim`、`Event`、`Node`、`ConfigMap`）、只读 `storage.k8s.io/v1` `StorageClass`，工作负载中间层（`ReplicaSet`、`StatefulSet`、`Deployment`、`Job`），以及发现到的 `*.scclabs.dev`、`apps`、`batch`、`kueue.x-k8s.io`、`trainer.kubeflow.org`、`jobset.x-k8s.io`、`leaderworkerset.x-k8s.io`、`gateway.networking.k8s.io`、`networking.k8s.io`。

缓存额外维护 `UID -> []ChildObject` 归属邻接表，沿 `ownerReferences` 最多遍历 **8 跳**，直接在内存中解析分布式工作负载（如 `TrainTask -> TrainJob -> JobSet -> Job -> Pod`、`InferenceService -> LeaderWorkerSet / Deployment -> StatefulSet / ReplicaSet -> Pod`、`TrainTaskGroup`、`BenchmarkSuite`），结合 `?pod=`/`?rank=`/`?replica=` 与 `rank`/`replica`/`role` 标签选定目标 Pod 驱动 `:logs`、`:exec` 与 `:diagnose`。

## 5. Lease 自愈协调器（`apiserver/reconciler`）

网关内嵌轻量协调循环，通过 `coordination.k8s.io/v1` 的 `Lease/kp-apiserver-reconciler` 选主（Informer 事件 250ms 去抖 + 60s 周期巡检兜底），多副本下仅 Leader 执行补齐收敛：

1. **托管文件服务**：仅在需要时确保 `FileServer/default` 单例存在，且不写 `spec.volumeMounts`——挂载集合由 fileserver 算子自动发现。历史上由网关写入的显式挂载在下一次卷写操作时清空一次；周期巡检不再写 `FileServer`。
2. **DevBox 访问面**：按集群能力与 `api.devbox.*` 配置补齐或清理 `SSHRoute`、`HTTPRoute`/`GRPCRoute`，并维护 `sshgw-identity` 公钥合并。
3. **镜像预热**：带 `kubeport.scclabs.dev/prewarm=true` 的 `ImageBuild` 进入 `Succeeded` 后幂等创建集群级 `ImagePrewarm`。只在协调器 Leader 上执行，读接口不触发任何写入。
4. **推理**：不再有伴生资源需要收敛；`routing`/`rateLimit`/`loras` 与 `instanceTypeRef` 由编译器直接写入 `InferenceService.spec`。

## 6. 能力矩阵（`GET /v1/capabilities`）

接口返回 `modules`（算子可用性）、`features`（端点可用性，含 `storageClasses`）与 `defaults`（默认存储类、共享存储类、回收站保留期、镜像仓库、Gateway API 域名/端口、SSH 网关、DevBox rootDisk 默认值、HTTP 开关与父网关），`kpctl` 与 MCP 据此裁剪命令与工具。共享存储类只会自动选中真实支持 `ReadWriteMany` 的类；不存在时保持为空，新建卷按块存储（RWO）处理并默认不暴露到 FileServer。

| 模块 | 探测依据 | 启用时的编排行为 | 缺失时的降级 |
| --- | --- | --- | --- |
| `workspace` | `Workspace` / `InstanceType` | 按名展开 `InstanceType`，计算可调度槽位，注入 Kueue 队列 | 需显式传入 `resources: {cpu, memory, gpus}`，基于原生 `Namespace` 运行 |
| `devbox` | `DevBox` | 开发机编排、`:resize`/启停/提交，联动 `sshgw` 与 Gateway API 访问面 | `devboxes` 不可用（`501 CAPABILITY_DISABLED`） |
| `fileserver` | `FileServer` | 卷写操作时确保 `FileServer/default` 单例存在（不写挂载），开放 `:file-session` WebDAV | 仍管理 PVC 生命周期；`:file-session` 返回 `CAPABILITY_DISABLED` |
| `voltrash` | `workspace-platform` 中 `trashRetention` | `DELETE /volumes/{name}` 默认软删进入回收站，支持 `:restore` | 先从 `FileServer` 卸载，再直接物理删除 PVC |
| `sshgw` | `SSHRoute` | 含公钥的 `DevBox` 自动派生 `SSHRoute` 并合成 SSH 命令 | 不生成路由，保留 `:exec`、`:logs` 与集群内 Service 访问 |
| `modelhub` | `ModelCache` / `ModelArtifact` | `TrainTask`、`InferenceService` 支持 `modelMounts` 只读挂载；`DevBox` 统一通过 `volumes` 挂载 PVC | 禁用 `modelMounts`，改用 `volumes` 挂载已有 PVC |
| `imgbuild` | `ImageBuild` | 集群内无根 BuildKit 构建，可联动 `ImagePrewarm` | `imagebuilds` 领域不可用（`501 CAPABILITY_DISABLED`） |
| `trainjob` | `TrainTask` | 分布式训练、超参扫描与基准压测 | `traintasks` / `traintaskgroups` / `benchmarks` 不可用 |
| `infersvc` | `InferenceService` | 主负载与 `routing`/`rateLimit`/`loras`/`instanceTypeRef` 原生字段编排 | `inferenceservices` 不可用 |
| `metering` | `ResourceUsage` / `ResourceMeter` | `/usage` 用量汇总 | 用量接口返回 `CAPABILITY_DISABLED` |
| `kueue` / `trainer` / `jobset` / `lws` / `gateway` | 对应上游 API Group | 诊断读取排队状态；训练/推理/路由按上游原语编排 | 相关诊断与投影能力自动省略 |

## 7. 元数据契约（`pkg/wellknown`）

网关全部编排与幂等状态仅持久化于 Kubernetes 标签与注解：

| 常量 | 键 | 用途 |
| --- | --- | --- |
| `LabelManagedBy` | `kubeport.scclabs.dev/managed-by` | 标识网关托管的领域资源 |
| `LabelInstanceType` / `LabelResourcePool` | `kubeport.scclabs.dev/instance-type` / `resource-pool` | 记录展开前的算力规格与关联资源池 |
| `LabelVolumeState` / `LabelVolumeRole` | `kubeport.scclabs.dev/volume-state` / `volume-role` | 卷状态（`Active`/`Trashed`）与角色（`data`/`rootdisk`/`modelcache`） |
| `LabelParentKind` / `LabelParentName` | `kubeport.scclabs.dev/parent-*` | 伴生资源归属主资源 |
| `LabelFileServerIgnore` | `fileserver.scclabs.dev/ignore` | 阻止已软删卷继续挂载 |
| `LabelDefaultFileServerExpose` | `kubeport.scclabs.dev/expose-fileserver` | 卷是否暴露到托管 `FileServer`（RWO 卷默认 `false`） |
| `AnnotationIdempotencyKey` / `Hash` | `kubeport.scclabs.dev/idempotency-*` | 跨副本 `Idempotency-Key` 与请求 SHA-256 摘要 |
| `AnnotationParentGen` | `kubeport.scclabs.dev/parent-generation` | 伴生资源代际对齐 |
| `AnnotationTrashedAt` / `TrashRetention` | `voltrash.scclabs.dev/*` | 回收站软删时间戳与保留期 |
| `AnnotationExternalLabels` | `kubeport.scclabs.dev/external-labels` | 上游业务标签透传 |

安全边界与接口端点详见 [安全与鉴权模型](./security.md) 与 [REST API 集成参考](./api-reference.md)。
