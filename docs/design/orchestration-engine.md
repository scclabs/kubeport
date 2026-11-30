# KubePort 领域编排引擎设计

`kp-apiserver` 在零外部数据库、零编译期算子代码依赖的前提下，把 `kpctl` / MCP / REST 调用方的高层意图编译为多个 Kubernetes 对象的声明式写入，并把底层算子状态反向投影为强类型视图。本文描述该编排引擎的当前实现。

## 1. 总体数据流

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

- **写入路径**：校验请求后，编译器读取缓存中的 `InstanceType`、`PVC`、`ModelCache`、`Workspace` 与平台默认配置，产出确定性的对象集合；SSA 执行器按字段所有权分别写入主资源与伴生资源。
- **读取路径**：列表与详情视图由缓存对象经投影函数聚合，不依赖逐对象实时 GET；需要强一致时使用穿透读。
- **能力门控**：未安装的算子模块不会出现在 `/v1/capabilities`，对应领域能力按契约降级或返回 `501 CAPABILITY_DISABLED`。
- **唯一契约**：网关只注册 `/v1/namespaces/{namespace}/...` 领域路由（`/v1/workspaces/{workspace}/...` 为兼容别名）；不提供动态 CRD 透传、通用集合 CRUD 或多文档 Apply，未注册路径统一返回结构化 `404 NOT_FOUND`。

## 2. 纯函数编译器（`pkg/domain/compiler`）

编译器包零 IO、零网络、零 Kubernetes 客户端依赖，输入为请求 DTO 与只读依赖快照，输出为待 Apply 的对象集合和视图投影结果。所有跨算子换算、默认值补全与伴生资源合成都在这里完成，因此可做毫秒级表驱动单测。

| 文件 | 职责 |
| --- | --- |
| `instancetype.go` | 解析 `InstanceType` 规格，按节点可分配量计算实时可调度槽位 |
| `volume.go` | PVC 创建、软删 / 恢复补丁，托管 `FileServer.spec.volumeMounts` 全量派生 |
| `devbox.go` / `devbox_access.go` | DevBox 规格展开、挂载校验、`SSHRoute` 与 `HTTPRoute`/`GRPCRoute`/`Ingress` 投影、SSH 访问视图合成 |
| `sshkeys.go` | 校验并规范化调用方显式传入的 SSH 公钥 |
| `imagebuild.go` | 镜像构建配方转换与默认仓库补全 |
| `model.go` | `ModelCache` 挂载解析与 `ModelExport` 构造 |
| `train.go` | `TrainTask` / `TrainTaskGroup` / `BenchmarkSuite` 规格展开与视图聚合 |
| `infer.go` | `InferenceService` 与 `ModelRoute`、`TokenRateLimitPolicy`、`LoRABinding` 的合成与清理 |
| `diagnose.go` | 聚合 Conditions、Kueue `Workload`、Pod 状态与 Warning `Event` |
| `usage.go` / `idempotency.go` | 用量汇总与请求摘要 |

编译器不感知集群中实际安装了哪些算子；是否需要某个可选模块由处理器在调用前通过能力探测决定。

## 3. 分域 Server-Side Apply（`apiserver/ssa`）

跨资源改配的核心问题是：重新展开算力规格时，如何清除旧规格残留字段，同时不覆盖用户字段或算子控制器字段。网关用三个独立 `fieldManager` 划分字段所有权：

| `fieldManager` | 管理的字段 | 作用 |
| --- | --- | --- |
| `kp-apiserver-core` | 用户显式声明的业务字段：镜像、命令、环境变量、自定义挂载、网关标签与注解 | 锁定用户意图，不触碰算子控制器维护的运行时字段 |
| `kp-apiserver-instancetype` | 由 `InstanceType` 展开的算力与调度字段：CPU、内存、GPU、`shmRatio`、RDMA 等扩展设备、`nodeSelector`、`tolerations` | 改配时以同一 manager 重新 Apply，Kubernetes 原子移除旧规格残留（例如 GPU→CPU 降配） |
| `kp-apiserver-projection` | 网关派生的伴生资源：`FileServer/default` 挂载清单、`SSHRoute`、`HTTPRoute`/`GRPCRoute`/`Ingress`、`ModelRoute`、`TokenRateLimitPolicy`、`LoRABinding`、`DevBoxCommit`、`ImagePrewarm` | 任意时刻按主资源最新状态全量重算，幂等覆盖伴生资源 |

伴生资源通过 `ownerReferences` 指向主资源，且 `controller: false`、`blockOwnerDeletion: false`：主资源删除由 Kubernetes GC 级联回收，同时不与算子控制器争夺 owner 语义。主资源规格不再需要某个伴生对象时，协调器会删除对应对象。

## 4. 缓存与 N 跳 Pod 拓扑（`apiserver/cache`）

缓存层基于 `client-go/dynamic/dynamicinformer`，为以下 GVR 建立本地索引：

