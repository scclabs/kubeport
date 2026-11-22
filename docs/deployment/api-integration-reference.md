# KubePort 全功能 REST API 参考规范（Google AIP `/v1`）

本手册面向**将 KubePort 集成至自有 AI 平台、垂直 SaaS 应用、MLOps 流水线、Web 控制台、AI Agent 编排系统或商业算力分销后端的研发与集成团队**，完整定义 KubePort REST API（`/v1/...`）的全部功能领域接口、通用协议与鉴权体系、核心 JSON 请求/响应报文以及直连边缘数据面规范。

> **单集群优先与接口边界说明**：
> - **同一契约同时服务单集群与多集群扩展**：无论是**单集群无状态默认部署**（`charts/kp-cluster` `api.enabled=true` / `kp-hub --mode=standalone`，零外部数据库、零反向隧道）还是**多集群联邦扩展**（`charts/kp-hub --mode=fleet`），对外暴露的均为同一套 **`/v1`（及兼容 `/api/v1`）HTTPS RESTful JSON API**（配套 OpenAPI 3.1 `GET /v1/openapi.json`，不提供 gRPC / ConnectRPC）；
> - 底层算力集群的 Kubernetes Operator、CRD（`*.scclabs.dev/v1alpha1`）与 `kube-apiserver` 仅作为内部执行引擎，**不向业务方或租户开放直连对接**；
> - **单集群即开即用范围（已实现）**：运行中实例已通过 `GET /v1/openapi.json` 完整暴露 `GET /v1/version`（含可配置 `brand` 标识，`--brand-name`/`--cli-binary`）、`/.well-known/jwks.json`（别名 `/v1/.well-known/jwks.json`）、`POST /v1/sts/token`（别名 `/v1/iam:mintScopedToken`）、`GET /v1/whoami`、`/v1/clusters*`（单集群自动返回本地逻辑集群视图）、`/v1/inventory`、`/v1/tenants` / `/v1/tenants/{tenant}` / `POST /v1/tenants/{tenant}:suspend|:resume` / `GET /v1/tenants/{tenant}/meteringRecords`（单集群原生 `Tenant` CRD 与 `Tenant Admin` 范围隔离）、`/v1/metering`、`/v1/metering/records`、`/v1/workspaces/{workspace}/metering`、`/v1/workspaces/{workspace}/meteringRecords`、`POST /v1/workspaces/{workspace}:suspend`（别名 `:freeze`）/ `:unsuspend`（别名 `:unfreeze`）、`/v1/workspaces/{workspace}/{collection}`（小写复数集合名如 `devboxes`、`trainjobs`、`inferservices`、`queues`、`rljobs`、`sandboxclaims`，均支持 `externalLabels` 透传与 `diagnosisCode` 投影）及 `/v1/apply` 等核心接口；
> - **多集群联邦扩展范围（已实现，单集群确定性返回 `501 STANDALONE_MODE`）**：`POST /v1/clusters:join`、两级渠道层级（`WHOLESALE` / `SUB_TENANT`）以及跨集群锚定路由队列注册表（`GET/POST /v1/workspaces/{workspace}/routingQueues`、`GET/DELETE /v1/workspaces/{workspace}/routingQueues/{queue}`，与命名空间级 CRD `/v1/workspaces/{workspace}/queues` 互不冲突）均已接入运行实例与 `GET /v1/openapi.json`；其余高阶规划路由（如 `/v1/principals`、`POST ...:instantiateTemplate`）请以运行实例实时暴露的 `GET /v1/openapi.json` 为准。

---

## 1. 通用协议约定、认证鉴权与错误规范

### 1.1 纯 RESTful JSON 契约与 Google AIP 规范

| 约定项 | 规范说明 |
| :--- | :--- |
| **传输协议与契约** | 仅提供标准 HTTPS `application/json` REST 接口（不提供 gRPC / ConnectRPC），通过 `GET /v1/openapi.json` 暴露唯一机器可读的 **OpenAPI 3.1** 契约并自动生成多语言 SDK。 |
| **资源命名与自定义动作** | 已实现的 `/v1/workspaces/{ws}/{collection}` 路由采用与 CRD 复数一致的小写集合名（如 `devboxes`、`trainjobs`、`inferservices`）；非标准 CRUD 状态跃迁统一采用冒号动作 `:verb`（如 `:stop`、`:resume`、`:resize`、`:scale`、`:rollout`、`:exec`）。 |
| **免集群路径硬编码** | **单集群默认模式**：API 网关直接面向当前集群，无需传入 `cluster` 参数；**多集群联邦扩展**：面向全局逻辑 `Workspace` 操作并指定锚定物理集群的 `Queue`，由联邦控制面自动推导 `cluster_id` 并执行跨集群亲和与配额校验。 |
| **跨空间通配检索（AIP-159，扩展）** | 在多集群持久化扩展规范中，空间级列表接口支持以 `-` 替代 `{ws}` 实现当前租户跨空间全局检索，例如：`GET /v1/workspaces/-/trainingJobs?filter=phase="RUNNING" AND externalLabels.orderId="ord_99201"`。 |
| **分页、过滤与排序** | 列表接口统一支持 `pageSize`（默认 `50`，上限 `200`）、`pageToken`（不透明游标）、`filter`（AIP-160 过滤表达式，支持 `phase`、`cluster`、`queue`、`externalLabels.<key>`）与 `orderBy`（如 `createTime desc`）。 |
| **幂等创建（Idempotency）** | 所有 `POST` 创建与副作用动作接口支持查询参数 `?requestId={uuid}`（兼容请求头 `Idempotency-Key`），24 小时内重复请求原样返回首次结果，杜绝网络超时重试产生双份算力任务。 |
| **乐观并发与局部更新** | 所有 `PATCH` 更新接口支持 `updateMask`（逗号分隔字段路径）与 `etag`（支持请求头 `If-Match` 或请求体 `etag`），并发写冲突返回 `409 FAILED_PRECONDITION`。 |

### 1.2 认证凭证与边缘数据面 15 分钟 Ed25519 STS 令牌

| 凭证形态 | 适用场景 | 鉴权与验签机制 |
| :--- | :--- | :--- |
| **API Key（`kp_sk_...`）** | 第三方 SaaS 后端、CI/CD、AI Agent 自动化调用 | 经 `Authorization: Bearer kp_sk_...` 接入单集群无状态网关（或联邦 Hub），经 SHA-256 恒定时间哈希比对后，以 `Impersonate-User`/`Impersonate-Group` 交由集群 RBAC 授权（多集群持久化扩展可结合中心 `iam_bindings`）。 |
| **用户口令 / OIDC 令牌** | Web 控制台、人类工程师 `kpctl auth login` | 支持本地 bcrypt 账号密码登录与企业 OIDC PKCE 单点登录，返回 12 小时内存会话令牌（`kp_sess_...`），同样经 per-caller RBAC 模拟落权。 |
| **15 分钟 Ed25519 STS JWT** | **直连集群边缘数据面**（SSH 终端、推理网关、日志/监控流、文件传输、安全沙箱执行） | 调用 `POST /v1/sts/token`（兼容别名 `POST /v1/iam:mintScopedToken`）签发限定单个 `workspace`、单资源与动作权限的短效 JWT；各边缘网关定期缓存 `GET /.well-known/jwks.json`（兼容别名 `/v1/.well-known/jwks.json`）实现**零外置库依赖离线验签**。 |

### 1.3 统一结构化错误包络与标准故障诊断码

所有 `4xx / 5xx` 响应统一返回结构化 JSON（便于上游平台精准分类重试与透传自愈提示）：

```json
{
  "code": "INVALID_ARGUMENT",
  "message": "volume workspaces/partnerA-cust88/volumes/bj01-lustre-ckpt (cluster cls-bj01) cannot mount on queue ulcb02-h100-train (cluster cls-ulcb02)",
  "hint": "choose a queue in cluster cls-bj01 or mount a GLOBAL_S3 volume instead",
  "retryable": false,
  "details": {
    "volumeCluster": "cls-bj01",
    "queueCluster": "cls-ulcb02"
  }
}
```

