# KubePort 方案 C（算子面内聚 + 瘦网关）完整落地规划

> 本文档面向 **内部平台（Internal Platform）** 作为核心调用方的场景，定义 KubePort 从「全量领域聚合 CRUD 网关」向「**算子面内聚 + 原生 CRD 直写 + 瘦旁路网关**」演进的完整目标架构、模块设计、分阶段实施路线图与验收门禁。
>
> **当前状态（2026-12-01 — 瘦网关改造已完成）**：已彻底完成去业务逻辑重构，移除全部领域写/读翻译视图、`pkg/domain/compiler` 业务编译器、`apiserver/reconciler`（含 Lease 选主与 `sshgw-identity` Secret 读取）、`apiserver/ssa` 与 `apiserver/deprecation`。`/v1/k8s/...` 白名单零翻译透传默认开启（覆盖全部 11 个子项目 CRD 及 PVC 读写），`kp-apiserver` 收敛为纯无状态管理/鉴权/目录/计量/排障网关，`kpctl` 与 MCP 同步收窄为运维/排障工具箱。下文保留作为演进背景与历史决策记录。

---

## 1. 背景、现状痛点与演进目标

### 1.1 核心痛点：双层翻译税与变更漏点扩散

在调用方是**内部平台**（内部平台自身已拥有面向终端用户的业务模型、多集群控制面与编排数据库）的架构下，当前 KubePort 实际上制造了**两层冗余翻译**：

```text
内部平台业务模型 ──(翻译层 1)──▶ kubeport Domain DTO ──(翻译层 2)──▶ 10 个 *.scclabs.dev 子项目 CRD
```

每次子项目 CRD 新增、调整或下线字段，kubeport 侧几乎都要同步修改 **DTO、OpenAPI Schema、纯函数编译器、视图投影器、Handler、Reconciler、Informer/Capabilities、CLI、MCP、Helm RBAC/Values** 等多个平行位置（如近期提交 `0ad10ed` 修改 23 个文件、`33898b1` 修改 31 个文件、`e208415` 修改 27 个文件），极易出现漏改。

结合当前仓库代码审计，以下已定位的真实漏点可直观印证这一结构性风险（同时作为 **Phase 0 现状止血清单**）。

> **已全部修复（随 0.3.2 发布）**：下表保留为演进动因的历史记录，描述的是修复前的状态。

| 漏点类别 | 当前仓库真实位置 | 具体表现与风险 |
| --- | --- | --- |
| **DTO 死字段** | [`pkg/domain/v1/types.go`](../pkg/domain/v1/types.go) | `ModelRegisterRequest.Description`、`TrainTaskCreateRequest.Preemptible`、`InferenceRouteSpec.RequireAuth` 已定义在请求 DTO 中但未写入对应 CR；`InferenceCreateRequest.WorkersPerReplica` 仅在 [`apiserver/handlers/infer.go`](../apiserver/handlers/infer.go) 校验卷副本数时读取，未编入 `InferenceService` CR。 |
| **Patch 回填漏字段 + SSA 抹除** | [`apiserver/handlers/infer.go`](../apiserver/handlers/infer.go) | `hydrateInferenceRequest` 仅从现有 `InferenceService` 回填 6 个字段（`Name`/`DisplayName`/`Engine`/`Image`/`InstanceType`/`Replicas`）及 companion snapshot（`Route`/`RateLimit`/`LoRAAdapters`）；执行 `PATCH` 后使用 `Force: true` 的 `ApplyCore` / `ApplyInstanceType` 写入，会抹掉原有的 `extraArgs`、`env`、`volumes`、`modelMounts`、`autoscaling`、`queueName`、`tp`/`pp`、`externalLabels` 等字段。 |
| **OpenAPI 文档与契约漂移** | [`pkg/domain/v1/openapi_schema.go`](../pkg/domain/v1/openapi_schema.go)<br>[`apiserver/api/openapi_domain.go`](../apiserver/api/openapi_domain.go) | 1. `structSchema` 调用 `describeField(t.Name(), f.Name)` 传入 PascalCase 字段名去查询 camelCase 键的 `commonFieldDescriptions` / `fieldDescriptions`，导致 120+ 条字段描述全部未命中；<br>2. `/v1/namespaces/{namespace}/inferenceservices/{name}:rollout` 的 `200` 响应错误引用了 `VolumeView` 与 `"Expanded Volume."`。 |
| **MCP / CLI 与服务端不同步** | [`cli/mcp/mcp.go`](../cli/mcp/mcp.go)<br>[`cli/cmd/volume.go`](../cli/cmd/volume.go) | 1. `kp_workload_diagnose` 工具 Schema 声明支持 `TrainTaskGroup` 与 `BenchmarkSuite`，但 `callWorkloadDiagnose` 路由映射表遗漏了这两种资源；<br>2. `kpctl volume create` 未检查 `Flags().Changed("expose")`，即使用户选择默认 RWO 存储类也会固定传递 `exposeInFileServer=true`。 |
| **逻辑与元数据常量散落** | [`apiserver/handlers/workspaces.go`](../apiserver/handlers/workspaces.go)<br>[`apiserver/handlers/devboxes.go`](../apiserver/handlers/devboxes.go)<br>[`apiserver/cache/store.go`](../apiserver/cache/store.go) | `Workspace` 的编译/投影逻辑不在 `pkg/domain/compiler/` 而嵌在 Handler 中；`"kubeport.scclabs.dev/ssh-cidrs"`、`"kubeport.scclabs.dev/parent-namespace"` 等注解键未收口到 [`pkg/wellknown/wellknown.go`](../pkg/wellknown/wellknown.go)；`Store.FeatureEnabled` 与 `Store.Capabilities` 平行维护两份探测规则。 |

### 1.2 演进目标

1. **消除中间层 CRD 翻译**：所有声明式 CRUD（Create / Update / Patch / Delete / Watch / 原生 Get & List）以 10 个子项目的原生 CRD OpenAPI Schema 为**唯一契约**，彻底移除单算子字段透传、DTO 回填与手写 `map[string]any` 编译。
2. **编排逻辑下沉至算子面（`kubectl` 与平台行为一致）**：把目前由网关代劳的跨资源联动（`FileServer` 挂载同步、`DevBox` 路由投影、`ImagePrewarm`）、算力展开（`InstanceType` + `ResourcePool`）和卷安全护栏（活跃挂载保护、RWO 互斥、系统卷保护）迁移到对应算子或集群内 `kp-controller`（Controller + Admission Webhook），确保无论是内部平台还是运维 `kubectl apply`，集群收敛行为 100% 一致。
3. **网关瘦身为稳定的高价值旁路**：`kp-apiserver` 只保留 Kubernetes 原生 API 做不到、或直接暴露给租户侧存在安全/拓扑复杂度风险的能力（能力探测、脱敏 `StorageClass` 目录、多卡碎片感知 `InstanceType` 实时槽位、8 跳 Owner 图 `:logs`/`:exec`/`:diagnose`、用量聚合、Ed25519 STS / JWKS / `/v1/auth/verify`）。
4. **保持既有系统红线不变**：
   - **无状态、零外部数据库**：全链路状态仅存在于 Kubernetes 资源、Label/Annotation 与内存 SharedInformer 缓存中。
   - **零算子 Go 代码依赖**：`kubeport` 主仓库 `go.mod` 继续保持不导入 10 个算子仓库的 Go API 模块，也不引入 `sigs.k8s.io/controller-runtime`（由 [`test/boundary/boundary_test.go`](../test/boundary/boundary_test.go) 与 [`.golangci.yml`](../.golangci.yml) 持续保障）。
   - **严禁暴露敏感资源与裸 `Pod` 写权限**：不授予 `secrets`（`sshgw-identity` 单名只读 `Role` 除外）、`rbac.authorization.k8s.io`、ClusterRole 修改权限，不提供创建/修改/删除裸 `Pod` 的路径。

### 1.3 非目标（Non-Goals）

- 本文档**不设计**外部多租户直接消费的通用 SaaS 公网门户 API（外部产品接口仍由内部平台统一承接）。
- 本文档**不要求**一步到位同时改造全部 10 个独立 Operator 仓库；未完成算子内聚的能力通过集群内 `kp-controller`（Reconciler + Webhook）平滑过渡。
- 本文档**不涉及**在落地规划阶段修改现有 Go 代码或 Helm 模板。

---

## 2. 方案 C 目标架构全景

### 2.1 整体拓扑