- 核心资源：`Namespace`、`Pod`、`Service`、`PersistentVolumeClaim`、`Event`、`Node`、`ConfigMap`；
- 工作负载中间层：`ReplicaSet`、`StatefulSet`、`Deployment`、`Job`；
- 发现到的 `*.scclabs.dev` CRD，以及 `apps`、`batch`、`kueue.x-k8s.io`、`trainer.kubeflow.org`、`jobset.x-k8s.io`、`leaderworkerset.x-k8s.io`、`gateway.networking.k8s.io`、`networking.k8s.io`。

缓存额外维护 `UID -> []ChildObject` 的归属邻接表，沿 `ownerReferences` 最多遍历 8 跳。因此 `:logs`、`:exec` 与 `:diagnose` 可以在内存中定位分布式工作负载的目标 Pod，覆盖：

- `TrainTask -> TrainJob -> JobSet -> Job -> Pod`
- `InferenceService -> LeaderWorkerSet / Deployment -> ReplicaSet / StatefulSet -> Pod`
- `TrainTaskGroup -> ...`、`BenchmarkSuite -> ...` 等多角色链路

`?pod=`、`?rank=`、`?replica=` 与 `rank` / `replica` / `role` 标签共同参与 Pod 选择。`ListFresh` / `GetFresh` 在需要越过 Watch 延迟时直接穿透 `kube-apiserver` 读取。

## 5. Lease 选主自愈协调器（`apiserver/reconciler`）

HTTP 请求链路上的多对象写入可能在任意一步中断。网关进程内嵌轻量协调循环（不引入 `controller-runtime`），由 `coordination.k8s.io/v1` 的 `Lease/kp-apiserver-reconciler` 选主，多副本部署时只有一个副本执行补齐写操作。Informer 事件以 250ms 去抖触发，另有 60 秒周期巡检兜底。

当前收敛规则：

1. **托管文件服务**：扫描命名空间内活跃 PVC，排除删除中、已软删（`kubeport.scclabs.dev/volume-state=Trashed` 或 `voltrash.scclabs.dev/*` 标记）及 `rootdisk` 等内部卷，生成确定性排序的 `FileServer/default.spec.volumeMounts`；活跃卷为 0 时清空挂载列表以触发闲置缩容。
2. **DevBox 访问面**：按集群能力与 `api.devbox.*` 配置投影 `SSHRoute` 与 `HTTPRoute`/`GRPCRoute` 或 `Ingress`，补齐缺失或代际落后的伴生对象，并清理规格已不再需要的路由；同时维护 `sshgw-identity` 公钥合并。
3. **推理伴生资源**：校验带 `kubeport.scclabs.dev/managed-by=kp-apiserver` 的 `InferenceService`，在伴生 `ModelRoute`、`TokenRateLimitPolicy`、`LoRABinding` 缺失或代际落后时重跑编译器补齐。

## 6. 能力矩阵

`GET /v1/capabilities` 返回三部分：`modules`（算子模块是否可用）、`features`（领域端点是否可用）与 `defaults`（默认存储类、共享存储类、回收站保留期、镜像仓库、Ingress 域名/端口、SSH 网关与 DevBox 访问默认值）。`kpctl` 与 MCP 服务端据此裁剪命令与工具。

| 模块 | 探测依据 | 启用时的编排行为 | 缺失时的降级 |
| --- | --- | --- | --- |
| `workspace` | `Workspace` / `InstanceType` | 按名展开 `InstanceType`，计算可调度槽位，注入 Kueue 队列 | 工作负载需显式传入 `resources: {cpu, memory, gpus}`，基于原生 `Namespace` 运行 |
| `fileserver` | `FileServer` | `Volume` 创建/软删/恢复自动同步 `FileServer/default`，开放 `:file-session` WebDAV 传输 | 仍管理 PVC 生命周期；`:file-session` 返回 `CAPABILITY_DISABLED` |
| `voltrash` | 系统命名空间 `workspace-platform` 配置中的 `trashRetention` | `DELETE /volumes/{name}` 默认软删进入回收站，支持 `:restore` | 先从 `FileServer` 卸载，再直接物理删除 PVC |
| `sshgw` | `SSHRoute` | 含公钥的 `DevBox` 自动派生 `SSHRoute`，详情返回即用 SSH 命令 | 不生成路由，保留 `exec`、日志与集群内 Service 访问 |
| `modelhub` | `ModelCache` / `ModelArtifact` | `DevBox`、`TrainTask`、`InferenceService` 支持 `modelMounts` 零拷贝只读 `subPath` 挂载 | 禁用 `modelMounts`，改用 `volumes` 挂载已有 PVC |
| `imgbuild` | `ImageBuild` | 集群内无根 BuildKit 构建，可联动 `ImagePrewarm` | `imagebuilds` 领域不可用 |
| `trainjob` | `TrainTask` | 分布式训练、超参扫描与基准压测 | `traintasks` / `traintaskgroups` / `benchmarks` 不可用 |
| `infersvc` | `InferenceService` | 主推理工作负载 + 路由 + 限流 + LoRA 五合一编排 | `inferenceservices` 不可用 |
| `metering` | `ResourceUsage` / `ResourceMeter` | `/usage` 用量汇总 | 用量接口返回 `CAPABILITY_DISABLED` |
| `kueue` / `trainer` / `jobset` / `lws` / `gateway` | 对应上游 API Group | 诊断可读取排队状态；训练/推理/路由按上游原语编排 | 相关诊断与投影能力自动省略 |