| HTTP 状态码 | 标准错误码 (`code`) | `retryable` | 典型触发场景 |
| :--- | :--- | :--- | :--- |
| `400` | `INVALID_ARGUMENT` | `false` | 参数非法、跨集群 `CLUSTER_LOCAL` 存储亲和冲突、开发机超过 5 块 `CLOUD_DISK`、尝试缩容块盘、镜像架构/Scope 不兼容 |
| `401` | `UNAUTHENTICATED` | `false` | AK/SK、OIDC 令牌或 Ed25519 STS JWT 缺失、无效或已过期 |
| `403` | `PERMISSION_DENIED` | `false` | IAM 角色不足、目标资源池未授权、或归属租户处于 `SUSPENDED` 冻结态 |
| `404` | `NOT_FOUND` | `false` | 资源不存在或跨租户隔离不可见 |
| `409` | `ALREADY_EXISTS` / `FAILED_PRECONDITION` | `false` | 资源重名、`etag` 乐观锁冲突、队列 `burstGpus` 或渠道商 `maxTotalGpus` 配额不足、删除仍在用卷 |
| `429` | `RESOURCE_EXHAUSTED` | `true` | 请求触发租户级限流阈值 |
| `503` | `UNAVAILABLE` | `true` | 中心数据库短暂抖动或目标私有隧道集群暂未在线 |

**工作负载运行态标准化诊断码（`diagnosis.code`）**：中心 Watcher 将底层 Pod/Node 异常归一为稳定枚举，业务方无需解析 K8s 原始 Event：
`OK`、`OOM_KILLED`、`IMAGE_AUTH_FAILED`、`IMAGE_PULL_BACKOFF`、`NCCL_TIMEOUT`、`RDMA_DEVICE_ERROR`、`QUOTA_PREEMPTED`、`NODE_GPU_HARDWARE_FAULT`、`LIVE_COMMIT_REQUIRES_SNAPSHOT`、`DIFF_SIZE_EXCEEDED`。

---

## 2. 控制面全功能 REST 路由总览（九大业务域）

### 2.1 域一：身份认证、主体与 IAM 权限管理

| 方法与路由 | 权限级别 | 功能说明 |
| :--- | :--- | :--- |
| `GET /v1/openapi.json` | 公开 | 获取完整 OpenAPI 3.1 JSON 契约，用于生成各语言 HTTP SDK 与接口文档渲染。 |
| `GET /.well-known/jwks.json`（别名 `/v1/.well-known/jwks.json`） | 公开 | 暴露 Ed25519 STS 公钥集（支持 `kid` 平滑轮换），供各子集群边缘网关本地缓存离线验签。 |
| `POST /v1/sts/token`（别名 `/v1/iam:mintScopedToken`） | 已认证主体 | 签发限定特定 `workspace`、单资源与动作列表（如 `["logs.read","metrics.read","ssh.connect","files.write","sandbox.exec"]`）的 **15 分钟 Ed25519 短效 STS JWT**。 |
| `GET /v1/whoami`（规划别名 `/v1/iam/me`） | 已认证主体 | 查询当前调用主体的身份信息、归属空间及生效权限清单。 |
| `POST /v1/principals` | `TENANT_ADMIN` / `PLATFORM_ADMIN` | 创建服务账号（`SERVICE_ACCOUNT`，一次性返回明文 SK）或预登记自然人主体（`USER`，绑定 OIDC `externalSub`）。 |
| `GET /v1/principals` | `TENANT_ADMIN` | 分页列出当前租户或平台下的主体列表（支持 `filter=kind="SERVICE_ACCOUNT"`）。 |
| `GET /v1/principals/{principal}` | `TENANT_ADMIN` | 查询单个主体详情及凭据状态（不回显 SK 明文）。 |
| `POST /v1/principals/{principal}:rotateSecret` | `TENANT_ADMIN` | 轮换服务账号 SK（支持 `gracePeriodSeconds` 双密钥平滑过渡窗口）。 |
| `DELETE /v1/principals/{principal}` | `TENANT_ADMIN` | 注销主体并即时吊销全部关联凭据与 `iam_bindings`。 |
| `POST /v1/iamBindings` | `WORKSPACE_OWNER` / `TENANT_ADMIN` | 创建 `PLATFORM` / `TENANT` / `WORKSPACE` 三级多对多权限绑定（`owner`/`admin`/`member`/`viewer`，可选限定 `allowedResourcePools[]`）。 |
| `GET /v1/iamBindings` | `WORKSPACE_VIEWER+` | 查询指定作用域（`scopeType` + `scopeId`）或指定 `principal` 的授权绑定列表。 |
| `DELETE /v1/iamBindings/{binding}` | `WORKSPACE_OWNER` / `TENANT_ADMIN` | 撤回授权绑定（成员移出工作空间时，同步自动回收其在该空间聚合的 SSH 公钥）。 |

---

### 2.2 域二：算力集群、资源池、规格与离散容量

> **单集群说明**：在单集群 `standalone` 模式下，`GET /v1/clusters`、`GET /v1/clusters/{cluster}`、`GET /v1/inventory` 与 `GET /v1/clusters/{cluster}/inventory` 开箱即用（自动返回本地集群视图）；集群注册与隧道纳管接口（如 `POST /v1/clusters:join`）属于多集群 `fleet` 扩展，在单集群模式下返回 `501 STANDALONE_MODE`。

| 方法与路由 | 权限级别 | 功能说明 |
| :--- | :--- | :--- |
| `POST /v1/clusters` | `PLATFORM_ADMIN` / BYOC 租户管理员 | [多集群扩展] 注册标准 K8s 算力集群（`DIRECT` 模式传入加密存储的最小权限 kubeconfig）或创建单机 K3s / BYOC 反向隧道集群（`TUNNEL` 模式，支持设置 `dedicatedTenant` 独占归属与 `edgeEndpoints`）。 |
| `GET /v1/clusters` | 已认证主体 | 查询可见的算力集群列表（单集群模式返回本集群逻辑视图；多集群扩展含自营池与本租户 BYOC 集群）、区域、连接模式与健康状态。 |
| `GET /v1/clusters/{cluster}` | 已认证主体 | 查询单个算力集群详情、版本、边缘网关地址与健康状态。 |
| `PATCH /v1/clusters/{cluster}` | `PLATFORM_ADMIN` | [多集群扩展] 更新集群展示名、能力标签、`edgeEndpoints` 或维护状态。 |
| `DELETE /v1/clusters/{cluster}` | `PLATFORM_ADMIN` | [多集群扩展] 下线并解绑算力集群（要求该集群下无活跃运行态工作负载，或显式传 `force=true`）。 |
| `POST /v1/clusters/{cluster}:generateBootstrapScript` | `PLATFORM_ADMIN` / BYOC 租户管理员 | [多集群扩展] 为 `TUNNEL` 模式集群签发一次性 Bootstrap Token 并生成单机 K3s / BYOC 一键 mTLS 反向隧道安装接入脚本。 |
| `POST /v1/clusters/{cluster}:cordon` | `PLATFORM_ADMIN` | [多集群扩展] 封锁集群停止接受新任务入队（不影响存量运行中任务）。 |
| `POST /v1/clusters/{cluster}:uncordon` | `PLATFORM_ADMIN` | [多集群扩展] 解除封锁恢复集群调度接单。 |
| `GET /v1/clusters/{cluster}/resourcePools` | 已认证主体 | 查询该集群下的物理资源池列表（`Dedicated` / `SharedDevBox` / `Elastic` / `Spot` / `CPU`、加速卡资源名、RDMA 能力、闲时策略与 Spot 策略）。 |
| `GET /v1/clusters/{cluster}/resourcePools/{pool}` | 已认证主体 | 查询单个物理资源池详情、健康节点数与白名单规格列表。 |
| `GET /v1/clusters/{cluster}/instanceTypes` | 已认证主体 | 查询该集群可用硬件规格（`gpuType`、`gpuCount` 含 `0-GPU`、`cpuCores`、`memoryGiB`、`ephemeralStorageGiB`、`cpuSetPinning`、`rdma`）。 |
| `GET /v1/clusters/{cluster}/inventory` | 已认证主体 | **实时离散容量探测**：按每台物理节点剩余空闲槽位精确计算各 `resourcePool × instanceType` 的真实可启动实例数（`startable`），彻底规避碎片卡误导；单集群可直接调 `GET /v1/inventory`，多集群联邦扩展支持跨集群聚合。 |

---

### 2.3 域三：工作空间、队列、SSH 公钥与多租户/计量

> **单集群与联邦路由说明**：
> - **单集群即开即用**：原生 `Tenant` CRD 与 `/v1/tenants*`（含 `:suspend` / `:resume` 与 `/v1/tenants/{tenant}/meteringRecords`，零数据库直接由本地 `Tenant`/`Workspace`/`UsageRecord` CRD 驱动）、`Workspace`（含可选 `spec.tenant` 与 `Tenant Admin` 范围隔离）、命名空间级 CRD `Queue`（`/v1/workspaces/{ws}/queues`）、`SSHKey`、`POST /v1/workspaces/{ws}:suspend`（别名 `:freeze`）/ `:unsuspend`（别名 `:unfreeze`），以及纯物理计量接口 `GET /v1/metering`、`GET /v1/metering/records`、`GET /v1/workspaces/{ws}/metering`、`GET /v1/workspaces/{ws}/meteringRecords`；
> - **多集群联邦扩展（单集群返回 `501 STANDALONE_MODE`）**：`POST /v1/clusters:join`、两级渠道层级（`WHOLESALE` / `SUB_TENANT`）以及跨集群锚定路由队列注册表 `/v1/workspaces/{ws}/routingQueues*`（与命名空间级 CRD `queues` 路径严格隔离，确保单集群零冲突）。