```text
                       ┌──────────────────────────────────────────────────┐
                       │               内部平台（业务控制面）               │
                       │  (业务模型 / 多集群路由 / 计费账单 / 平台控制台)    │
                       └───────────┬──────────────────────────┬───────────┘
                                   │                          │
        ① 声明式 CRUD（原生 CRD SSA）│                          │ ② 旁路聚合 / 运维排障 / STS
        模式 A：直连 kube-apiserver  │                          │    瘦 kp-apiserver (~8 类端点)
        模式 B：零翻译白名单反代     │                          │
                                   ▼                          ▼
                     ┌──────────────────────────┐   ┌────────────────────────────────┐
                     │      kube-apiserver      │◄──┤     瘦 kp-apiserver（无状态）     │
                     │ - CRD OpenAPI v3 强校验   │   │ - CRD Discovery (/v1/capabilities)│
                     │ - Mutating/Validating    │   │ - 脱敏 StorageClass & 实时槽位   │
                     └──────┬─────────────┬─────┘   │ - 8 跳 Owner 图 :logs/:exec/:diag │
                            │             │         │ - ResourceUsage 时间窗聚合       │
                 Admission  │             │ Watch   │ - Ed25519 STS / JWKS / verify  │
                 Webhook    │             │         └────────────────────────────────┘
                            ▼             ▼
          ┌───────────────────────────────────────┐   ┌──────────────────────────────┐
          │   集群内胶水层（cmd/kp-controller）     │   │  10 个自治 *.scclabs.dev 算子 │
          │   无外部 HTTP CRUD 接口，Lease 选主    │   │  (同组伴生资源优先算子内聚)   │
          │ - DevBoxAccessReconciler (SSH/HTTP路由)│   │  workspace / devbox / sshgw  │
          │ - ManagedFileServerReconciler (过渡)   │   │  fileserver / voltrash /     │
          │ - ImagePrewarmReconciler              │   │  imgbuild / modelhub /       │
          │ - Mutating Webhook: IT/ModelMount 展开 │   │  metering / trainjob /       │
          │ - Validating Webhook: 卷与存储安全护栏  │   │  infersvc                    │
          └───────────────────────────────────────┘   └──────────────────────────────┘
```

### 2.2 写通道两种接入模式对比

| 对比维度 | 模式 A：直连 `kube-apiserver`（推荐默认） | 模式 B：零翻译白名单透明反代 |
| --- | --- | --- |
| **调用路径** | 内部平台使用 Kubernetes Client（SSA）直连目标集群 `kube-apiserver` | 内部平台通过瘦 `kp-apiserver` 代理路径（如 `/v1/k8s/...`）访问 `kube-apiserver` |
| **适用网络拓扑** | 内部平台可直达各业务集群控制面（VPC 内网 / Hub-Spoke Tunnel） | 边缘集群、多租户隔离网段或只允许单 HTTP 入口访问的场景 |
| **字段翻译** | **零翻译**（直接使用 Subchart CRD Schema 生成的强类型客户端） | **零翻译**（网关不做 JSON 反序列化进 Go DTO，原样透传字节流） |
| **网关职责** | 不经过 `kp-apiserver` 写路径 | 仅校验 Bearer/JWT 身份、Namespace Scope、白名单 GVR、注入 `created-by` 审计注解 |
| **RBAC 与幂等** | 使用 `platform-client` 最小权限 SA（可选 Impersonation）+ 原生 SSA | 网关校验后再以 `platform-client` 或 Impersonated 身份透传 SSA 请求 |
| **演进建议** | 作为**最终稳态目标**；性能最好、无额外单点代理 | 作为跨网段限制或 Phase 2 灰度期间的兼容接入方式，**绝不引入字段映射** |

> **关键约束**：无论采用模式 A 还是模式 B，**都不允许再在 `kp-apiserver` 内恢复字段映射、结构体转换或 `AnnotationSpecSnapshot`**；CRD OpenAPI Schema 就是唯一的写契约。

---

## 3. 十个子项目与核心能力迁移映射矩阵

> 本节「目标归属」中由 `kp-controller` / Webhook 承接的部分因 D2=B 未实施；`infersvc` 伴生 CR、`workspacesNative` 双轨等描述已被 §5.2 的原生字段取代。实际现状以 §5 为准。

### 3.1 子项目与核心资源归属矩阵

| 子项目 / 核心资源 | 现有 kubeport 逻辑位置 | 方案 C 目标归属 | 内部平台写 / 动作方式 | 内部平台读 / 运维方式 |
| --- | --- | --- | --- | --- |
| **`workspace`**<br>`Workspace` / `ResourcePool` / `InstanceType` | [`apiserver/handlers/workspaces.go`](../apiserver/handlers/workspaces.go)<br>[`apiserver/handlers/instancetypes.go`](../apiserver/handlers/instancetypes.go)<br>[`pkg/domain/compiler/instancetype.go`](../pkg/domain/compiler/instancetype.go) | **写**：直写 `Workspace` CR（若 `workspace` 未安装，平台直接管理 `Namespace` + `ResourceQuota`）<br>**展开**：`kp-controller` Mutating Webhook / 各算子<br>**读槽位**：瘦 `kp-apiserver` | 直接 SSA `workspace.scclabs.dev/v1alpha1` `Workspace`；删掉 `workspacesNative` 双轨翻译 | 查 `Workspace` CR 状态；调用瘦网关 `GET /v1/[namespaces/{ns}/]instancetypes` 获取实时碎片感知可调度槽位 |
| **核心存储**<br>`PersistentVolumeClaim` / `StorageClass` | [`pkg/domain/compiler/volume.go`](../pkg/domain/compiler/volume.go)<br>[`pkg/domain/compiler/storageclass.go`](../pkg/domain/compiler/storageclass.go)<br>[`apiserver/handlers/volumes.go`](../apiserver/handlers/volumes.go) | **安全护栏**：`kp-controller` Validating Webhook（保护系统卷、禁删挂载中 PVC、RWO 互斥、扩容与 StoragePool 校验）<br>**目录脱敏**：瘦 `kp-apiserver` | 直接 SSA/Patch `v1` `PersistentVolumeClaim`；扩容量直接改 `spec.resources.requests.storage` | 调 `GET /v1/[namespaces/{ns}/]storageclasses` 获取脱敏存储目录；`:consumers` 查挂载；`:diagnose` 诊断 PVC |
| **`voltrash`** | [`pkg/domain/compiler/volume.go`](../pkg/domain/compiler/volume.go)<br>[`apiserver/handlers/volumes.go`](../apiserver/handlers/volumes.go) | **算子原生消费标准元数据** + Webhook 自动补全/校验标签 | 软删 = 给 PVC 打 `kubeport.scclabs.dev/volume-state=Trashed` + `fileserver.scclabs.dev/ignore=true` + `voltrash.scclabs.dev/*` 注解；恢复 = 清除上述注解与标签；硬删 = `DELETE PVC` | Watch PVC 标签/注解或读取 PVC 列表，由内部平台投影回收站状态 |
| **`fileserver`**<br>`FileServer` | [`apiserver/reconciler/reconciler.go`](../apiserver/reconciler/reconciler.go)<br>[`apiserver/handlers/volumes.go`](../apiserver/handlers/volumes.go) | **短期**：`kp-controller` `ManagedFileServerReconciler` 监听 PVC 自动同步 `FileServer/default`<br>**长期**：内聚到 `fileserver` 算子（按 Label Selector 自发现 RWX PVC）<br>**会话与令牌**：瘦 `kp-apiserver` | 无需平台写 `FileServer` CR；由 PVC 创建/软删/恢复事件自动收敛 | 调瘦网关 `POST /v1/namespaces/{ns}/volumes:file-session`（唤醒 `FileServer/default` 并签发 Ed25519 STS JWT） |
| **`devbox` + `sshgw` + Gateway API**<br>`DevBox` / `DevBoxCommit` / `ImagePrewarm` / `SSHRoute` / `HTTPRoute` / `GRPCRoute` | [`pkg/domain/compiler/devbox.go`](../pkg/domain/compiler/devbox.go)<br>[`pkg/domain/compiler/devbox_access.go`](../pkg/domain/compiler/devbox_access.go)<br>[`apiserver/handlers/devboxes.go`](../apiserver/handlers/devboxes.go)<br>[`apiserver/reconciler/devbox_access.go`](../apiserver/reconciler/devbox_access.go) | **跨算子路由联动**：`kp-controller` `DevBoxAccessReconciler`（投射 `SSHRoute`/`HTTPRoute`/`GRPCRoute`、合并 `sshgw-identity` 公钥、回写访问端点注解）<br>**默认 rootDisk & InstanceType 展开**：`kp-controller` Mutating Webhook（长期可由 `devbox` 算子吸收）<br>**排障**：瘦 `kp-apiserver` | 直接 SSA `DevBox` CR（`spec.instanceType` / `spec.resourcePool` 随 CR 提交）；<br>动作：Patch `spec.desiredState` (`Running`/`Stopped`)、Patch `devbox.scclabs.dev/action` (`restart=...`/`reset-rootdisk=...`)；<br>快照：直接创建 `DevBoxCommit` CR（可选创建 `ImagePrewarm` 或由注解触发） | 读 `DevBox` CR 的 `status.endpoints`（SSH 命令 + HTTP/gRPC URL；D3）；日志/命令/诊断走瘦网关 `:logs`/`:exec`/`:diagnose` |
| **`imgbuild`**<br>`ImageBuild` | [`pkg/domain/compiler/imagebuild.go`](../pkg/domain/compiler/imagebuild.go)<br>[`apiserver/handlers/imagebuilds.go`](../apiserver/handlers/imagebuilds.go) | **跨算子 Prewarm**：`kp-controller` `ImagePrewarmReconciler` 监听 `ImageBuild` `Succeeded` 且带 `kubeport.scclabs.dev/prewarm=true` 时创建 `ImagePrewarm`<br>**排障**：瘦 `kp-apiserver` | 直接 SSA `imgbuild.scclabs.dev/v1alpha1` `ImageBuild`（需要预热时附加 `kubeport.scclabs.dev/prewarm=true` 注解） | 读 `ImageBuild` CR（及关联 `ImagePrewarm`）；构建日志与诊断走瘦网关 `:logs`/`:exec`/`:diagnose` |
| **`modelhub`**<br>`ModelRepository` / `ModelArtifact` / `ModelCache` / `ModelExport` | [`pkg/domain/compiler/model.go`](../pkg/domain/compiler/model.go)<br>[`apiserver/handlers/models.go`](../apiserver/handlers/models.go) | **直接操作原生 CRD**；Validating Webhook 校验 `ModelExport` 不得引用 Trashed PVC | 登记：SSA `ModelArtifact`；<br>预热：SSA `ModelCache`；<br>导出：SSA `ModelExport`；<br>清理：Delete `ModelCache`/`ModelExport` | 内部平台 Watch/List 3 类 `modelhub` CR 自行在业务库聚合展示（或仅读单表状态） |
| **`trainjob`**<br>`TrainTask` / `TrainTaskGroup` / `BenchmarkSuite` | [`pkg/domain/compiler/train.go`](../pkg/domain/compiler/train.go)<br>[`apiserver/handlers/train.go`](../apiserver/handlers/train.go) | **短期**：`kp-controller` Mutating Webhook 展开 `InstanceType` + `ModelCache` 零拷贝挂载 + 默认 `queueName` + 保留环境变量校验<br>**长期**：由 `trainjob` 算子原生支持 `instanceTypeRef`/`modelMounts`<br>**排障**：瘦 `kp-apiserver` | 直接 SSA `TrainTask` / `TrainTaskGroup` / `BenchmarkSuite`；<br>停止：Patch `TrainTask` `spec.desiredState=Stopped` + `spec.suspend=true` | 读 CR 状态与子 `TrainTask` trials；跨 `TrainJob→JobSet→Job→Pod` 排障走瘦网关 `:logs`/`:exec`/`:diagnose` |
| **`infersvc`**<br>`InferenceService` / `ModelRoute` / `TokenRateLimitPolicy` / `LoRABinding` / `RolloutChannel` | [`pkg/domain/compiler/infer.go`](../pkg/domain/compiler/infer.go)<br>[`apiserver/handlers/infer.go`](../apiserver/handlers/infer.go) | **推荐目标**：由 `infersvc` 算子内聚根据 `InferenceService` 自动收敛伴生 `ModelRoute`/`TokenRateLimitPolicy`/`LoRABinding`，或由内部平台随 `ownerReferences` 一起 SSA 写入<br>**短期**：`kp-controller` Webhook 负责 `InstanceType` 与 `ModelCache` 挂载展开<br>**彻底删除**：网关 `AnnotationSpecSnapshot` 与 `hydrateInferenceRequest` | 直接 SSA `InferenceService`（及按需下发伴生 CR / `RolloutChannel`）；<br>扩缩容：Patch `spec.topology.replicas`；<br>启停：Patch `spec.desiredState`；<br>灰度：Patch `spec.rollout` + SSA `RolloutChannel` | 读 CR 状态；跨 `LWS`/`Deployment`→`StatefulSet`/`ReplicaSet`→`Pod` 排障走瘦网关 `:logs`/`:exec`/`:diagnose` |
| **`metering`**<br>`ResourceMeter` / `ResourceUsage` | [`pkg/domain/compiler/usage.go`](../pkg/domain/compiler/usage.go)<br>[`apiserver/handlers/usage.go`](../apiserver/handlers/usage.go) | **保留在瘦 `kp-apiserver`** | 集群只读计量资源，平台不写入 | 调用瘦网关 `GET /v1/namespaces/{ns}/usage?from=&to=&groupBy=` 按窗口聚合统计 |