## 7. 元数据契约（`pkg/wellknown`）

编排状态只写入 Kubernetes 对象标签与注解，不引入外部数据库：

| 常量 | 键 | 用途 |
| --- | --- | --- |
| `LabelManagedBy` | `kubeport.scclabs.dev/managed-by` | 标识网关托管的领域资源 |
| `LabelInstanceType` | `kubeport.scclabs.dev/instance-type` | 记录展开前的 `InstanceType` 名称 |
| `LabelResourcePool` | `kubeport.scclabs.dev/resource-pool` | 记录关联 `ResourcePool` |
| `LabelVolumeState` | `kubeport.scclabs.dev/volume-state` | `Active` / `Trashed` |
| `LabelVolumeRole` | `kubeport.scclabs.dev/volume-role` | `data` / `rootdisk` / `modelcache` |
| `LabelParentKind` / `LabelParentName` | `kubeport.scclabs.dev/parent-*` | 伴生资源归属主资源 |
| `LabelFileServerIgnore` | `fileserver.scclabs.dev/ignore` | 阻止已软删卷继续挂载 |
| `AnnotationIdempotencyKey` / `AnnotationIdempotencyHash` | `kubeport.scclabs.dev/idempotency-*` | 跨副本幂等键与请求摘要 |
| `AnnotationParentGen` | `kubeport.scclabs.dev/parent-generation` | 伴生资源代际对齐 |
| `AnnotationTrashedAt` / `AnnotationTrashRetention` | `voltrash.scclabs.dev/*` | 回收站保留期 |
| `AnnotationExternalLabels` | `kubeport.scclabs.dev/external-labels` | 上游业务标签透传 |
| `FieldManagerCore` / `FieldManagerInstanceType` / `FieldManagerProjection` | `kp-apiserver-core` / `kp-apiserver-instancetype` / `kp-apiserver-projection` | 分域 SSA 字段所有权 |

## 8. 无状态幂等与请求一致性

- **注解态幂等**：`POST` 携带 `Idempotency-Key` 时，网关把 `{key, sha256(body), timestamp}` 写入目标主资源 annotation。相同 Key 且请求体一致返回 `200 OK` 与 `X-Idempotency-Replayed: true`；Key 相同但摘要不同返回 `409 IDEMPOTENCY_CONFLICT`；目标已存在且无该 Key 返回 `409 ALREADY_EXISTS`。状态随对象持久化，多副本天然一致。
- **目标集群一致性**：`?cluster=` 或 `X-Kubeport-Cluster` 与网关 `--cluster-name` 不一致时直接拒绝。
- **命名空间存在性**：命名空间写入与领域查询前校验目标 `Namespace` 存在且未被禁用。
- **无裸 Pod 写入**：网关不提供创建、Patch 或删除裸 `Pod` 的路径；排障统一走领域工作负载的 `:logs`、`:exec`、`:diagnose`。

## 9. 领域 API 语义

| 领域 | 主资源 | 网关组合行为 |
| --- | --- | --- |
| Workspace / InstanceType | `Workspace`、`InstanceType` | 开户初始化、规格目录与实时可调度槽位 |
| Volume | `PVC` | 软删/恢复、`FileServer/default` 同步、`:expand`、`:file-session` STS |
| DevBox | `DevBox` | 规格展开、卷与模型挂载、`SSHRoute` / HTTP 路由投影、电源与提交动作 |
| ImageBuild | `ImageBuild` | Dockerfile / Git / `baseImage + script` 构建，可选 `ImagePrewarm` |
| Model | `ModelArtifact`、`ModelCache`、`ModelExport` | 注册、预热、训练产出一键导出 |
| TrainTask / Group / Benchmark | `TrainTask`、`TrainTaskGroup`、`BenchmarkSuite` | Worker 规格展开、队列注入、多跳日志与执行 |
| InferenceService | `InferenceService` | 主负载 + `ModelRoute`、`TokenRateLimitPolicy`、`LoRABinding` 五合一 |
| Usage / Diagnose | `ResourceUsage` 与工作负载状态 | 用量汇总与 4 维排障聚合 |

完整路径与动作端点见 [REST API 集成参考](../deployment/api-integration-reference.md)。

## 10. 仓库边界

- `pkg/`：无状态公共库。`pkg/domain/...` 为纯函数包，禁止导入 `k8s.io/client-go`、`net/http`、`os/exec`、`apiserver/` 与 `cli/`。
- `apiserver/`：HTTP 网关、缓存、SSA、协调器与领域处理器，禁止导入 `cli/` 或 `sigs.k8s.io/controller-runtime`。
- `cli/`：`kpctl` 与 MCP 客户端。
- `charts/kubeport/`：伞状 Helm Chart，聚合 `kp-apiserver` 与 10 个可独立开关的算子 Subchart。
- `test/boundary` 与 `depguard` 强制上述导入边界；`test/integration` 使用 Stateful Fake K8s 验证组合与降级路径。