#### （1）多租户与秒级客观计量（只做计量，不做计价）

| 方法与路由 | 适用模式与权限 | 功能说明 |
| :--- | :--- | :--- |
| `GET /v1/metering/records` | **单集群 / 联邦通用**（已认证主体） | 游标分页拉取物理计量流水（`MeteringPage`，不含 `amount`/`currency`）；单集群模式直接导出集群本地 `UsageRecord` Outbox，联邦模式查中心 `store`。 |
| `GET /v1/workspaces/{ws}/meteringRecords` | **单集群 / 联邦通用**（`WORKSPACE_VIEWER+`） | 按工作空间游标分页拉取物理计量流水，原样透传 `externalLabels`。 |
| `POST /v1/tenants` | **单集群 / 联邦通用**（`PLATFORM_ADMIN`；联邦支持 `WHOLESALE`） | 单集群模式创建集群级 `Tenant` CRD（配置 `admins`、`allowedResourcePools`、`quota`、`externalLabels`）；联邦模式支持创建 `DIRECT` / `WHOLESALE` / 1 级 `SUB_TENANT`。 |
| `GET /v1/tenants` | **单集群 / 联邦通用**（`PLATFORM_ADMIN` / `TENANT_ADMIN`） | 查询租户列表；`TENANT_ADMIN` 仅可见自身被委派管理的租户。 |
| `GET /v1/tenants/{tenant}` | **单集群 / 联邦通用**（`PLATFORM_ADMIN` / 本租户 `TENANT_ADMIN`） | 查询租户详情、配额总览、归属 `Workspace` 列表与冻结状态。 |
| `DELETE /v1/tenants/{tenant}` | **单集群 / 联邦通用**（`PLATFORM_ADMIN`） | 删除已清空活跃负载的租户（`TENANT_ADMIN` 不可删除自身租户）。 |
| `POST /v1/tenants/{tenant}:suspend` | **单集群 / 联邦通用**（`PLATFORM_ADMIN`） | **欠费/风控一键保盘级联冻结**：单集群模式置 `Tenant.spec.suspend=true`，由控制器级联收紧该租户下所有 `Workspace` 的 `pods=0` 并保留存储。 |
| `POST /v1/tenants/{tenant}:resume` | **单集群 / 联邦通用**（`PLATFORM_ADMIN`） | 解冻并恢复该租户下全部工作空间的计算配额与调度能力。 |
| `GET /v1/tenants/{tenant}/meteringRecords` | **单集群 / 联邦通用**（`PLATFORM_ADMIN` / 本租户 `TENANT_ADMIN`） | **游标增量拉取秒级客观物理消耗切片**；单集群模式按该租户归属的所有 `Workspace` 聚合本地 `UsageRecord`（零价格字段），联邦模式支持 `include_sub_tenants=true`。 |

#### （2）全局工作空间、集群锚定队列与 SSH 公钥

| 方法与路由 | 权限级别 | 功能说明 |
| :--- | :--- | :--- |
| `POST /v1/workspaces` | `TENANT_ADMIN` | 创建工作空间（支持写入第三方业务透传 `externalLabels`）。 |
| `GET /v1/workspaces` | 已认证主体 | 分页列出当前主体有权限访问的工作空间列表（支持按 `tenant`、`externalLabels` 过滤）。 |
| `GET /v1/workspaces/{ws}` | `WORKSPACE_VIEWER+` | 查询工作空间详情、已关联队列摘要与状态。 |
| `PATCH /v1/workspaces/{ws}` | `WORKSPACE_ADMIN+` | 更新展示名、默认闲置策略或 `externalLabels`。 |
| `POST /v1/workspaces/{ws}:suspend`（别名 `:freeze`） | `WORKSPACE_ADMIN+` / `TENANT_ADMIN` | **欠费/风控保盘冻结**：可选传入 `{"reason":"..."}` 写入 `kubeport.scclabs.dev/suspend-reason` 注解；集群内 `pkg/tenancy` 自动将 `hard["pods"]` 置为 `0` 阻断计算 Pod 创建，**同时保留全部持久化存储容量上限与数据**。 |
| `POST /v1/workspaces/{ws}:unsuspend`（别名 `:unfreeze`） | `WORKSPACE_ADMIN+` / `TENANT_ADMIN` | 解除工作空间冻结并清除暂停原因注解，恢复计算配额。 |
| `DELETE /v1/workspaces/{ws}` | `WORKSPACE_OWNER` / `TENANT_ADMIN` | 删除工作空间（要求先清理活跃计算负载，异步回收各子集群命名空间与网络隔离策略）。 |
| `GET /v1/workspaces/{ws}/quota` | `WORKSPACE_VIEWER+` | 实时聚合该工作空间下全部队列的 `guaranteedGpus`/`burstGpus` 占用、活跃并发作业数与存储物理用量。 |
| `POST /v1/workspaces/{ws}/routingQueues` | **联邦扩展**（`TENANT_ADMIN`） | 在工作空间下登记锚定特定物理 `clusterId` + `resourcePool` 的跨集群路由队列，配置 `guaranteedGpus`（保底）、`burstGpus`（弹性借用上限）与 `priorityClass`（单集群模式返回 `501 STANDALONE_MODE`；单集群本地 Kueue CRD 队列使用 `/v1/workspaces/{ws}/queues`）。 |
| `GET /v1/workspaces/{ws}/routingQueues` | **联邦扩展**（`WORKSPACE_VIEWER+`） | 查询空间内跨集群锚定路由队列列表与配额定义。 |
| `GET\|DELETE /v1/workspaces/{ws}/routingQueues/{queue}` | **联邦扩展**（`WORKSPACE_VIEWER+` / `TENANT_ADMIN`） | 查询或解绑单个跨集群路由队列。 |
| `POST /v1/workspaces/{ws}/queues` | `TENANT_ADMIN` | 操作工作空间命名空间级 `Queue` CRD（在子集群映射 Kueue `LocalQueue`）。 |
| `GET /v1/workspaces/{ws}/queues` | `WORKSPACE_VIEWER+` | 查询空间内命名空间级 `Queue` CRD 列表。 |
| `GET\|PATCH\|DELETE /v1/workspaces/{ws}/queues/{queue}` | `WORKSPACE_VIEWER+` / `TENANT_ADMIN` | 查看、更新或删除命名空间级 `Queue` CRD。 |
| `POST /v1/workspaces/{ws}/sshKeys` | `WORKSPACE_MEMBER+` | 登记成员个人 SSH 公钥（校验 Ed25519 / ECDSA / RSA>=2048，拒绝 `command=` 等危险选项），秒级热同步至该空间关联集群的所有开发机。 |
| `GET /v1/workspaces/{ws}/sshKeys` | `WORKSPACE_VIEWER+` | 列出当前空间已登记的 SSH 公钥指纹与归属成员。 |
| `DELETE /v1/workspaces/{ws}/sshKeys/{key}` | 本人或 `WORKSPACE_ADMIN+` | 吊销指定 SSH 公钥并自动从全空间开发机移除。 |

---

### 2.4 域四：存储卷管理与在线流式文件传输

支持五类存储原语统一建模，并在写入事务层按 `scope` 强制校验跨集群亲和性（`GLOBAL_S3` 全集群通用；`CLUSTER_LOCAL` 强绑定 `cluster`）：