### 3.2 `pkg/wellknown` 元数据契约调整清单

将当前分散在 Handler/Compiler/Reconciler 中的所有注解与标签键统一收口至 [`pkg/wellknown/wellknown.go`](../pkg/wellknown/wellknown.go)，并按方案 C 分类治理：

| 分类 | 常量 / 键名 | 用途说明 |
| --- | --- | --- |
| **保留核心契约** | `kubeport.scclabs.dev/managed-by`、`created-by`、`instance-type`、`resource-pool`、`volume-state`、`volume-role`、`expose-fileserver`、`parent-kind`、`parent-name`、`parent-generation`、`external.kubeport.scclabs.dev/<key>`（及 `voltrash.*`/`fileserver.*`/`devbox.*`/`kueue.*` 联动键） | 保持资源归属、软删回收站、FileServer 挂载、外部标签与审计语义跨组件一致 |
| **从各处收口并正式化** | `kubeport.scclabs.dev/ssh-cidrs`（原散落于 `devboxes.go`/`devbox_access.go`）<br>`kubeport.scclabs.dev/parent-namespace`（原散落于 `imagebuild.go`/`imagebuilds.go`）<br>`kubeport.scclabs.dev/prewarm`（原私有常量 `annotationPrewarm`）<br>`kubeport.scclabs.dev/runtime`（原私有常量 `annotationTrainRuntime`）<br>`kubeport.scclabs.dev/ssh-identity-key-hash`（原位于 `devbox_access.go`） | 消除裸字符串硬编码，成为内部平台与 `kp-controller` 之间的稳定信号契约 |
| **方案 C 新增** | `DevBox.status.endpoints`（JSON，由 `devbox` 算子写入；见 7.2）<br>`kubeport.scclabs.dev/model-mounts`（若 `TrainTask`/`InferenceService` CRD 尚未内聚该字段时的 Webhook 输入注解，算子原生支持后退场） | 1. 供内部平台直读 `DevBox` 合成后的 SSH / HTTP / gRPC 地址；<br>2. 在子算子 CRD 未修改前承载非原生挂载声明 |
| **随方案 C 废弃移除** | `kubeport.scclabs.dev/idempotency-key`、`kubeport.scclabs.dev/idempotency-hash`<br>`kubeport.scclabs.dev/spec-input`（`AnnotationSpecSnapshot`）<br>`kubeport.scclabs.dev/external-labels`（旧 JSON 形态）<br>`FieldManagerInstanceType`（split-SSA 降级专用 manager） | 幂等性由原生 SSA + `resourceVersion` 承担；`AnnotationSpecSnapshot` 与 split-SSA 随编排下沉一并退场 |

---

## 4. 核心模块详细设计

### 4.1 集群内胶水控制器与准入层（`cmd/kp-controller`）

> **D2=B：未实施。** 现阶段 DevBox 访问路由、FileServer 单例与 ImagePrewarm 仍由 `kp-apiserver` 内嵌协调器（Lease 选主）承担；卷与 Workspace 护栏留在 Domain API（D5）。本节仅作重启时的设计参考。

#### 设计原则
1. **严格区分「同算子内聚」与「跨算子胶水」**：
   - 同属一个 Operator 的职责（如 `fileserver` 自动 watch 带标签 PVC、`infersvc` 维护 `ModelRoute`/`TokenRateLimitPolicy`/`LoRABinding`）应优先在对应子项目演进中内聚，避免长期由外部胶水层代管；
   - 跨越不同生态算子的联动（`DevBox` ↔ `SSHRoute` / `HTTPRoute` / `GRPCRoute`、`ImageBuild` ↔ `ImagePrewarm`）保留在 `kp-controller`，维持 10 个子项目彼此零依赖的松耦合架构。
2. **延续轻量技术栈**：与现有 [`apiserver/reconciler`](../apiserver/reconciler/reconciler.go) 一致，直接基于 `client-go/dynamic`、`dynamicinformer` 与 `tools/leaderelection`（`Lease`）实现，**不引入 `sigs.k8s.io/controller-runtime`**，保持与仓库现有 `depguard` 与边界测试策略一致。
3. **只写伴生状态与受控注解，绝不与平台争夺用户 `spec` 字段所有权**：Webhook 在准入期完成默认值补全和资源展开；后台 Reconciler 仅使用独立 `fieldManager`（`kp-controller-projection`）操作伴生 CR 和输出注解。

#### 后台 Reconciler 清单（Lease 选主，Event 去抖 + 60s 周期巡检）