| 方法与路由 | 权限级别 | 功能说明 |
| :--- | :--- | :--- |
| `POST /v1/workspaces/{ws}/volumes` | `WORKSPACE_MEMBER+` | 声明存储卷：`scope=GLOBAL_S3`（类型 `OBJECT_MOUNT`，基于 JuiceFS/S3 CSI 节点 NVMe 读缓存，凭据隔离存储）或 `scope=CLUSTER_LOCAL`（类型 `SHARED_VOLUME` 并行存储、`CLOUD_DISK` 个人独占全闪块盘、`PUBLIC_DATA` 平台只读公共池）。 |
| `GET /v1/workspaces/{ws}/volumes` | `WORKSPACE_VIEWER+` | 分页查询空间内存储卷列表（支持按 `scope`、`kind`、`cluster` 过滤，返回 `capacityBytes`、`usedBytes` 与 `boundTo` 当前挂载实例）。 |
| `GET /v1/workspaces/{ws}/volumes/{vol}` | `WORKSPACE_VIEWER+` | 查询单个存储卷详情、真实物理已用容量与绑定状态。 |
| `PATCH /v1/workspaces/{ws}/volumes/{vol}` | `WORKSPACE_MEMBER+` | 在线单向扩容 `CLOUD_DISK` / 调整 `OBJECT_MOUNT` 缓存配置（缩容请求直接返回 `400 INVALID_ARGUMENT` Fail-Fast 拦截）。 |
| `DELETE /v1/workspaces/{ws}/volumes/{vol}` | `WORKSPACE_MEMBER+` | 删除未处于活跃挂载态的存储卷（在用块盘受 Finalizer 保护返回 `409 FAILED_PRECONDITION`）。 |
| `GET /v1/workspaces/{ws}/volumes/{vol}:ls` | `WORKSPACE_VIEWER+` | 免拉起计算实例浏览卷内目录（按需 `<1s` 唤醒子集群 `kp-fileagent`，空闲 30m 缩至 0；支持 `?path=/code&pageSize=100&pageToken=...`）。 |
| `GET /v1/workspaces/{ws}/volumes/{vol}:download` | `WORKSPACE_VIEWER+` | 单文件 `Range` 断点续传下载或目录在线流式 `tar.gz` 打包下载（`?path=/code/finetune.py` 或 `?path=/outputs&archive=tar.gz`）。 |
| `PUT /v1/workspaces/{ws}/volumes/{vol}:upload` | `WORKSPACE_MEMBER+` | 流式上传单文件或在线安全解压 `tar.gz`（`?path=/code&extract=true`；内置 Tar-Slip 路径穿越、绝对路径、符号链接逃逸与压缩炸弹四重防线）。 |
| `POST /v1/workspaces/{ws}/volumes/{vol}:sync` | `WORKSPACE_MEMBER+` | 触发两个集群共享存储卷间的点对点高速流式增量同步（用于跨可用区代码与轻量权重中转）。 |

---

### 2.5 域五：镜像船坞、四模构建、预热与私有仓库治理

| 方法与路由 | 权限级别 | 功能说明 |
| :--- | :--- | :--- |
| `GET /v1/clusterImages` | 已认证主体 | 查询平台公共预置镜像目录（支持按 `category`、`scope=devbox\|train\|inference\|rl\|sandbox`、`recommended=true` 过滤，返回 `inspection` 免拉层 OCI 静态兼容性报告与预热就绪率）。 |
| `POST /v1/clusterImages` | `PLATFORM_ADMIN` | 登记平台公共基础镜像并配置可用范围 `scopes[]` 与是否开启免 Agent 节点预热（`warmup: true` + `warmupNodeSelector`）。 |
| `PATCH /v1/clusterImages/{img}` | `PLATFORM_ADMIN` | 更新公共镜像推荐标记、可用范围或节点预热配置。 |
| `DELETE /v1/clusterImages/{img}` | `PLATFORM_ADMIN` | 下架公共镜像并自动清理关联预热工作负载。 |
| `GET /v1/workspaces/{ws}/imageRegistry` | `WORKSPACE_VIEWER+` | 查询租户私有镜像仓库（Harbor Project）内外网地址、实时物理已用容量 `usedBytes`、物理配额上限 `quotaBytes`、制品总数及清理策略。 |
| `PATCH /v1/workspaces/{ws}/imageRegistry` | `WORKSPACE_ADMIN+` / `TENANT_ADMIN` | 调整租户私有镜像仓库物理配额（`quotaBytes`）、无标签悬空制品自动清理开关（`autoPruneUntagged`）与单仓库保留标签数（`retainLatestTagCount`）。 |
| `POST /v1/workspaces/{ws}/imageRegistry:rotateCredentials` | `WORKSPACE_ADMIN+` | 一键轮换租户镜像仓库 Robot 凭据并原子刷新子集群拉取与开发机免密推送 Secret。 |
| `GET /v1/workspaces/{ws}/imageRepositories` | `WORKSPACE_VIEWER+` | 分页列出租户私有镜像仓库及制品列表（含 Harbor Webhook 秒级回流纳管的手工推送镜像与 `inspection` 静态质检结果）。 |
| `GET /v1/workspaces/{ws}/imageRepositories/{repo}` | `WORKSPACE_VIEWER+` | 查询单个镜像仓库下的全部 Tag、Digest、压缩体积、来源类型与架构/CUDA 兼容性检查结果。 |
| `DELETE /v1/workspaces/{ws}/imageRepositories/{repo}/tags/{tag}` | `WORKSPACE_MEMBER+` | 原子删除指定 Tag（若为对应 Manifest 的最后一个标签，自动升级删除底层 Untagged Artifact，确保物理配额实时回落）。 |
| `POST /v1/workspaces/{ws}/imageBuildJobs` | `WORKSPACE_MEMBER+` | 提交四合一无特权镜像生产任务（四选一互斥）：`DOCKERFILE`（内联或 Git 仓库，Rootless BuildKit）、`BASE_IMAGE_SCRIPT`（零 Dockerfile 命令列表）、`EXTERNAL_IMPORT`（公网/跨可用区免落盘流式导入）、`DEVBOX_COMMIT`（开发机 CSI 快照增量层导出）。 |
| `GET /v1/workspaces/{ws}/imageBuildJobs` | `WORKSPACE_VIEWER+` | 分页查询镜像构建任务列表与状态（支持 `-` 跨空间检索）。 |
| `GET /v1/workspaces/{ws}/imageBuildJobs/{job}` | `WORKSPACE_VIEWER+` | 查询构建任务详情、产物内网引用 `pushedInternalRefs[]`、`digest`、`inspection` 与边缘构建日志端点。 |
| `POST /v1/workspaces/{ws}/imageBuildJobs/{job}:cancel` | `WORKSPACE_MEMBER+` | 取消排队或运行中的镜像构建任务并清理临时隔离 Pod 与快照。 |
| `POST /v1/workspaces/{ws}/imageBuildJobs/{job}:prewarm` | `WORKSPACE_MEMBER+` | 将构建成功的镜像在指定目标 `cluster` / `resourcePool` 触发节点级预拉取预热，加速大规模训练/推理冷启动。 |
| `DELETE /v1/workspaces/{ws}/imageBuildJobs/{job}` | `WORKSPACE_MEMBER+` | 删除历史构建记录。 |

---

### 2.6 域六：模型目录、数据集目录与一键场景模板

#### （1）模型与数据集家族 / 不可变版本目录

| 方法与路由 | 权限级别 | 功能说明 |
| :--- | :--- | :--- |
| `POST /v1/workspaces/{ws}/models` | `WORKSPACE_MEMBER+` | 创建模型家族元数据（`visibility=WORKSPACE` 私有，平台管理员可建 `PUBLIC` 全局只读公共模型；含 `family`、`parameterCount`、`modalities[]`、`license`）。 |
| `GET /v1/workspaces/{ws}/models` | `WORKSPACE_VIEWER+` | 查询空间内私有模型与全局 `PUBLIC` 模型列表（支持 `includePublic=true`、`latestVersion` 与 `versionCount` 聚合）。 |
| `GET /v1/workspaces/{ws}/models/{model}` | `WORKSPACE_VIEWER+` | 查询模型家族详情与最新就绪版本。 |
| `PATCH /v1/workspaces/{ws}/models/{model}` | `WORKSPACE_MEMBER+` | 更新模型描述、标签等可变元数据。 |
| `DELETE /v1/workspaces/{ws}/models/{model}` | `WORKSPACE_ADMIN+` | 删除无下挂版本的模型家族。 |
| `POST /v1/workspaces/{ws}/models/{model}/versions` | `WORKSPACE_MEMBER+` | 注册并触发不可变模型版本离卡纯 CPU 两阶段原子物化（`sourceType=HF\|S3\|OCI\|SHARED_VOLUME`；`SHARED_VOLUME` 支持训练产出原地硬链接毫秒级零拷贝上架；支持 `checksumManifest` SHA-256 校验）。 |
| `GET /v1/workspaces/{ws}/models/{model}/versions` | `WORKSPACE_VIEWER+` | 分页列出该模型下的全部不可变版本、物化状态（`PENDING`/`MATERIALIZING`/`VERIFYING`/`READY`/`FAILED`）、`resolvedRevision`、`sizeBytes` 与 `materializedPath`。 |
| `GET /v1/workspaces/{ws}/models/{model}/versions/{ver}` | `WORKSPACE_VIEWER+` | 查询单个模型版本物化进度、校验指纹与默认挂载路径。 |
| `DELETE /v1/workspaces/{ws}/models/{model}/versions/{ver}` | `WORKSPACE_MEMBER+` | 删除未被在线推理服务引用的模型版本。 |
| `POST /v1/workspaces/{ws}/datasets` | `WORKSPACE_MEMBER+` | 创建数据集家族（`kind=PRETRAIN\|SFT\|RL_TRAJECTORY\|EVAL\|RAW`、`visibility=WORKSPACE\|PUBLIC`）。 |
| `GET /v1/workspaces/{ws}/datasets` | `WORKSPACE_VIEWER+` | 查询私有及公共数据集列表。 |
| `GET\|PATCH\|DELETE /v1/workspaces/{ws}/datasets/{dataset}` | `WORKSPACE_VIEWER+` / `MEMBER+` | 查看、更新或删除数据集家族。 |
| `POST\|GET /v1/workspaces/{ws}/datasets/{dataset}/versions` | `WORKSPACE_MEMBER+` / `VIEWER+` | 注册并异步物化不可变数据集版本（自动统计 `.parquet`/`.jsonl` 样本数 `samples` 与字节数 `sizeBytes`）。 |
| `GET\|DELETE /v1/workspaces/{ws}/datasets/{dataset}/versions/{ver}` | `WORKSPACE_VIEWER+` / `MEMBER+` | 查看或删除单个数据集版本。 |

#### （2）一键场景应用模板（Templates）

| 方法与路由 | 权限级别 | 功能说明 |
| :--- | :--- | :--- |
| `GET /v1/templates` | 已认证主体 | 查询平台公共或租户私有场景模板列表（如 ComfyUI、LLaMA-Factory、vLLM、DeepSeek 套件，支持按 `category`、`visibility` 过滤）。 |
| `POST /v1/templates` | `PLATFORM_ADMIN` / `TENANT_ADMIN` | 发布平台公共模板或租户/渠道商私有场景模板（包含参数 Schema 与关联卷/工作负载渲染清单）。 |
| `GET\|PATCH\|DELETE /v1/templates/{template}` | 已认证主体 / 创建方管理员 | 查看、更新或下架场景模板。 |
| `POST /v1/workspaces/{ws}:instantiateTemplate` | `WORKSPACE_MEMBER+` | 指定 `template`、目标 `queue` 与入参变量，在**单个 PostgreSQL ACID 事务**内原子校验配额并批量创建关联存储卷与工作负载，返回创建的资源清单。 |

---

### 2.7 域七：核心算力工作负载

#### （1）交互式开发机（`DevBox`，统一覆盖 GPU 与纯 CPU 规格）

| 方法与路由 | 权限级别 | 功能说明 |
| :--- | :--- | :--- |
| `POST /v1/workspaces/{ws}/devBoxes` | `WORKSPACE_MEMBER+` | 创建持久化开发机（指定 `resourcePool` / `queue`、`instanceType` 含纯 CPU 规格与 GPU 规格、`image`、`systemDiskGiB`、`mounts[]` 最多 5 块 `CLOUD_DISK`、`extraPorts[]` 最多 8 个、`enableContainerBuild`、`idleShutdownMinutes` 与 `externalLabels`）。 |
| `GET /v1/workspaces/{ws}/devBoxes` | `WORKSPACE_VIEWER+` | 分页查询开发机列表（支持 `/v1/workspaces/-/devBoxes` 跨空间检索），返回细粒度 `deployStage`、SSH 三元组、`accessURLs`（Web Terminal / VS Code Remote / ExtraPorts）与 `idleShutdownAt`。 |
| `GET /v1/workspaces/{ws}/devBoxes/{box}` | `WORKSPACE_VIEWER+` | 查询单台开发机完整状态、系统盘配额与真实已用空间、SSH 接入点与最近活跃时间。 |
| `PATCH /v1/workspaces/{ws}/devBoxes/{box}` / `POST .../devboxes/{box}:resize` | `WORKSPACE_MEMBER+` | **无损在线改配（`resize`）**：修改 `instanceType` 及可选 `resourcePool`（支持纯 CPU 池 ↔ GPU 池跨池无损迁移，底层自动执行停旧 Pod → RWO 解绑 → 拉新 Pod 防 Multi-Attach 死锁）、更换基础 `image`、单向扩容 `systemDiskGiB`、增删挂载卷或调整 `extraPorts` / `idleShutdownMinutes`。 |
| `POST /v1/workspaces/{ws}/devBoxes/{box}:start` | `WORKSPACE_MEMBER+` | 开机申请算力槽位（事务校验配额后置 `desired_state='PRESENT', is_active=TRUE`）。 |
| `POST /v1/workspaces/{ws}/devBoxes/{box}:stop` | `WORKSPACE_MEMBER+` | 关机 100% 释放 GPU/CPU/内存槽位，保留系统盘与云盘，并立即释放队列配额与结算尾部卡时（`desired_state='STOPPED', is_active=FALSE`）。 |
| `POST /v1/workspaces/{ws}/devBoxes/{box}:commitImage` | `WORKSPACE_MEMBER+` | 免运行时 Socket 将开发机系统盘 `upper/` 增量层通过 CSI 快照固化提交为新 OCI 镜像（异步创建并关联返回 `ImageBuildJob`）。 |
| `POST /v1/workspaces/{ws}/devBoxes/{box}:skipIdleShutdown` | `WORKSPACE_MEMBER+` | 处于闲置自动关机倒计时窗口时，一键豁免当次自动关机（写入 `skipIdleShutdownUntil`）。 |
| `DELETE /v1/workspaces/{ws}/devBoxes/{box}` | `WORKSPACE_MEMBER+` | 销毁开发机及其专属系统盘（**绝不删除独立的 `CLOUD_DISK` 与 `SHARED_VOLUME`**），并原子结算尾账。 |

#### （2）分布式训练（`TrainingJob`）、批量超参组（`TrainJobGroup`）与千卡验收压测（`BenchmarkSuite`）

| 方法与路由 | 权限级别 | 功能说明 |
| :--- | :--- | :--- |
| `POST /v1/workspaces/{ws}/trainingJobs` | `WORKSPACE_MEMBER+` | 提交单机或多机分布式训练任务（支持 `PYTORCH_DDP`/`TORCHRUN`/`MPI`/`RAY`/`CUSTOM` 与纯 CPU `DATA_PREP`；支持 RDMA、`topologyAffinity`、`checkpoint`、`maxRetries` 自动换机续训、`isolateSuspectedNodes`、`spotRequeuePolicy`、`maxRuntimeSeconds` 与 `externalLabels`）。 |
| `GET /v1/workspaces/{ws}/trainingJobs` | `WORKSPACE_VIEWER+` | 毫秒级分页筛选活跃与终态永久归档的历史训练任务（直接查中心 PG，零子集群压力；支持 `/v1/workspaces/-/trainingJobs` 跨空间检索与 `externalLabels` 过滤）。 |
| `GET /v1/workspaces/{ws}/trainingJobs/{job}` | `WORKSPACE_VIEWER+` | 查询训练任务详情、当前轮次 `attempt`、`activeWorkers`/`readyWorkers`、`suspectedBadNodes[]`、`attemptHistory[]`、标准化 `diagnosis` 与边缘日志/指标端点。 |
| `POST /v1/workspaces/{ws}/trainingJobs/{job}:cancel` | `WORKSPACE_MEMBER+` | 终止排队或运行中的训练任务，两阶段确认清理子集群 CRD、实时释放队列配额并原子结算尾部卡时。 |
| `POST /v1/workspaces/{ws}/trainingJobs/{job}:dumpStacks` | `WORKSPACE_MEMBER+` | **一键全组进程调用栈快照采集**：并发非破坏性采样全部活跃 Worker 的 Python/C++ 调用栈并按指纹聚类分组，5 秒内定位多机 NCCL Hang 慢节点或死锁代码行。 |
| `POST /v1/workspaces/{ws}/trainingJobs/{job}:execSession` | `WORKSPACE_MEMBER+` | 校验操作者权限与目标 `workerRank` 归属后，签发 15 分钟短效 Ed25519 STS 令牌与边缘排障终端会话坐标，用于原地进入指定 Rank 容器排障（全程不暴露子集群 `kube-apiserver`）。 |
| `DELETE /v1/workspaces/{ws}/trainingJobs/{job}` | `WORKSPACE_MEMBER+` | 软删除终态历史任务记录（保留已生成的不可变 `meteringRecords` 账单依据）。 |
| `POST /v1/workspaces/{ws}/trainJobGroups` | `WORKSPACE_MEMBER+` | 创建声明式超参网格 / 批量实验组（声明参数矩阵、`maxParallelism` 滑动并发窗口与 `failurePolicy=CONTINUE\|FAIL_FAST`）。 |
| `GET /v1/workspaces/{ws}/trainJobGroups` | `WORKSPACE_VIEWER+` | 分页查询批量任务组列表与各子作业完成统计（支持 `-` 跨空间检索）。 |
| `GET\|DELETE /v1/workspaces/{ws}/trainJobGroups/{group}` | `WORKSPACE_VIEWER+` / `MEMBER+` | 查询批量任务组明细与子作业列表，或删除已终结任务组。 |
| `POST /v1/workspaces/{ws}/trainJobGroups/{group}:cancel` | `WORKSPACE_MEMBER+` | 一键取消任务组内全部排队与运行中的子训练任务。 |
| `POST /v1/workspaces/{ws}/benchmarkSuites` | `WORKSPACE_ADMIN+` / `PLATFORM_ADMIN` | 提交千卡集群自动化硬件验收压测套件：`NCCL_MATRIX`（阶梯集合通信矩阵 + 低于阈值自动**二分法慢卡定位**）、`PARALLEL_STORAGE_IO`（并行存储并发 Checkpoint Direct I/O 压测）、`LLM_CONVERGENCE_BURN_IN`（千卡线性扩展效率与 MFU 烤机）。 |
| `GET /v1/workspaces/{ws}/benchmarkSuites` | `WORKSPACE_VIEWER+` | 分页查询压测套件列表及历史验收结果。 |
| `GET\|DELETE /v1/workspaces/{ws}/benchmarkSuites/{suite}` | `WORKSPACE_VIEWER+` / `ADMIN+` | 查询验收报告（`results[]`、`busbwGBps`、`scalingEfficiency`、`culpritNodes[]` 故障节点清单与 `passed` 结论）或删除记录。 |
| `POST /v1/workspaces/{ws}/benchmarkSuites/{suite}:cancel` | `WORKSPACE_ADMIN+` | 中止运行中的压测任务。 |