| Reconciler | 监听资源 | 收敛动作 | 退场条件 |
| --- | --- | --- | --- |
| **`DevBoxAccessReconciler`** | `DevBox`、`SSHRoute`、`HTTPRoute`、`GRPCRoute`、`SSHGateway`、`sshgw-identity` Secret | 1. 合并 `sshgw-identity` 公钥进 `DevBox` 投影字段；<br>2. 创建/更新/清理伴生 `SSHRoute`、`HTTPRoute`、`GRPCRoute`（`controller=false` `ownerReference`）；<br>3. 合成 SSH 命令与 HTTP/gRPC 公网 URL，回写至 `DevBox.status.endpoints`（D3；内容不变不触发更新） | 长期保留（跨 `devbox`、`sshgw`、`gateway-api` 三个独立生态） |
| **~~`ManagedFileServerReconciler`~~（已退场）** | `PersistentVolumeClaim`、`FileServer` | 原：过滤非系统/非软删/RWX 活跃数据 PVC，声明式收敛 `FileServer/default.spec.volumeMounts` | **已关闭**：`fileserver` 算子按标签自动发现挂载；网关只确保单例存在，周期巡检不再写 `FileServer`，遗留显式挂载在下一次卷写操作时清空一次 |
| **`ImagePrewarmReconciler`** | `ImageBuild`、`ImagePrewarm` | 监听带 `kubeport.scclabs.dev/prewarm=true` 且 `status.phase=Succeeded` 的 `ImageBuild`，幂等创建集群级 `ImagePrewarm` | 若 `imgbuild` 后续直接内置节点预热能力时可关闭 |

#### Admission Webhook 清单（运行于 `kp-controller` 同进程或独立 Webhook 服务）

1. **Mutating Webhook（按资源与特性开关渐进可关停）**：
   - **算力展开（`DevBox` / `TrainTask` / `TrainTaskGroup` / `BenchmarkSuite` / `InferenceService`）**：
     - 当提交对象声明了 `spec.instanceType`（或标签 `kubeport.scclabs.dev/instance-type`）时，从 Informer 缓存读取 `InstanceType` 与 `ResourcePool`，在准入阶段直接展开计算并覆写 `resources`、`gpuModel`/`gpuType`、`rdma`、`nodeSelector`、`tolerations`；
     - **解决降配残留的核心机制**：每次 `CREATE`/`UPDATE` 都基于目标 `InstanceType` + `ResourcePool` 重新计算上述受控路径并**显式清除旧规格遗留字段**（例如从 GPU 实例变更为 CPU 实例时，原子移除 `gpuModel`、`rdma` 与 GPU `toleration`），从而彻底淘汰网关侧的 `FieldManagerInstanceType` split-SSA。
   - **默认上下文补全**：
     - `TrainTask` / `BenchmarkSuite` / `InferenceService` 省略 `queueName` 时，从所属 `Workspace.status.localQueue` 自动注入；
     - `DevBox` 省略 `rootDisk.storageClassName`/`size` 时，按平台默认配置与 `InstanceType.systemDiskGiB` 补齐；
     - `PVC` 未显式设置 `kubeport.scclabs.dev/expose-fileserver` 时，结合 `StorageClass` 访问模式自动补全（RWO 默认 `false` + `fileserver.scclabs.dev/ignore=true`；RWX 默认 `true`）。
   - **模型挂载展开（过渡期）**：读取 `ModelCache.status.mountSpec`（`claimName` + `subPath`），将 `kubeport.scclabs.dev/model-mounts`（或对应 CRD 字段）注入工作负载存储列表。
2. **Validating Webhook（配合原生 `ValidatingAdmissionPolicy`，长期安全护栏）**：
   - **PVC 删除与状态保护**：
     - `DELETE PVC`：复用现有 `FindVolumeConsumers` 扫描活跃 `DevBox`/`TrainTask`/`InferenceService`/非 FileServer `Pod`，仍在挂载中则拒绝删除并返回可读消费方列表；
     - `UPDATE/DELETE PVC`：拦截带 `volume-role: rootdisk|modelcache` 的内部系统卷被租户直接篡改或误删。
   - **卷挂载合法性校验（`CREATE/UPDATE` 工作负载与 `PVC`）**：
     - 禁止挂载已软删（`IsTrashedPVC`）的 PVC；
     - 禁止 RWO 卷被多副本工作负载（`replicas > 1` / `workers > 1`）或同时被第二个活跃工作负载挂载；
     - 禁止非 `ReadWriteMany` 的 PVC 声明 `kubeport.scclabs.dev/expose-fileserver=true`；
     - 校验 `PVC.spec.storageClassName` 与 `DevBox.spec.rootDisk.storageClassName` 存在于 `Workspace.spec.storagePools` 允许列表且支持对应访问模式（`rootDisk` 必须支持 `ReadWriteOnce`）。
   - **PVC 扩容校验**：拒绝扩容已软删、非 `Bound` 阶段、底层 `StorageClass.allowVolumeExpansion=false` 或目标容量小于等于当前容量的请求。
   - **分布式训练保留字段与注入校验**：校验 `TrainTask` 环境变量命名与保留分布式变量冲突、校验 `ModelCache` 处于可用状态且引用路径不含 `..`。

#### Webhook 工程可靠性保障
- **命名空间豁免**：`namespaceSelector` 显式排除 `kube-system`、`kube-public`、`kube-node-lease` 及 `kubeport-system` 本身，防止平台核心组件被阻塞。
- **TLS 证书自动管理**：Helm Chart 支持 `cert-manager` 自动签发或 Helm 安装期自签名 CA + `Secret` 注入，避免手工运维证书过期。
- **分级超时与失败策略**：`timeoutSeconds` 设为 `5s`；核心安全校验（防误删挂载中 PVC、禁删系统卷）设为 `failurePolicy: Fail`；非关键默认值补全 Webhook 支持配置开关并在集群升级期间保持多副本 + `PodDisruptionBudget`。

---

### 4.2 瘦 `kp-apiserver` API 契约

#### 4.2.1 保留与精简后的端点全集

| 类别 | 方法与路径 | 说明与核心逻辑来源 |
| --- | --- | --- |
| **平台与健康** | `GET /healthz`<br>`GET /readyz`<br>`GET /v1/version`<br>`GET /v1/whoami`<br>`GET /v1/capabilities`<br>`GET /v1/openapi.json` | 探针、版本、调用方身份鉴权、运行时 CRD 能力探测与平台默认配置、瘦身后静态 OpenAPI 3.1 契约 |
| **概览只读** | `GET /v1/overview`<br>`GET /v1/namespaces/{ns}/overview` | 基于 Informer 缓存的集群与命名空间资源计数摘要（[`apiserver/queries.go`](../apiserver/queries.go)） |
| **脱敏与算力目录** | `GET /v1/instancetypes[/{name}]`<br>`GET /v1/namespaces/{ns}/instancetypes[/{name}]`<br>`GET /v1/storageclasses[/{name}]`<br>`GET /v1/namespaces/{ns}/storageclasses[/{name}]` | 1. 算力规格 + 基于全集群 `Node`/`Pod` 实时计算多卡碎片感知 `schedulableCount`；<br>2. 裁剪掉 CSI `parameters` 的安全存储目录（按 Workspace `storagePools` 过滤） |
| **计量聚合** | `GET /v1/namespaces/{ns}/usage` | 按时间窗与维度（`workload`/`kind`/`instanceType`）汇总 `ResourceUsage`（[`pkg/domain/compiler/usage.go`](../pkg/domain/compiler/usage.go)） |
| **8 跳拓扑排障与运维** | `GET /v1/namespaces/{ns}/{workload}/{name}:diagnose`<br>`GET /v1/namespaces/{ns}/{workload}/{name}:logs`<br>`POST /v1/namespaces/{ns}/{workload}/{name}:exec`<br>*(新增)* `GET /v1/namespaces/{ns}/volumes/{name}:consumers` | 1. 4 维诊断（Conditions + Kueue + Pods/CrashLog + Warning Events）；<br>2. 8 跳 Owner 图（[`apiserver/cache/ownergraph.go`](../apiserver/cache/ownergraph.go)）按 `pod`/`rank`/`replica`/`role` 定位容器执行 `:logs`/`:exec`；<br>3. `{workload}` 覆盖 `devboxes`、`traintasks`、`traintaskgroups`、`benchmarks`、`inferenceservices`、`imagebuilds`（以及 `volumes:diagnose`/`:consumers`） |
| **数据面 STS 与鉴权** | `GET /.well-known/jwks.json`<br>`POST /v1/sts/token`<br>`GET\|POST /v1/auth/verify`<br>`POST /v1/namespaces/{ns}/volumes:file-session` | 签发短期 Ed25519 STS JWT、公开 JWKS 公钥、Edge 网关前向鉴权、唤醒闲置 `FileServer/default` 并返回 WebDAV 会话 |
| *(仅模式 B 可选)*<br>**零翻译白名单反代** | `ANY /v1/k8s/apis/{group}/{version}/...`<br>`ANY /v1/k8s/api/v1/namespaces/{ns}/persistentvolumeclaims...` | **仅限内部平台无法直连 `kube-apiserver` 时开启**：严格校验白名单 GVR + Namespace 隔离 + 禁 `secrets`/`pods` 写 + 注入审计注解，**原样透传请求/响应字节流** |

#### 4.2.2 废弃并移除的端点与替代方式

| 原网关端点 | 原承担角色 | 方案 C 替代方式（内部平台直接操作原生 CRD） |
| --- | --- | --- |
| ~~`GET/POST/DELETE /v1/workspaces[/{name}]`~~ **D5：保留** | 创建/管理 `Workspace` CR（或降级管理 `Namespace`+`ResourceQuota`） | 原计划 SSA `workspaces`；D2=B 下 Namespace/ResourceQuota 编排无原生归宿，改为永久写端点 |
| ~~`GET/POST/DELETE /v1/namespaces/{ns}/volumes...`<br>`POST ...:restore` / `:expand`~~ **D5：保留** | PVC CRUD、软删回收站、恢复、扩容 | 原计划依赖 Validating Webhook；D2=B 冻结后改为永久写端点（见 §7.1 D5） |
| `GET/POST/DELETE /v1/namespaces/{ns}/devboxes...`<br>`POST ...:resize` / `:stop` / `:start` / `:restart` / `:reset-rootdisk` / `:commit` | DevBox CRUD、改配、启停、快照 | SSA/Patch/Delete `devbox.scclabs.dev/v1alpha1/devboxes`；`:resize` 直接 Patch `spec.instanceType`（Webhook 重算）；动作直接 Patch `spec.desiredState` / `devbox.scclabs.dev/action`；`:commit` 直接创建 `DevBoxCommit` CR |
| `GET/POST/DELETE /v1/namespaces/{ns}/imagebuilds...` | 构建任务 CRUD | SSA/Delete `imgbuild.scclabs.dev/v1alpha1/imagebuilds`（带 `prewarm=true` 注解时由 `kp-controller` 联动） |
| `GET/POST/DELETE /v1/namespaces/{ns}/models...`<br>`POST ...:cache` / `:export` | 模型登记、预热、导出 | 直接操作 `modelhub.scclabs.dev/v1alpha1` 的 `ModelArtifact`、`ModelCache`、`ModelExport` |
| `GET/POST/DELETE /v1/namespaces/{ns}/traintasks...`（`:stop`）<br>`traintaskgroups` / `benchmarks` | 训练/超参/压测 CRUD | 直接 SSA/Patch/Delete `trainjob.scclabs.dev/v1alpha1` 的 `TrainTask`、`TrainTaskGroup`、`BenchmarkSuite` |
| `GET/POST/PATCH/PUT/DELETE /v1/namespaces/{ns}/inferenceservices...`<br>`POST ...:scale` / `:suspend` / `:unsuspend` / `:rollout` | 5 合 1 推理编排、扩缩容、启停、灰度 | 直接 SSA/Patch/Delete `InferenceService`（及伴生 `ModelRoute`/`TokenRateLimitPolicy`/`LoRABinding`/`RolloutChannel`，或由 `infersvc` 算子自收敛） |

---

### 4.3 CRD 契约同步与内部平台 SDK 流水线

方案 C 下不再有网关 DTO 保护层，必须用自动化流水线把 **10 个 Subchart 的 CRD YAML** 变成内部平台侧的强类型编译期契约：

```text
charts/kubeport/Chart.lock (锁定 10 个子项目 OCI Chart 版本)
        │
        ▼  make sync-crds (CI 强校验不可漂移)
contracts/crds/<subchart>/*.yaml  (提取并归档全量 *.scclabs.dev CRD openAPIV3Schema)
        │
        ├──▶ CI Diff Gate：升级 Chart.yaml 时自动输出 CRD Breaking Change 报告
        │
        └──▶ 内部平台消费：生成 Go/TS 类型定义 & JSON Schema（直接用于 SSA 构造与校验）
```

**具体规范**：
1. **仓库新增 `make sync-crds` 与边界校验**：从 [`charts/kubeport/Chart.yaml`](../charts/kubeport/Chart.yaml) / [`Chart.lock`](../charts/kubeport/Chart.lock) 拉取子 Chart 解压提取所有 CRD YAML 存入 `contracts/crds/`；在 `test/boundary` 校验 `contracts/crds/` 存在且元数据与 `Chart.lock` 版本一致，**不引入任何算子 Go 代码依赖**。
2. **内部平台写操作统一契约**：
   - **SSA `fieldManager`**：内部平台统一使用固定管理器名称（如 `internal-platform`），写核心 `spec` 与用户元数据时附带 `Force: true`，不触碰算子 `status` 及 `kp-controller` 管理的投影注解；
   - **幂等重试**：使用 Kubernetes 原生 SSA（对同一意图重复 Apply 天然幂等）+ 可选 `resourceVersion` 乐观锁更新；
   - **伴生资源级联**：由内部平台主动创建的伴生资源统一挂接 `ownerReferences` 指向主 CR（`controller: false`、`blockOwnerDeletion: false`），删除主 CR 时由 Kubernetes GC 自动清理。

---

### 4.4 `kpctl` CLI、MCP、Helm Chart 与代码仓库结构演进

#### 4.4.1 `kpctl` 与 MCP 定位收窄

- **`kpctl` 保留（运维、排障、数据面工具箱）**：`version`、`capabilities`、`types`、`storageclass`、`usage`、`diagnose`、`logs`、`exec`、`auth`、`config`、`cluster status`、`devbox ssh|logs|exec`、`volume session|ls|cp|diagnose`（及保留阶段只读列表辅助命令）。
- **`kpctl` 移除**：删除所有领域资源的创建/修改/动作命令行封装（如 `devbox create|resize|commit|stop|start`、`infer deploy|scale|rollout`、`train submit|group|benchmark`、`image build`、`model cache|export`、`volume create|trash|restore|expand`），日常资源声明统一回归 `kubectl apply -f`。
- **`kpctl mcp` 精简**：保留与瘦网关对应的诊断、排障、能力探测与数据面工具（`kp_capabilities`、`kp_instancetypes_list`、`kp_storageclasses_list`、`kp_volume_transfer`、`kp_workload_diagnose`、`kp_workload_logs_exec`、`kp_usage_query`），移除写编排工具。

#### 4.4.2 Helm RBAC 三权分立设计（[`charts/kubeport`](../charts/kubeport/README.md)）

方案 C 落地后，`charts/kubeport/templates/` 将权限清晰拆分为三个最小权限主体（严格保留“严禁包含 `secrets` 泛权限或 `rbac.authorization.k8s.io`”的边界测试要求）：

| 主体 | ServiceAccount / 角色 | 权限边界 |
| --- | --- | --- |
| **1. `kp-apiserver`（瘦网关）** | `<release>-kp-apiserver` | **全部 10 个算子组及上游工作负载组降至只读**（`get`/`list`/`watch`）；核心 `pods/log` 只读、`pods/exec` 执行；仅保留 `FileServer/default` 的唤醒心跳 `patch` 权限；移除全部 18 个写资源权限。 |
| **2. `kp-controller`（胶水 + Webhook）** | `<release>-kp-controller` | 仅对**伴生投影资源**拥有写权限（`fileservers`、`sshroutes`、`httproutes`、`grpcroutes`、`imageprewarms`，以及 `devboxes` 受控投影补丁）；单命名空间只读 `Role` 读取 `sshgw-identity` Secret；`kubeport-system` `Lease` 选主权限；Webhook 注册与证书配置。 |
| **3. `platform-client`（供内部平台使用，可选渲染）** | `<release>-platform-client`（或引导文档/模板） | 精确授予白名单领域 CRD + `namespaces`/`persistentvolumeclaims`/`resourcequotas` 的写权限；**严格禁止** `secrets`、`nodes`、`rbac.authorization.k8s.io` 与裸 `pods` 写权限；可配合 `tenant-rbac.yaml` 执行 User Impersonation。 |

#### 4.4.3 仓库包结构收拢对比

| 路径 | 当前定位 | 方案 C 演进方向 |
| --- | --- | --- |
| `pkg/domain/v1` | 40+ 个全量读写 DTO + OpenAPI Schema | **大幅精简**：仅保留瘦网关响应 DTO（`CapabilitiesResponse`、`InstanceTypeView`、`StorageClassView`、`FileSession*`、`UsageQueryResponse`、`DiagnoseResponse` 等） |
| `pkg/domain/compiler` | 11 个纯函数编译/投影文件 | **移除**所有 `Compile*` 与 `*View` 转换（`devbox.go`、`infer.go`、`train.go`、`model.go`、`imagebuild.go` 等）；**保留并聚焦**纯函数计算核：`instancetype.go`、`storageclass.go`、`usage.go`、`diagnose.go`、`volume_consumers.go`（供 Webhook 与 `:consumers` 复用） |
| `apiserver/ssa` | 分权 SSA 执行器与注解幂等 | **精简/移除**：只保留 `kp-controller` 所需的轻量投影 Apply 与 `FileServer` 唤醒工具 |
| `apiserver/handlers` | 12 个领域的全量 CRUD 处理器 | **保留**只读/运维处理器（`instancetypes`、`storageclasses`、`usage`、`diagnose`、`:logs`、`:exec`、`volume:file-session`、`volume:consumers`），删除全部 CRUD 写分支 |
| `apiserver/reconciler` → `pkg/controller` / `cmd/kp-controller` | 内嵌在网关进程中的 Reconciler | **独立进程化**：从 `kp-apiserver` 剥离，补充 Mutating/Validating Webhook 服务，支持独立扩缩容与故障隔离 |
| `apiserver/discovery.go` & `cache/store.go` | CRD 探测与 Informer 缓存 | **保留并重构**：将 `FeatureEnabled` 与 `Capabilities` 合并为单张声明式能力映射表，消除双份重复定义 |
| `test/boundary` | 分层边界与 RBAC 校验 | **升级门禁**：新增 `contracts/crds/` 与 `Chart.lock` 一致性校验、瘦网关禁用写路径校验、`kp-apiserver` 零领域写 RBAC 校验 |