#### （3）在线推理服务（`InferenceService`）

| 方法与路由 | 权限级别 | 功能说明 |
| :--- | :--- | :--- |
| `POST /v1/workspaces/{ws}/inferenceServices` | `WORKSPACE_MEMBER+` | 部署在线推理服务（引擎预设 `VLLM`/`SGLANG`/`TRITON`/`CUSTOM`；支持单机有序实例、跨机 LWS `distributed` 显存分片、`llm-d` `disaggregated` P/D 分离、`prefixCacheRouting`；三模访问开关 `internal`/`externalAPI`/`externalWebUI`；自动/手动分批与金丝雀升级策略 `rollout`；三模扩缩容含 `cronSchedules` 定时缩至 `0`）。 |
| `GET /v1/workspaces/{ws}/inferenceServices` | `WORKSPACE_VIEWER+` | 分页查询在线推理服务列表（支持 `/v1/workspaces/-/inferenceServices` 跨空间检索）。 |
| `GET /v1/workspaces/{ws}/inferenceServices/{svc}` | `WORKSPACE_VIEWER+` | 查询服务详情、八态生命周期 `phase`、`currentRevision`/`targetRevision`、逐实例明细 `instances[]`（含版本号标识）、内外网及白标 `endpoints`（`internalUrl`/`externalApiUrl`/`externalWebUiUrl`）。 |
| `PATCH /v1/workspaces/{ws}/inferenceServices/{svc}` | `WORKSPACE_MEMBER+` | 在线更新镜像、模型版本、启动参数、规格、访问开关、金丝雀流量权重（`canaryTrafficPercent`）或扩缩容规则（支持自动滚动或手动分批零断流升级）。 |
| `POST /v1/workspaces/{ws}/inferenceServices/{svc}:scale` | `WORKSPACE_MEMBER+` | 快速调整副本数 `replicas`（支持设为 `0` 释放全部 GPU 显存并结算尾部卡时；缩容时支持传入 `scaleInInstances[]` 精确摘除指定实例名/序号）。 |
| `POST /v1/workspaces/{ws}/inferenceServices/{svc}:pauseRollout` | `WORKSPACE_MEMBER+` | 暂停正在进行的滚动/分批/金丝雀升级。 |
| `POST /v1/workspaces/{ws}/inferenceServices/{svc}:advanceRolloutBatch` | `WORKSPACE_MEMBER+` | 手动分批升级（`MANUAL_BATCH`）门控放行下一批次实例升级。 |
| `POST /v1/workspaces/{ws}/inferenceServices/{svc}:resumeRollout` | `WORKSPACE_MEMBER+` | 恢复并推进剩余全量实例升级至目标版本。 |
| `POST /v1/workspaces/{ws}/inferenceServices/{svc}:recreateInstances` | `WORKSPACE_MEMBER+` | 对指定的单台或多台异常实例（`instanceNames[]`）按可用性预算依次优雅 SSE 排空并原地重建。 |
| `POST /v1/workspaces/{ws}/inferenceServices/{svc}:clone` | `WORKSPACE_MEMBER+` | 一键克隆现有服务配置为全新推理服务（支持覆写 `name`/`image`/`modelVersion`/`args` 并行压测对比）。 |
| `POST /v1/workspaces/{ws}/inferenceServices/{svc}:rotateApiKey` | `WORKSPACE_MEMBER+` | 轮换该推理服务对外 OpenAI 兼容端点的访问 API Key（支持平滑过渡窗口）。 |
| `DELETE /v1/workspaces/{ws}/inferenceServices/{svc}` | `WORKSPACE_MEMBER+` | 下线推理服务、释放全部算力并结算尾部卡时。 |

---

### 2.8 域八：可观测性告警规则（控制面）