---

## 5. 分阶段实施路线图与验收门禁（Phase 0 ~ Phase 4）

采用**「先止血建契约 → 再下沉建双轨等价 → 分领域灰度切写 → 最后删废代码」**的四步渐进路线，确保任何阶段都可独立上线、可观测、可秒级回滚。

| 阶段 | 参考周期 | 核心目标与工作内容 | 退出验收门禁（Exit Criteria） | 回滚策略 |
| --- | --- | --- | --- | --- |
| **Phase 0**<br>立项拍板与现状止血 | 1 周 | 1. 完成第 7 章 4 项决策签字；<br>2. 新增 `make sync-crds` 流水线与 `contracts/crds/`；<br>3. 修复第 1.1 节列出的 5 类现存漏点并开启请求解码 `DisallowUnknownFields()`，保障过渡期线上行为准确。 | - `make sync-crds` 可从 `Chart.lock` 无人工干预提取全量 CRD；<br>- 现存死字段、`hydrateInferenceRequest`、OpenAPI 描述与 MCP 映射修复并覆盖单测；<br>- `make verify test lint` 全绿。 | 常规代码回滚，不影响线上流量 |
| **Phase 1**<br>执行面下沉与双轨等价验证 | 2~3 周 | 1. 新增 `cmd/kp-controller`，迁入 `DevBoxAccessReconciler`、`ManagedFileServerReconciler`、`ImagePrewarmReconciler` 并增加端点注解回写；<br>2. 实现并部署 Mutating Webhook（`InstanceType` 展开/降配清理、`ModelCache` 挂载、默认队列/rootDisk/label）与 Validating Webhook（PVC 删除/RWO/扩容/StoragePool）；<br>3. `charts/kubeport` 支持部署 `kp-controller` 与 Webhook 开关，并在本地禁用 `kp-apiserver` 内嵌 reconciler 避免双写冲突；<br>4. 推动 `fileserver` 与 `infersvc` 算子仓库排期启动同算子内聚能力。 | - 在 `test/integration` 与真实测试集群中验证：**同一份意图，通过 `kubectl apply` 原生 CRD 与通过旧 `kp-apiserver` POST 产生的 K8s 资源终态 100% 等价**；<br>- `DevBox` GPU→CPU 降配走原生 CRD Patch 无残留字段；<br>- 挂载中 PVC 删除、RWO 多挂载在 `kubectl delete/apply` 时被 Webhook 拦截。 | Helm 关闭 `kp-controller` 与 Webhook 开关，切回 `kp-apiserver` 内嵌 Reconciler |
| **Phase 2**<br>内部平台 SDK 接入与分领域灰度切换 | 3~4 周 | 1. 基于 `contracts/crds/` 为内部平台生成强类型 SDK 并发布 `platform-client` RBAC（或开启模式 B 白名单反代）；<br>2. 按**从简到繁**顺序逐领域把内部平台写路径切到原生 CRD：<br>  **批次 1**：`ImageBuild` → `ModelArtifact`/`ModelCache`/`ModelExport`<br>  **批次 2**：`TrainTask` → `TrainTaskGroup` → `BenchmarkSuite`<br>  **批次 3**：`Workspace` → `DevBox` → `InferenceService` → `Volume`<br>3. 内部平台对历史存量资源执行一次只读核对（补齐 `spec.instanceType` / 清理依赖 `AnnotationSpecSnapshot`）。 | - 每个领域切换前完成 1 周影子/灰度验证（对比旧通道写入结果）；<br>- 内部平台 `DevBox` 读写完全切换为读取 `DevBox` CR + `status.endpoints`；<br>- `kp-apiserver` 旧 CRUD 写接口 QPS 降为 0，仅剩 `:logs`/`:exec`/`:diagnose`、`instancetypes`、`storageclasses`、`usage`、STS 流量。 | 内部平台按资源维度保留 Feature Flag，异常时毫秒级回切旧网关接口（存量与新创建 CR 结构兼容） |
| **Phase 3**<br>网关、CLI 与 RBAC 正式瘦身 | 1~2 周 | 1. 对旧 CRUD 端点标注 `Deprecation` / `Sunset` 观察期满且确认零调用；<br>2. 正式删除废除的 `Compile*`、`apiserver/ssa` 写逻辑、`AnnotationSpecSnapshot`、冗余 DTO、废弃 Handler 与 CLI Flags；<br>3. 更新 [`apiserver/api/openapi.go`](../apiserver/api/openapi.go) 与 Inspector，将 `kp-apiserver` `ClusterRole` 降权为最小只读权限；<br>4. 同步更新 [`AGENTS.md`](../AGENTS.md)、[`docs/`](./README.md) 与 `test/boundary`。 | - `make verify build test lint` 与 `helm lint`/`helm template` 全绿；<br>- `test/boundary` 验证 `kp-apiserver` `ClusterRole` 无任何业务 CRD 写权限；<br>- 代码规模与维护面显著收敛，升级任意子项目 Subchart 后瘦 `kp-apiserver` 零改动通过编译。 | 通过 Git Tag / Chart 版本回退 |
| **Phase 4**<br>算子生态持续内聚（长期） | 持续迭代 | 随着各 `*.scclabs.dev` Operator 版本演进：<br>1. `fileserver` 支持 `volumeSelector` 自动发现 RWX PVC → 下线 `ManagedFileServerReconciler`；<br>2. `infersvc` 原生统一管理 `ModelRoute`/`TokenRateLimitPolicy`/`LoRABinding` → 消除平台多资源拆解；<br>3. `devbox`/`trainjob`/`infersvc` 原生支持 `instanceTypeRef`/`modelMounts` → 逐步关闭 `kp-controller` 对应 Mutating Webhook。 | - `kp-controller` 仅保留真正的跨算子路由联动（如 `DevBox` ↔ `SSHRoute`/`HTTPRoute`）与公共安全准入护栏。 | 逐特性关闭 Webhook 移交，保留兼容逻辑 1 个大版本 |

---

### 5.1 实施状态

- **Phase 0 已完成，随 0.3.2 发布**：`make sync-crds` / `make verify-crds` 与 `contracts/crds/` 快照落地，
  `test/boundary` 强制快照与 `charts/kubeport/Chart.yaml` 一致；严格解码、死字段清理与
  `hydrateInferenceRequest` 修复均已覆盖单测。
- **D1=B 已交付**：`/v1/k8s/...` 白名单透传默认关闭（`--enable-k8s-proxy` / `api.k8sProxy.enabled`），
  白名单以 `contracts/crds/manifest.yaml` 为基线逐项归类；`persistentvolumeclaims` 与 `workspaces`
  在 Validating Webhook 与 Workspace 编排下沉前保持只读。
- **D3 已交付**：devbox 0.6.0 的 `DevBox.status.endpoints` 已固化进契约；网关读取视图优先消费
  CR 字段，缺失键继续由 `spec.access.ports` 与 SSHRoute/Gateway 合成。
- **D4 观察进行中（审计已上线，窗口自 0.3.2 起计）**：0.3.1 修复了写入审计的路由挂载（此前
  `/metrics` 与 `/v1/deprecations` 未生效）。bz1-dev1 当前为 `kp` release rev 25 /
  chart 0.3.3 / `ghcr.io/scclabs/kubeport:0.3.3`（commit `4f22194`），两副本，实测：
  `GET /v1/version` 返回 `v0.3.3` / `bz1-dev1`；`GET /metrics` 200，导出
  `kubeport_deprecation_window_start_timestamp_seconds` 与九个族（D5 发布后降为七个，`workspaces`/`volumes` 退出）的
  `kubeport_deprecated_write_requests_total{family=...,method="none"} 0`；
  `GET /v1/deprecations` 200，各族的 `writes` 均为空对象。持久证据来自 VictoriaLogs
  （promtail → `vlc-vlinsert`）：`_time:14d "deprecated_write"` 为 **0 命中**，同期
  `pod:"kp-kp-apiserver" | stats count()` 为 4805 行——这是“测得为零”，不是日志缺失。
  进程内计数随重启归零，因此 14 天连续窗口只认持久日志，且只能从 0.3.2 的 rev 21 上线起计
  （2026-12-01 08:33），最早 2026-12-15 08:33 跑满；后续 0.3.3 的 rev 23/25 只是同族升级，
  不重置持久日志窗口。曾尝试用审计事件上线前的 nginx Ingress 访问日志补证，但
  `pod:"ingress-nginx-controller" "kubeport-system-kp-kp-api-80"` 只覆盖 11-22/23
  （约 9.5k / 8.7k 请求每天，其中 19 次写方法请求），此后网关流量不再经 Ingress，
  无法构成 14 天连续证据；`kp-apiserver` 自身也只记录启动与协调器事件，没有请求级日志。
  **退出判据**：以 14 天滚动窗口重复上述查询仍为 0 且日志覆盖存在（不得有整天缺口）→
  （可选）配置 `--deprecation-sunset` 开始发送 `Sunset` → Phase 3 删除旧写路由。