（高频日志检索、硬件与 LLM 指标查询及沙箱化 PromQL/LogsQL 由直连边缘数据面承载，详见 [§4 直连边缘数据面规范](#4-直连边缘数据面规范零-hub-带宽瓶颈--零中心库依赖)）

| 方法与路由 | 权限级别 | 功能说明 |
| :--- | :--- | :--- |
| `POST /v1/workspaces/{ws}/alertRules` | `WORKSPACE_MEMBER+` | 创建租户级计算负载异常告警规则（如 `gpu_tensor_idle` 训练疑似卡死、`infer_ttft_p95`、`infer_kv_cache_high`、`oom_killed`、`hardware_fault`）及通知回调 `webhookUrl`（底层编译强制锁死 `namespace="ws-{id}"` 防越权）。 |
| `GET /v1/workspaces/{ws}/alertRules` | `WORKSPACE_VIEWER+` | 分页查询空间内已配置的告警规则与最近触发状态。 |
| `GET\|PATCH\|DELETE /v1/workspaces/{ws}/alertRules/{rule}` | `WORKSPACE_VIEWER+` / `MEMBER+` | 查看、修改阈值/回调地址或删除告警规则。 |

---

### 2.9 域九：实验性高阶模块（Experimental / Alpha，按需开启）

仅当目标算力集群在 `charts/kp-cluster` 中显式启用 `modules.rl=true` 或 `modules.sandbox=true` 时开放：

| 方法与路由 | 模块 | 功能说明 |
| :--- | :--- | :--- |
| `POST /v1/workspaces/{ws}/rlJobs` | `modules/rl` | 提交后训练强化学习作业（GRPO / PPO / Agentic RL / VLA RL；独立配置 `rollout`、`environment`、`trainer` 三角色池与 `maxPolicyStaleness`，底层自动执行跨角色池联合原子准入防死锁）。 |
| `GET /v1/workspaces/{ws}/rlJobs` | `modules/rl` | 分页查询强化学习作业列表（支持 `-` 跨空间检索）。 |
| `GET\|DELETE /v1/workspaces/{ws}/rlJobs/{job}` | `modules/rl` | 查询三角色池运行状态、当前策略步数、边缘日志/指标端点或删除历史记录。 |
| `POST /v1/workspaces/{ws}/rlJobs/{job}:cancel` | `modules/rl` | 终止运行中的强化学习作业并原子释放三角色池算力与结算尾账。 |
| `POST\|GET /v1/clusters/{cluster}/sandboxPools` | `modules/sandbox` | 平台管理员创建或查询基于 gVisor / Kata 的安全沙箱常驻热池（配置 `warmPoolSize`、`image`、`diskLimitGiB`、`runtimeClass`，更新镜像自动触发热池滚动换血）。 |
| `GET\|PATCH\|DELETE /v1/clusters/{cluster}/sandboxPools/{pool}` | `modules/sandbox` | 查看热池空闲水位（`warmCount`/`claimedCount`）、调整池容量/镜像或销毁热池。 |
| `POST /v1/workspaces/{ws}/sandboxClaims` | `modules/sandbox` | **百毫秒级 CAS 原子领用干净安全沙箱**（传入 `sandboxPool`、`ttlSeconds`、可选 `bootstrapFiles`），返回短效直连执行端点 `endpoints.execUrl` 与 `expiresAt`。 |
| `GET /v1/workspaces/{ws}/sandboxClaims` | `modules/sandbox` | 分页查询活跃及历史沙箱租约。 |
| `GET /v1/workspaces/{ws}/sandboxClaims/{claim}` | `modules/sandbox` | 查询单个沙箱租约状态与到期时间。 |
| `POST /v1/workspaces/{ws}/sandboxClaims/{claim}:release` | `modules/sandbox` | 主动归还并 5 秒内强制销毁脏沙箱（绝不复用，池异步补充全新实例）。 |

---

## 3. 核心接口 JSON 报文示例

### 3.1 示例一：渠道商开通子租户、创建全局工作空间并绑定集群队列

```http
POST /v1/tenants?tenantId=partnerA-cust88
Authorization: Bearer <partner_a_token>
Content-Type: application/json

{
  "displayName": "Autonomous Driving Customer 88",
  "type": "SUB_TENANT",
  "parentTenant": "tenants/partner-a",
  "customDomain": "ai.cust88.example.com",
  "maxTotalGpus": 64
}
```

```http
POST /v1/workspaces?workspaceId=partnerA-cust88-ad
Authorization: Bearer <partner_a_token>
Content-Type: application/json

{
  "displayName": "Autonomous Driving Model Team",
  "tenant": "tenants/partnerA-cust88",
  "externalLabels": {
    "subTenantId": "cust_88",
    "projectCode": "ad-v4"
  }
}
```

```http
POST /v1/workspaces/partnerA-cust88-ad/queues?queueId=ulcb02-h100-train
Authorization: Bearer <partner_a_token>
Content-Type: application/json

{
  "cluster": "clusters/cn-ulcb-02",
  "resourcePool": "h100-80g-ib",
  "guaranteedGpus": 8,
  "burstGpus": 32,
  "priorityClass": "HIGH",
  "preemptionPolicy": "LOWER_PRIORITY"
}
```

### 3.2 示例二：声明 `GLOBAL_S3` 与 `CLUSTER_LOCAL` 存储卷

```http
POST /v1/workspaces/partnerA-cust88-ad/volumes?volumeId=global-s3-datasets
Authorization: Bearer <access_token>
Content-Type: application/json

{
  "scope": "GLOBAL_S3",
  "kind": "OBJECT_MOUNT",
  "objectStorage": {
    "endpoint": "https://s3.ai-platform.internal",
    "region": "cn-north",
    "bucket": "ad-corpus-2026",
    "prefix": "driving-v4/",
    "accessKey": "AKIA...",
    "secretKey": "SECRET...",
    "readOnly": true,
    "cacheSizeGiB": 200
  }
}
```

```http
POST /v1/workspaces/partnerA-cust88-ad/volumes?volumeId=ulcb02-lustre-ckpt
Authorization: Bearer <access_token>
Content-Type: application/json

{
  "scope": "CLUSTER_LOCAL",
  "kind": "SHARED_VOLUME",
  "cluster": "clusters/cn-ulcb-02",
  "storageClass": "lustre-allflash",
  "capacityGiB": 10240
}
```

### 3.3 示例三：创建持久化开发机（`DevBox`）与一键固化镜像（`:commitImage`）

```http
POST /v1/workspaces/partnerA-cust88-ad/devBoxes?devBoxId=qwen-dev-01&requestId=2f1e0a3c-44b1-4b2a-91fa-100000000001
Authorization: Bearer <access_token>
Content-Type: application/json

{
  "displayName": "Qwen3 Interactive DevBox",
  "queue": "workspaces/partnerA-cust88-ad/queues/ulcb02-h100-train",
  "instanceType": "gpu-h100-1x",
  "image": "registry.internal/public/pytorch:2.5-cuda12.4",
  "systemDiskGiB": 100,
  "idleShutdownMinutes": 60,
  "enableContainerBuild": true,
  "extraPorts": [
    { "name": "jupyter", "port": 8888 },
    { "name": "tensorboard", "port": 6006 }
  ],
  "mounts": [
    {
      "volume": "workspaces/partnerA-cust88-ad/volumes/ulcb02-lustre-ckpt",
      "mountPath": "/workspace/shared",
      "readOnly": false
    }
  ]
}
```

```json
// Response: 201 Created
{
  "name": "workspaces/partnerA-cust88-ad/devBoxes/qwen-dev-01",
  "uid": "dvb-ulcb02-3a7c9e12",
  "etag": "\"gen-1\"",
  "cluster": "clusters/cn-ulcb-02",
  "phase": "DEPLOYING",
  "deployStage": "PULLING_IMAGE",
  "endpoints": {
    "sshHost": "ssh.ulcb02.ai-platform.com",
    "sshPort": 22,
    "sshUsername": "partnerA-cust88-ad.qwen-dev-01",
    "webTerminalUrl": "https://term.ulcb02.ai-platform.com/dvb-ulcb02-3a7c9e12",
    "extraPortUrls": {
      "jupyter": "https://8888-qwen-dev-01-partnerA-cust88-ad.preview.ulcb02.ai-platform.com"
    },
    "logStreamUrl": "https://logs.ulcb02.ai-platform.com/v1/streams/dvb-ulcb02-3a7c9e12",
    "metricsUrl": "https://metrics.ulcb02.ai-platform.com/v1/workloads/dvb-ulcb02-3a7c9e12"
  }
}
```

```http
POST /v1/workspaces/partnerA-cust88-ad/devBoxes/qwen-dev-01:commitImage
Authorization: Bearer <access_token>
Content-Type: application/json

{
  "repository": "qwen3-train",
  "tags": ["v1.0"],
  "scopes": ["devbox", "train"],
  "useVolumeSnapshot": true,
  "commitMessage": "Install flash-attn 2.7 and megatron-core"
}
```

### 3.4 示例四：提交分布式训练任务（`TrainingJob`）与调用栈采集（`:dumpStacks`）

```http
POST /v1/workspaces/partnerA-cust88-ad/trainingJobs?trainingJobId=qwen3-pretrain-01&requestId=550e8400-e29b-41d4-a716-446655440000
Authorization: Bearer <access_token>
Content-Type: application/json

{
  "displayName": "Qwen3-72B Stage1 Pretrain",
  "queue": "workspaces/partnerA-cust88-ad/queues/ulcb02-h100-train",
  "externalLabels": {
    "subTenantId": "cust_88",
    "orderId": "ord_99201"
  },
  "framework": {
    "type": "PYTORCH_DDP",
    "workerReplicas": 4
  },
  "runtime": {
    "image": "registry.internal/partnerA-cust88-ad/qwen3-train:v1.0",
    "command": ["torchrun", "--nproc_per_node=8", "pretrain.py"],
    "env": {
      "NCCL_DEBUG": "WARN"
    },
    "resourcesPerReplica": {
      "instanceType": "gpu-h100-8x",
      "rdma": true
    },
    "mounts": [
      {
        "volume": "workspaces/partnerA-cust88-ad/volumes/global-s3-datasets",
        "mountPath": "/mnt/datasets",
        "readOnly": true
      },
      {
        "volume": "workspaces/partnerA-cust88-ad/volumes/ulcb02-lustre-ckpt",
        "mountPath": "/mnt/checkpoints",
        "readOnly": false
      }
    ]
  },
  "schedulingPolicy": {
    "topologyAffinity": "PREFERRED_TOR",
    "maxRetries": 3,
    "isolateSuspectedNodes": true,
    "maxRuntimeSeconds": 259200,
    "preemptible": false
  }
}
```

```json
// Response: 201 Created
{
  "name": "workspaces/partnerA-cust88-ad/trainingJobs/qwen3-pretrain-01",
  "uid": "trj-ulcb02-9f8e7d6c5b",
  "etag": "\"gen-1\"",
  "cluster": "clusters/cn-ulcb-02",
  "queue": "workspaces/partnerA-cust88-ad/queues/ulcb02-h100-train",
  "phase": "QUEUED",
  "desiredState": "PRESENT",
  "attempt": 1,
  "diagnosis": {
    "code": "OK",
    "message": "Queued for 32x NVIDIA_H100_80GB gang admission"
  },
  "endpoints": {
    "logStreamUrl": "https://logs.ulcb02.ai-platform.com/v1/streams/trj-ulcb02-9f8e7d6c5b",
    "metricsUrl": "https://metrics.ulcb02.ai-platform.com/v1/workloads/trj-ulcb02-9f8e7d6c5b"
  },
  "createTime": "2026-11-21T09:15:00Z"
}
```

### 3.5 示例五：部署在线推理服务（含分批灰度、定时缩至 0 与指定实例缩容）

```http
POST /v1/workspaces/partnerA-cust88-ad/inferenceServices?inferenceServiceId=qwen3-chat-api
Authorization: Bearer <access_token>
Content-Type: application/json

{
  "displayName": "Qwen3-72B Production Chat API",
  "queue": "workspaces/partnerA-cust88-ad/queues/ulcb02-h100-train",
  "engine": "VLLM",
  "image": "registry.internal/public/vllm-openai:v0.7.2",
  "instanceType": "gpu-h100-4x",
  "replicas": 4,
  "port": 8000,
  "args": ["--served-model-name=qwen3-72b", "--tensor-parallel-size=4"],
  "mounts": [
    {
      "modelVersion": "workspaces/partnerA-cust88-ad/models/qwen3-72b/versions/fp8-v1",
      "mountPath": "/models/qwen3",
      "readOnly": true
    }
  ],
  "accessModes": {
    "internal": true,
    "externalApi": true,
    "externalWebUi": false
  },
  "rollout": {
    "strategy": "CANARY",
    "mode": "MANUAL_BATCH",
    "batchSize": 1,
    "canaryTrafficPercent": 10
  },
  "autoscaling": {
    "minReplicas": 1,
    "maxReplicas": 16,
    "targetRequestsWaiting": 8,
    "targetKvCacheUsagePercent": 80,
    "cronSchedules": [
      { "name": "night-zero", "cron": "0 2 * * *", "timeZone": "Asia/Shanghai", "targetReplicas": 0 },
      { "name": "morning-warm", "cron": "30 8 * * *", "timeZone": "Asia/Shanghai", "targetReplicas": 4 }
    ]
  }
}
```

```http
// 指定摘除 #1 与 #2 号实例将副本从 4 缩至 2（保留健康 #0 与 #3）
POST /v1/workspaces/partnerA-cust88-ad/inferenceServices/qwen3-chat-api:scale
Authorization: Bearer <access_token>
Content-Type: application/json

{
  "replicas": 2,
  "scaleInInstances": ["qwen3-chat-api-1", "qwen3-chat-api-2"]
}
```

### 3.6 示例六：游标增量拉取秒级计量账单切片与一键冻结

```http
GET /v1/tenants/partner-a/meteringRecords?includeSubTenants=true&pageSize=2&pageToken=eyJ...
Authorization: Bearer <partner_a_token>
```

```json
{
  "meteringRecords": [
    {
      "recordId": "trj-ulcb02-9f8e7d6c5b_1795251600",
      "tenant": "tenants/partnerA-cust88",
      "parentTenant": "tenants/partner-a",
      "workspace": "workspaces/partnerA-cust88-ad",
      "cluster": "clusters/cn-ulcb-02",
      "workloadUid": "trj-ulcb02-9f8e7d6c5b",
      "workloadKind": "TRAINING_JOB",
      "resourceType": "NVIDIA_H100_80GB",
      "quantity": 32,
      "usageSeconds": 3600,
      "windowStart": "2026-11-21T09:00:00Z",
      "windowEnd": "2026-11-21T10:00:00Z",
      "externalLabels": {
        "subTenantId": "cust_88",
        "orderId": "ord_99201"
      }
    }
  ],
  "nextPageToken": "eyJsYXN0SWQiOi..."
}
```

```http
// 外部计费系统判定子租户欠费后触发一键停机止损
POST /v1/tenants/partnerA-cust88:suspend
Authorization: Bearer <partner_a_token>
Content-Type: application/json

{
  "reason": "INSUFFICIENT_BALANCE"
}
```

### 3.7 示例七：签发 15 分钟边缘数据面降权 STS 令牌

```http
POST /v1/sts/token
# （兼容别名：POST /v1/iam:mintScopedToken）
Authorization: Bearer <access_token>
Content-Type: application/json

{
  "workspace": "partnerA-cust88-ad",
  "resource": "trainjobs/qwen3-pretrain-01",
  "actions": ["logs.read", "metrics.read"],
  "ttlSeconds": 900
}
```

```json
{
  "token": "eyJhbGciOiJFZERTQSIsImtpZCI6Imt1YmVwb3J0LWVkMjU1MTktMDEifQ...",
  "tokenType": "Bearer",
  "expiresAt": "2026-11-21T09:30:00Z"
}
```

---

## 4. 直连边缘数据面规范（旁路 API 网关 · 零外置库依赖）

遵循**“大带宽数据面不经过控制面 API 网关”**铁律，工作负载响应中的 `endpoints` 直接指向集群边缘数据面网关（多集群扩展时可按集群或白标域名路由）。各边缘网关本地缓存 `GET /.well-known/jwks.json`（兼容别名 `/v1/.well-known/jwks.json`）公钥集离线验证 15 分钟 Ed25519 STS JWT，即使 API 网关维护重启，边缘数据面依然零抖动运行（多集群扩展中无公网出口的私有 BYOC `TUNNEL` 集群自动透明回退经 `kp-hub` mTLS 反向隧道转发）：

### 4.1 边缘可观测性网关（`kp-o11y-gateway`：VictoriaLogs + VictoriaMetrics）

| 边缘数据面接口 | 查询参数 | 用途与租户隔离机制 |
| :--- | :--- | :--- |
| **实时与归档多维日志**<br>`GET /v1/streams/{workload_uid}` | `follow=true\|false`、`rank=0\|all`、`role`、`attempt=latest\|1`、`grep`、`since`、`until`、`limit` | 支持 `Accept: text/plain` 与 `application/x-ndjson`/`text/event-stream`；终态任务 CRD 在延迟 5 分钟清理前已完成尾部日志排空，历史日志永久可查于 VictoriaLogs。 |
| **标准化硬件与 LLM 指标**<br>`GET /v1/workloads/{workload_uid}/metrics` | `profile=overview\|gpu\|rdma\|llm\|storage`、`start`、`end`、`step=15s`、`groupBy=pod\|gpu\|rank` | 返回归一化指标序列（`gpu.sm_active_ratio`、`gpu.tensor_active_ratio`、`gpu.hbm_used_bytes`、`rdma.*`、`llm.ttft_p95_seconds`、`llm.itl_p95_seconds`、`llm.kv_cache_used_ratio`、`llm.requests_waiting`），屏蔽底层 DCGM/vLLM 指标名差异。 |
| **故障归因诊断**<br>`GET /v1/workloads/{workload_uid}/diagnostics` | `includeLogTail=true`、`window=30m` | 聚合生命周期 `events[]`、容器退出码/`OOMKilled`、多机慢节点偏斜度 `stragglerRanks[]` 与**脱敏物理节点硬件异常归因**。 |
| **沙箱化原生 PromQL / LogsQL**<br>`GET\|POST /v1/workspaces/{ws}/prometheus/api/v1/{query,query_range,series,labels}`<br>`POST /v1/workspaces/{ws}/logs/query` | 标准 Prometheus / LogsQL 参数 | 边缘网关验证 STS JWT 作用域并在语法树（AST）层强制重写注入 `namespace="ws-{id}"`，可直接作为租户级 Grafana 数据源接入。 |

### 4.2 边缘 SSH、在线推理、流式文件与安全沙箱执行通道

| 边缘数据面通道 | 入口地址来源 | 鉴权与数据流特征 |
| :--- | :--- | :--- |
| **Edge SSH Gateway（`sshpiperd`）** | `devBox.endpoints.sshHost:sshPort` | 单端口用户名路由（`{ws}.{box}`），双跳公钥鉴权 + 后端 HostKey 钉死防 MITM；Web Terminal 与 `extraPorts` 预览链接凭 15 分钟 Ed25519 STS JWT 离线验签直连。 |
| **Edge Inference Gateway（Envoy / Gateway API）** | `inferenceService.endpoints.externalApiUrl` | 自动绑定平台域名或渠道商白标 `tenants.custom_domain`，边缘校验推理 API Key 或 STS JWT，支持 Stable/Canary 流量权重切分与 600s SSE 流式零缓冲。 |
| **Edge File Transfer（`kp-fileagent`）** | `kp-hub` 边缘代理或隧道端点 | 按需 `<1s` 唤醒、空闲 30m 缩至 0，提供 `Range` 断点续传与 Tar-Slip 安全防护流式读写。 |
| **Edge Sandbox Exec（`sandbox-agent`）** | `sandboxClaim.endpoints.execUrl` | 持 15 分钟 STS JWT 直连 `POST {execUrl}/exec`（支持超时进程组 `-pgid` 熔断）与 `PUT\|GET {execUrl}/files`，用完即毁零残留。 |