- **D2=B 网关侧已交付**：`cmd/kp-controller`、Webhook 与伴生投影迁移仍不实施，但网关自身已退出翻译层。
  `DevBox` / `TrainTask` / `InferenceService` 改为原生写入 `spec.instanceTypeRef`；`TrainTask` 透传
  `spec.modelMounts`（不再解析 `ModelCache`→PVC）；推理 `routing`/`rateLimit`/`loras` 直写主 CR，
  `ModelRoute`/`TokenRateLimitPolicy`/`LoRABinding` 伴生编排与快照调谐删除；`FileServer/default`
  只确保单例、挂载交还 `fileserver` 算子自动发现。推理 `spec.modelRef` 现按 ModelArtifact 身份写入
  （取自 `ModelCache.spec.artifactRef`），由 `infersvc` 算子原生绑定 Ready 缓存；网关保留的 claim
  快照仅用于回落与卷占用校验，算子解析结果优先。`BenchmarkSuite` 的最后一个展开项也已随
  trainjob `v0.3.1` 闭环（见 §5.2）：网关不再展开任何算力规格。

### 5.2 范围收口（D2=B 网关侧已完成）

**kubeport 仓库内 D2=B 的交付范围已经完成，不遗留工程项。** 结论与依据：

- **Phase 1 / Phase 2 不是待办，而是被 D2=B 冻结**：`cmd/kp-controller`、Mutating/Validating
  Webhook 与伴生投影迁移明确不实施（见 7.1 决策记录）；本仓库不再保留相应排期。D1=B 的白名单
  反代与瘦网关只读面继续服务“已原生支持”的字段。
- **已移交并验证的算子原生能力**：`DevBox` / `TrainTask` / `InferenceService` 的
  `spec.instanceTypeRef`；`TrainTask` 的 `spec.modelMounts`；`InferenceService` 的
  `spec.routing` / `spec.rateLimit` / `spec.loras`；推理 `spec.modelRef` 按 ModelArtifact 身份
  写入（取自 `ModelCache.spec.artifactRef`），Ready 缓存由 `infersvc` 绑定；`FileServer` 挂载由
  `fileserver` 自动发现。网关侧不再解析 `ModelCache`→PVC，也不再维护伴生 CR。
- **最后一个展开项 `BenchmarkSuite` 已闭环**（trainjob `v0.3.1`）：此前 `BenchmarkSuiteSpec`
  只有标签式 `spec.instanceType`，而子 `TrainTask` 的 `resolveInstanceType` 只读
  `spec.instanceTypeRef`（`internal/controller/instancetype.go:41-58`），网关因此只能自行展开
  规格。trainjob [#47](https://github.com/scclabs/trainjob/pull/47) 为 `BenchmarkSuiteSpec`
  增加 `instanceTypeRef` 并由控制器复制到每个 ladder step，随 `v0.3.1` Chart 发布；kubeport
  同期把 `charts/kubeport` 的 trainjob 依赖升级到 `0.3.1`、`make sync-crds` 固化
  `contracts/crds/`，`CompileBenchmarkSuite` 只写 `spec.instanceTypeRef`（显式 `resources`
  时仍写用户给定规格），`ProjectBenchmarkView` 按 `instanceTypeRef` → 旧 `instanceType` →
  标签投影。至此网关不再展开任何算力规格：资源、`gpuType`、调度与 RDMA 全部由算子从 flavor 解析。

### 5.3 下一步：分族下线前置条件（Phase 3 入口）

D4 只证明「没有调用方在用旧写路由」，不证明「原生直写与旧路由的终态等价」。审计
（2026-12-01，kubeport `680c9c2`、trainjob `v0.3.1`、devbox `v0.6.0`、infersvc `v0.2.0`）发现，
即使翻译层已退出，以下语义仍**只**存在于网关编译器中。通过 `/v1/k8s/...` 或 `kubectl` 直写的对象拿不到它们，
因此删除对应写路由之前，必须先把它们下沉到算子（或由内部平台显式承担并写进契约）：

| 族 | 网关独有语义（代码位置） | 下线前置条件 |
| --- | --- | --- |
| `traintasks` / `traintaskgroups` / `benchmarks` | 省略 `queueName` 时注入 Workspace `status.localQueue`（`compiler/train.go:108`、`:406`，`handlers/deps.go:420`）；合并 ResourcePool `nodeSelector`/`tolerations`（`compiler/train.go:160`）；挂载卷的回收站与 RWO 多副本校验（`handlers/train.go:101`、`:219`、`:317`） | trainjob 默认队列与 ResourcePool 解析；或内部平台显式写入 `queueName` 与调度字段；卷护栏需 Webhook 或 VAP，或由平台承担 |
| `imagebuilds` | 补全默认镜像仓库 `defaults.Registry` 与 `<ns>/` 前缀（`compiler/imagebuild.go:75`）；`prewarm=true` 联动 `ImagePrewarm`（协调器，已对直写生效） | imgbuild 默认仓库，或平台显式写 `spec.destination` |
| `models` | `:export` 拒绝引用已回收站卷（`409 VOLUME_TRASHED`，`handlers/models.go:204`） | modelhub 准入校验，或接受直写绕过该护栏 |
| `devboxes` | ResourcePool 调度合并（`compiler/devbox.go:256`）；rootDisk 大小/存储类默认值（`compiler/devbox.go:63`、`handlers/devboxes.go:228`）；卷 RWO/回收站校验（`handlers/devboxes.go:210`）；`ssh.authorizedKeys` 规范化 | devbox 默认值与 ResourcePool 支持；卷护栏需 Webhook 或 VAP |
| `inferenceservices` | 默认 `queueName`；`ModelCache`→`spec.modelRef` 解析与卷副本校验（`handlers/infer.go:300`）；`PATCH` 依赖 `spec-input` 快照回填；`:rollout` 伴生 `RolloutChannel` | infersvc 默认队列与 ModelCache 名直引；`PATCH` 改为 live CR 合并后删除 `AnnotationSpecSnapshot` |

执行顺序：

1. **2026-12-15 之后**确认 D4 窗口（`_time:14d "deprecated_write"` 为 0 且日志无整天缺口），记录证据。
2. 对每个族逐项关闭上表前置条件（在对应算子仓库实现并发布 Chart → `make sync-crds`），再配置
   `--deprecation-sunset` 发出 `Sunset`。
3. 前置条件全部满足的族才进入 Phase 3：同一 PR 删除写路由、`Compile*`、写 DTO、OpenAPI 路径、
   `kpctl` 写命令、MCP 写工具与 `api.rbac.writeResources` 中对应资源。GET 视图与 `:logs`/`:exec`/`:diagnose`
   保留，GET 视图的去留另行观测。
4. `workspaces`/`volumes` 不在此列（D5）；若将来以 ValidatingAdmissionPolicy 或 Webhook 承接卷护栏，
   再按 D4 流程重新登记弃用。

## 6. 风险登记簿与缓解策略

| 编号 | 风险描述 | 潜在影响 | 工程缓解措施 |
| --- | --- | --- | --- |
| **R1** | **Webhook 不可用或延迟过高** | 集群内新建/更新领域 CRD 或删除 PVC 阻塞，甚至影响无关命名空间 | 1. Webhook 配置明确限定 `apiGroups` 白名单与 `namespaceSelector`（跳过 `kube-system`/`kubeport-system`）；<br>2. `kp-controller` 多副本部署 + 反亲和 + PDB + `5s` 超时控制；<br>3. 关键安全规则保持 `Fail`，非关键默认补全支持灰度开关与降级。 |
| **R2** | **存量资源与历史 `managedFields` 冲突** | 旧资源曾由 `kp-apiserver-core` / `kp-apiserver-instancetype` 写入，切平台直写后产生 SSA 冲突；部分旧资源缺 `spec.instanceType` 或依赖 `AnnotationSpecSnapshot` | 1. 内部平台采用 `Force: true` SSA 接管用户 `spec` 字段；<br>2. Phase 1 上线前跑一次只读巡检脚本，校验存量 `DevBox`/`InferenceService`/`TrainTask` 是否具备 `spec.instanceType`（缺失时从 `kubeport.scclabs.dev/instance-type` 标签回填）；<br>3. Phase 2 期间保持 `kp-controller` 兼容读取历史标签。 |
| **R3** | **并发写导致 RWO 卷校验竞态** | 两个并发请求同时挂载同一 RWO PVC，可能均通过准入校验 | Webhook 在 Validating 阶段优先执行新鲜列表校验或结合轻量原子锁；对相同 PVC 的并发挂载最终由 Kubernetes 调度/Pod 阶段 `Multi-Attach` 兜底拦截，并在 `:diagnose` 中清晰提示。 |
| **R4** | **Volume 软删与 `FileServer` 卸载时序竞态** | PVC 刚打上 `Trashed` 标签但 `FileServer/default` 尚未卸载，紧接着执行硬删可能卡在 Finalizer | Validating Webhook 拦截对仍被 `FileServer` 挂载的 PVC 执行硬 `DELETE`，或由 `ManagedFileServerReconciler` 将 `PVC` 删除/Trashed 事件列为最高优先级（250ms 去抖）先行卸载挂载。 |
| **R5** | **内部平台 SA 权限过高或跨租户越权** | 内部平台持有集群级 SA 写权限，一旦平台侧 Bug 可能导致跨 Namespace 操作 | 1. `platform-client` RBAC 严禁 `secrets`/`rbac`/`nodes`/裸 `pods` 写；<br>2. 强烈建议内部平台在多租户请求链路启用 **Kubernetes User Impersonation**（配合 [`tenant-rbac.yaml`](../charts/kubeport/templates/tenant-rbac.yaml)）；<br>3. 模式 B 下继续复用 `kp-apiserver` 的 Fail-Closed `Principal` 命名空间隔离校验。 |
| **R6** | **10 个子项目 CRD 升级节奏不一致导致内部平台 SDK 断裂** | 某子项目发布破坏性字段变更，若无卡口会在线上运行时才暴露 | 1. 以 `charts/kubeport/Chart.lock` 作为唯一的集群兼容版本基线；<br>2. 每次变更 `Chart.yaml` 必须同步跑 `make sync-crds` 并审查 `contracts/crds/` Diff；<br>3. 内部平台按集群维度校验 `/v1/capabilities` 与 CRD 版本兼容性后再下发。 |
| **R7** | **Phase 1~2 过渡期双重调谐冲突** | `kp-apiserver` 内嵌 Reconciler 与 `kp-controller` 同时运行在同一个集群导致互相覆盖 | 引入显式互斥配置：`kp-controller` 启用时，通过 Helm values 自动向 `kp-apiserver` 注入禁用内嵌伴生投影标志，并在启动日志与 `/v1/capabilities` 中暴露当前投影主责方。 |

---

## 7. 立项前待拍板决策清单（Decision Log）

在正式启动 **Phase 1** 编码前，需由平台团队与算子维护团队共同确认以下 4 项关键决策：

| 决策项 | 可选方案 | 推荐默认项 | 决策责任方 | 状态 |
| --- | --- | --- | --- | --- |
| **D1：内部平台写通道接入方式** | A. 直连各集群 `kube-apiserver`（SSA）<br>B. 通过瘦 `kp-apiserver` 零翻译白名单透明反代 | **优先 A（直连 `kube-apiserver`）**；仅当网络不允许直连时启用 B | 内部平台 & 基础设施团队 | **已定：B** |
| **D2：`InstanceType` / `ModelMounts` / `InferenceService` 伴生编排过渡策略** | A. 先在 `cmd/kp-controller` Webhook 过渡落地，子算子后续吸收<br>B. 直接冻结等待 10 个子算子全部改造完成后再切换 | **选 A**（最快切断双层翻译税，且不阻塞各子仓库节奏） | KubePort & 算子团队 | **已定：B** |
| **D3：`DevBox` 合成访问地址消费方式** | A. `kp-controller` 将 SSH/HTTP/gRPC endpoints 写入 `DevBox` annotation（`kubeport.scclabs.dev/endpoints`），平台直读 CR<br>B. 仅在瘦 `kp-apiserver` 保留 `GET .../devboxes/{name}:endpoints` 只读端点 | **选 A**（让内部平台对单资源详情只需 Watch `DevBox` CR 即可拿全信息；B 可作为补充） | 内部平台 & DevBox 团队 | **已定：写入 `DevBox.status.endpoints`** |
| **D4：旧 CRUD 聚合接口的弃用观察窗口期** | A. 2 周零流量后下线（Phase 3 删除）<br>B. 1 个完整发版周期（约 4 周）零流量后下线 | **选 A（连续 2 周审计零写流量后下线）**，配合 `Deprecation` 响应头提醒 | 内部平台 & KubePort 团队 | **已定：A** |
| **D5：`workspaces` / `volumes` 写端点去留** | A. 按 D4 一并弃用下线<br>B. 定为瘦网关永久写端点 | **B**（D2=B 下护栏无原生归宿） | KubePort 团队 | **已定：B** |

### 7.1 决策记录（2026-11-30）

- **D1 = B（瘦网关白名单反代）**。`kp-apiserver` 增加可选的原生 Kubernetes 路径透传，默认关闭
  （`--enable-k8s-proxy` / `KP_APISERVER_ENABLE_K8S_PROXY=1`）。它只做三件事：认证与命名空间隔离、
  GVR/动词白名单、审计注解注入；**不做任何字段翻译**，请求体与响应体按字节透传。白名单以
  `contracts/crds/manifest.yaml` 为基线，并由 `test/boundary` 强制审查：新增 CRD 必须显式归类为
  “可写 / 只读 / 不暴露”，否则测试失败。`secrets`、`pods`、`nodes`、RBAC、`namespaces` 永久拒绝；
  集群级资源（`Workspace`、`InstanceType`、`ResourcePool`、`ImagePrewarm` 等）仅 `IsClusterAdmin` 可读写；
  命名空间级资源必须显式出现在路径中且通过 `Principal.AllowsNamespace`，不支持跨 Namespace 列表。
- **D1 的阶段性边界**：在 D2=B、Phase 1 Webhook 尚未落地期间，透传表中的 `persistentvolumeclaims` 与
  `workspaces` 仅开放只读。PVC 写路径依赖 Validating Webhook 保护挂载中/系统卷与 FileServer 同步；
  Workspace 写路径还伴生 Namespace/ResourceQuota 编排。二者待对应能力下沉后再扩表，避免平台绕过安全护栏。
- **D2 = B（等待算子改造）**。Phase 1 的 `cmd/kp-controller`、Webhook 与伴生投影迁移**暂不实施**；
  在 10 个子算子原生支持 `instanceTypeRef`、`modelMounts` 等能力之前，保留现有 Domain 编排路径
  作为唯一写通道。D1 的反代先服务于“已原生支持”的字段，未支持字段由平台继续走 Domain API。
- **D3 = `DevBox.status.endpoints`**。DevBox 算子负责把公开访问地址写入 CR `status.endpoints`
  （`{ssh, ports: {name: url}}`）；`kp-apiserver` 只读消费并做前向兼容合并——CR 中存在的键覆盖
  网关合成值，缺失的键继续由网关合成（过渡期不破坏现有返回值）。该字段需要 DevBox 子项目升级
  CRD，见 7.2。
- **D4 = A（连续 2 周零写流量）**。Phase 3 删除旧 CRUD 前，至少连续 14 天审计写流量为零；
  删除顺序为先加 `Deprecation`/`Sunset` 响应头与审计日志，再移除路由。

- **D5 = B（2026-12-01，永久写端点）**。`workspaces` 与 `volumes` 退出弃用登记：Workspace 写入伴生
  Namespace/ResourceQuota 编排，PVC 写入承载挂载中保护、RWO 互斥、系统卷保护、FileServer 暴露与回收站护栏；
  D2=B 冻结 Webhook 后这些护栏没有原生归宿，D1 透传也对二者保持只读。继续标记弃用会让 D4 零流量判据
  把它们推向 Phase 3 删除，而删除后不存在合规写通道，因此改为永久保留。重新开启的条件见 §5.3 第 4 步。

### 7.2 DevBox `status.endpoints` 契约（D3，需 DevBox 子项目实现）

```yaml
status:
  endpoints:
    ssh: "root@<host>:<port>"              # 与现有 SSHCommand 解析格式一致
    ports:
      web: "https://<host>:<port>"
      api: "grpcs://<host>:<port>"
```

- `endpoints` 为 `map[string]any`，新增键前向兼容；网关未知键原样透传。
- `ssh` 必须可由现有 `SSHTargetCommand` 解析，格式为 `[user@]host[:port]`（不带 `ssh://` 前缀）。
- 算子可选写入 `status.endpoints`；未写入时网关维持现有 SSHRoute/Gateway 合成逻辑。
- DevBox 子项目发布包含该字段的新 Chart 后，执行 `make sync-crds` 固化契约，并补齐
  `contracts/crds/devbox/devboxes.devbox.scclabs.dev.yaml` 中 `status.endpoints` 的 Schema。
