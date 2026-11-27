# KubePort 全功能 REST API 参考规范（Google AIP `/v1`）

本手册面向**将 KubePort 集成至自有 AI 平台、垂直 SaaS 应用、MLOps 流水线、Web 控制台、AI Agent 编排系统或商业算力分销后端的研发与集成团队**，严格对齐 `apiserver/`、`pkg/kinds/kinds.go`、`pkg/schema/schema.go` 与 `apis/*/v1alpha1/types.go` 的实际契约，完整定义 KubePort REST API（`/v1/...`）的全部功能领域接口、通用协议与鉴权体系、核心 JSON 请求/响应报文以及直连边缘数据面规范。

> **接口边界与单集群契约说明**：
> - **唯一对外对接面**：`kp-apiserver`（随 `charts/kp-cluster` `api.enabled=true` 部署，零外部数据库、零反向隧道）对外暴露 **`/v1` HTTPS RESTful JSON API**（配套 OpenAPI 3.1 `GET /v1/openapi.json` 及零构建开发调试 `/` & `/docs` Inspector，不提供 gRPC / ConnectRPC）；
> - 底层算力集群的 Kubernetes Operator、**32 个** CRD（11 个 `*.scclabs.dev/v1alpha1` API Group）与 `kube-apiserver` 仅作为内部执行引擎，**不向业务方或用户开放直连对接**；
> - **开箱即用核心路由（以运行实例 `GET /v1/openapi.json` 为准）**：`GET /v1/version`、`/.well-known/jwks.json`、`POST /v1/sts/token`（别名 `/v1/iam:mintScopedToken`）、`GET /v1/whoami`、`GET|POST /v1/auth/verify`（L7 网关转发鉴权）、`GET /v1/overview`、`GET /v1/inventory`、`/v1/workspaces*`（单一工作空间原语，含 `:suspend`/`:unsuspend`）、**纯物理用量汇总与游标 Outbox** `/v1/metering` & `/v1/workspaces/{workspace}/metering` & `/v1/metering/records` & `/v1/workspaces/{workspace}/meteringRecords`、32 个 CRD 集合 `/v1/{collection}` & `/v1/workspaces/{workspace}/{collection}`、声明式 `POST /v1/apply`（Server-Side Apply），以及卷文件转发 `/v1/workspaces/{workspace}/volumes/{volume}/fs/{ls,cat,put}`（及 `/v1/volumes/{volume}/fs/{ls,cat,put}`）。用户管理、商业钱包、定价与包节点订单见 [`kubeport-cloud/`](../../kubeport-cloud/docs/api-and-reconciliation.md)。

---

## 1. 通用协议约定、认证鉴权与错误规范

### 1.1 纯 RESTful JSON 契约与 HTTP 方法规则

| 约定项 | 实际服务端行为与规范 |
| :--- | :--- |
| **传输协议与契约** | 仅提供标准 HTTP/HTTPS `application/json` REST 接口（不提供 gRPC / ConnectRPC），通过 `GET /v1/openapi.json` 暴露唯一机器可读的 **OpenAPI 3.1** 契约（由 `pkg/kinds` 与 `pkg/schema` 自动生成）。 |
| **资源集合命名（32 个 CRD）** | 均使用小写复数集合名：`workspaces`、`instancetypes`、`resourcepools`、`sshkeys`、`queues`、`devboxes`、`clusterimages`、`imageregistries`、`imagerepositories`、`imagebuilds`、`sharedvolumes`、`publicdata`、`clouddisks`、`objectmounts`、`models`、`modelversions`、`datasets`、`datasetversions`、`trainjobs`、`trainjobgroups`、`benchmarksuites`、`inferservices`、`rljobs`、`sandboxpools`、`sandboxes`、`sandboxclaims`、`sshgateways`、`sshroutes`、`httpgateways`、`gatewayroutes`、`networkaccesspolicies`、`usagerecords`。 |
| **HTTP 动词约束（声明式修改统一走 SSA）** | • 所有 CRD 集合 `/v1/{collection}`、`/v1/workspaces/{ws}/{collection}` **仅支持 `GET`、`POST`（创建或 `:action`）、`DELETE`**（对 CRD 路径发送 `PATCH` / `PUT` 返回 `405 METHOD_NOT_ALLOWED`）；<br>• 对已存在 CRD 对象执行字段更新、配额调整或网络配置变更时，统一通过 **`POST /v1/apply`** 提交 **Server-Side Apply** YAML/JSON（支持 `?dryRun=true`，服务端自动剥离只读 `status` 与受管 `metadata` 字段）。 |
| **列表查询参数与跨空间列表** | • 通用 CRD 列表仅支持 **`?labelSelector=`**、**`?view=full`**（返回完整清单而非摘要投影）与 `clusterimages` 专用的 **`?scope=devbox|train|infer|rl|sandbox`**；<br>• 跨工作空间集群级查询使用 **`GET /v1/{collection}`**（由上层 `kubeport-cloud` 按租户视图过滤；暂不支持 `/v1/workspaces/-/{collection}` 通配路径或 AIP-160 `filter`/`pageSize`）；<br>• 游标分页目前仅用于计量 Outbox **`GET /v1/metering/records`** 与 **`GET /v1/workspaces/{ws}/meteringRecords`**（参数 `from`、`to`、`metric`、`page_size`、`page_token`）。 |
| **幂等创建（Idempotency）** | `POST /v1/*` 识别标准请求头 **`Idempotency-Key`**（兼容 **`X-Kubeport-Idempotency-Key`**），在内存缓存 `24h` 内对相同方法/路径/Body 的超时重试原样返回首次响应（并发/同 Key 不同 Body 返回 `409 IDEMPOTENCY_CONFLICT`）；对象创建亦写入 `kubeport.scclabs.dev/idempotency-key` 注解。 |
| **自定义动作 `:action`** | 通用 CRD 动作：`POST /v1/workspaces/{ws}/{collection}/{name}:{action}`：<br>• Merge-Patch 控制类：`:stop`、`:suspend`、`:freeze`、`:start`、`:resume`、`:unsuspend`、`:unfreeze`、`:pause`、`:unpause`、`:scale`、`:rollout`、`:resize`、`:release`、`:enable`、`:disable`；<br>• 专用处理类：`GET .../{name}:logs`（`DevBox`/`TrainJob`/`InferService`/`RLJob`/`Sandbox`/`ImageBuild`）、`POST .../devboxes/{name}:commitImage`（别名 `:commit`）、`POST|GET .../sandboxclaims/{name}:{exec,upload,download}`、`POST .../trainjobs/{name}:exec`（请求体 `{"command":[...],"rank":N}`，`rank` 默认 `0`，服务端按 `kubeport.scclabs.dev/job` + `kubeport.scclabs.dev/rank` 标签解析 Pod，返回 `{stdout,stderr,exitCode,truncated}`）、`POST .../trainjobs/{name}:dumpStacks`（请求体 `{"ranks":[...],"timeoutSeconds":N,"container":"...","command":[...]}` 全部可选：默认采集**每个** rank、用内置 `py-spy` 采样器、每 rank 15s 超时；返回 `{job,command,collected,failed,groups:[{stack,ranks}],ranks:[{rank,pod,exitCode,group,error,truncated}]}`，栈相同的 rank 被折成一组且组按规模升序排列；某个 rank 超时或失败只写在它的 `error` 里，HTTP 仍为 200）。 |

### 1.2 认证凭证、转发鉴权与 15 分钟 Ed25519 STS 令牌

| 凭证形态 | 适用场景 | 鉴权与验签机制 |
| :--- | :--- | :--- |
| **API Key（`kp_sk_...`）** | 集群管理员、CI/CD、AI Agent 自动化直连单集群 | 通过 `Authorization: Bearer kp_sk_...` 接入单集群无状态 `kp-apiserver`，经 SHA-256 恒定时间哈希比对后，以 `kp-apiserver` 自身最小权限 ServiceAccount 直接操作集群。 |
| **Trusted JWKS JWT** | `kubeport-cloud` 多集群透传（含多租户 RBAC 鉴权） | 上层 `kubeport-cloud` 统一裁决用户/角色/工作空间权限，并签发 60 秒 `EdDSA`/`RS256` JWT；下游 `kp-apiserver` 通过 `--trusted-jwks-url` / `--trusted-jwt-issuer` 离线验签放行。 |
| **边缘转发鉴权（`/v1/auth/verify`）** | `GatewayRoute`（`authMode: workspace-member`） | Envoy Gateway `SecurityPolicy` (`extAuth`) 将 Bearer Token / API Key 或 STS JWT 转发至 `GET|POST /v1/auth/verify` 验证凭证有效性及可选 `workspace` 作用域。 |
| **15 分钟 Ed25519 STS JWT** | **直连集群边缘数据面**（推理/预览网关、规划中边缘观测栈） | 调用 `POST /v1/sts/token`（别名 `POST /v1/iam:mintScopedToken`）签发限定单 `workspace` / `resource` / `scope` / `audience` 的短效 JWT；各边缘网关缓存 `GET /.well-known/jwks.json` 离线验签。 |

### 1.3 统一结构化错误包络（`apiserver/api/api.go`）

所有 `4xx / 5xx` 响应严格返回四字段 JSON 包络（无外层 `details` 对象）：

```json
{
  "code": "FORBIDDEN",
  "message": "requested workspace exceeds caller scope",
  "hint": "specify a workspace listed in GET /v1/whoami",
  "retryable": false
}
```

| HTTP 状态码 | 标准错误码 (`code`) | 典型触发场景 |
| :--- | :--- | :--- |
| `400` | `BAD_REQUEST` | JSON/YAML 语法非法、参数格式错误（如时间窗非 RFC3339、非法主机名、缺少必填字段） |
| `401` | `UNAUTHENTICATED` | Bearer Token / 会话令牌缺失、格式错误或已过期 |
| `403` | `FORBIDDEN` | RBAC 权限不足、越权访问其他 `Workspace`、非平台管理员写 `ResourcePool` / 创建 `Workspace`、成员伪造 `SSHKey.spec.owner` |
| `404` | `NOT_FOUND` | 目标 CRD 资源、工作空间、用户或定价规则不存在 |
| `405` | `METHOD_NOT_ALLOWED` | 对 CRD 集合使用不支持的 `PATCH` / `PUT` 等 HTTP 方法 |
| `409` | `ALREADY_EXISTS` / `CONFLICT` / `IDEMPOTENCY_CONFLICT` | 同名资源已存在、乐观并发 `resourceVersion` 冲突、同一 `Idempotency-Key` 提交了不同 Body |
| `413` | `PAYLOAD_TOO_LARGE` | 请求体超过网关上限 |
| `422` | `INVALID` | Kubernetes API / OpenAPI Schema 校验失败或字段取值不合法 |
| `429` | `RATE_LIMITED` | 请求速率触发限流阈值（`retryable: true`） |
| `502` / `503` | `CLUSTER_ERROR` / `CLUSTER_REQUIRED` / `NO_CLUSTER` / `CLUSTER_BUSY` | 集群上游 K8s API 异常（`retryable: true`）、未就绪或限流繁忙 |

---

## 2. 控制面全功能 REST 路由总览

### 2.1 域一：身份认证、用户管理、元信息与声明式 Apply

| 方法与路由 | 权限级别 | 功能说明 |
| :--- | :--- | :--- |
| `GET /v1/version` | 公开 | 返回构建版本与品牌信息。 |
| `GET /v1/kinds` | 公开 / 已认证 | 返回已注册的 32 个 CRD 元数据列表（Group、Plural、Scope、Aliases）。 |
| `GET /v1/openapi.json` | 公开 | 获取基于 `pkg/kinds` 与 `pkg/schema` 自动生成的完整 OpenAPI 3.1 JSON 契约（`/docs` 提供离线调试页面）。 |
| `GET /.well-known/jwks.json`（别名 `/v1/.well-known/jwks.json`） | 公开 | 暴露 Ed25519 STS 公钥集（RFC 8037 OKP JWKS），供边缘网关离线验签。 |
| `GET /v1/auth/methods` | 公开 | 返回支持的登录方式（`password` / `oidc` / `jwt`）。 |
| `POST /v1/auth/login` \| `POST /v1/auth/logout` | 公开 / 已认证 | 口令认证换取 12h 会话令牌或注销会话。 |
| `GET /v1/auth/oidc/start` \| `GET /v1/auth/oidc/callback` | 公开 | OIDC Authorization Code + PKCE 单点登录跳转与回调。 |
| `GET\|POST /v1/auth/verify` | 已认证主体 | 边缘网关（如 Envoy `SecurityPolicy`）转发鉴权端点：校验凭证及可选 `workspace` 成员资格（通过返回 `200`，附带身份响应头）。 |
| `POST /v1/sts/token`（别名 `/v1/iam:mintScopedToken`） | 已认证主体 | 签发 15 分钟短效 Ed25519 STS JWT（参数 `workspace`、`kind`、`name`、`uid`、`scope`、`audience`、`ttl_seconds`）。 |
| `GET /v1/whoami` | 已认证主体 | 查询当前调用主体的身份信息（`principal`/`user`/`keyID`）。 |
| `POST /v1/apply` | 集群写入凭证（上层 RBAC 由 `kubeport-cloud` 裁决） | 声明式 Server-Side Apply 入口（支持 `?dryRun=true`），服务端剥离 `status` 与系统受管 `metadata` 字段，支持多文档 YAML/JSON 并校验目标 `workspace` 物理归属。用户账号/角色与 API Key 集中管理请见 [`kubeport-cloud/`](../../kubeport-cloud/docs/api-and-reconciliation.md)。 |

---

### 2.2 域二：集群概览、资源池、实例规格与离散容量

| 方法与路由 | 权限级别 | 功能说明 |
| :--- | :--- | :--- |
| `GET /v1/overview` \| `GET /v1/workspaces/{ws}/overview` | 已认证主体 / 成员 | 查询当前集群概览或工作空间资源汇总。 |
| `GET /v1/inventory` | 已认证主体（带 `?workspace=` 时校验租户权限） | **实时离散容量与规格可用性探测**：按单节点连续空卡槽位（含按需池内可抢占 Spot 槽位 `reclaimableSpotGPU`）计算 `availability[]`；同时输出逻辑池视角 `instanceTypes[]`，并在传入 `?workspace={ws}` 时与租户逻辑配额取交集返回 `available` / `queue_required` / `exceeds_quota` 三态可启动数 `startable`（支持 `?resourcePool=` 过滤）。 |
| `GET /v1/workspaces/{ws}/capacity` | 工作空间成员 / 管理员 | **租户逻辑容量视图**：联表 `Workspace`（含 `allocatedGPUs` / `remainingGPUs`）、`ComputeCohort` 弹性/潮汐/IaaS Spot 余量以及该工作空间下各 `InstanceType` 的实时可启动台数。 |
| `GET\|POST\|DELETE /v1/resourcepools` | 全员读（按权限过滤专属池）/ `PLATFORM_ADMIN` 写 | 管理物理资源池（`Dedicated` / `SharedDevBox`、手动 `nodeSelector` 或 **`autoAllocate: { instanceType, nodeCount }` 空闲整机自动纳管**、专属 Taint、`reservedForWorkspaces`、`rdmaEnabled`；含硬件探测自动生成的 `elastic-*` 池）。 |
| `GET\|POST\|DELETE /v1/instancetypes` | 全员读 / `PLATFORM_ADMIN` 写 | 管理纯粹物理计算规格（`gpu`、`gpuType`、`cpu`、`memory`、`ephemeralStorage`、`cpuSetPinning`、`rdma`、`isResourceSpec`）。 |

---

### 2.3 域三：单一工作空间（`Workspace`）、队列、SSH 公钥与纯物理计量

| 方法与路由 | 权限级别 | 功能说明 |
| :--- | :--- | :--- |
| `POST\|GET\|PATCH\|DELETE /v1/workspaces`、`GET\|PATCH\|DELETE /v1/workspaces/{ws}` | 创建/改/删限 `PLATFORM_ADMIN`；查依成员过滤 | 管理单一隔离单元（`cohort`、`managedQueues`、`resourcePools`、`storagePools`、`computeQuotas`、`quota` 含 `maxPods`/`maxStorageGiB`/`maxDedicatedGateways`、`network`、`members`；创建默认补齐 `cohort`/`managedQueues`，`PATCH` 执行 Cohort N+1 余量校验，非空删除需 `?force=true`）。 |
| `POST /v1/workspaces/{ws}:suspend`（`:freeze`）/ `:unsuspend`（`:unfreeze`） | `PLATFORM_ADMIN` | **保盘冻结 / 恢复**：将工作空间 `ResourceQuota` `hard["pods"]` 置为 `"0"` 阻断计算 Pod 创建，保留存储 PVC 与元数据。 |
| `POST\|GET\|DELETE /v1/workspaces/{ws}/queues` | `WORKSPACE_ADMIN+` 写 / `VIEWER+` 读 | 管理工作空间内映射 Kueue `ClusterQueue`/`LocalQueue` 的 `Queue` CRD。 |
| `POST\|GET\|DELETE /v1/workspaces/{ws}/sshkeys` | `MEMBER+` 写 / `VIEWER+` 读 | 登记/删除成员 OpenSSH 公钥（非管理员由服务端锁定 `spec.owner == caller`），自动同步至开发机 `authorized_keys`。 |
| `GET /v1/metering`、`GET /v1/workspaces/{ws}/metering` | 已认证 / `WORKSPACE_VIEWER+` | **纯物理用量聚合统计**：基于 `UsageRecord`（`big.Rat` 十进制精确求和），返回物理量 `totals[]`、`byInstanceType[]` 与 `clusters[]`（零定价、不含金额）。 |
| `GET /v1/metering/records`、`GET /v1/workspaces/{ws}/meteringRecords` | 已认证 / `WORKSPACE_VIEWER+` | **纯物理计量 Outbox**（`MeteringPage`，严格不含价格字段），支持 `?from=&to=&metric=&page_size=&page_token=`；覆盖 `gpu-hour`、`cpu-hour`、`storage-gib-hour`、`sandbox-second` 与 `gateway-hour`。 |
| `GET /v1/workspaces/{ws}/usagerecords` | `WORKSPACE_VIEWER+` 读 / 系统或管理员写 | 查看空间内原始不可变 `UsageRecord` CRD 明细（含 `status.phase`/`conditions`）。 |

---

### 2.4 域四：网络与对外网关（`gateway.scclabs.dev/v1alpha1`，5 个 CRD）

| 方法与路由 | 权限级别 | 功能说明 |
| :--- | :--- | :--- |
| `GET\|POST\|DELETE /v1/sshgateways` | `PLATFORM_ADMIN` 写 / 成员按策略只读 | 管理共享或工作空间独占 `SSHGateway`（`tenancyMode`: `Shared|Dedicated`、`workspace`、`tier`、`billingMode`、`host`、`listenPort`、`portRange`、`externalTrafficPolicy`、`proxyProtocol`、`loadBalancerSourceRanges`）。 |
| `GET\|POST\|DELETE /v1/httpgateways` | `PLATFORM_ADMIN` 写 / 成员按策略只读 | 管理共享或独占 Kubernetes Gateway API `HTTPGateway`（`tenancyMode`: `Shared|Dedicated`、`workspace`、`gatewayClassName`、`policyDialect`、`trustedProxyHops`、`proxyProtocol`、`baseDomain`、`httpPort`/`httpsPort`、`tlsSecretRef`、`allowedWorkspaces`）。 |
| `GET\|POST\|DELETE /v1/workspaces/{ws}/sshroutes` | `MEMBER+` 写 / `VIEWER+` 读 | 声明四层 SSH/TCP 端口映射与源 IP ACL 路由（`gatewayRef`、`targetKind`、`targetName`、`targetPort`、`protocol`、`authMode`、`allowedCIDRs`/`deniedCIDRs`）。 |
| `GET\|POST\|DELETE /v1/workspaces/{ws}/gatewayroutes` | `MEMBER+` 写 / `VIEWER+` 读 | 声明基于 Gateway API `HTTPRoute` 的七层 HTTP/HTTPS 路由（`gatewayRef`、`host`、`path`、`pathType`、`targetKind`、`targetName`、`targetPort`、`tlsEnabled`、`authMode`: `none|workspace-member|sts-jwt`、`allowedCIDRs`/`deniedCIDRs`）。 |
| `GET\|POST\|DELETE /v1/workspaces/{ws}/networkaccesspolicies`（`:enable` / `:disable`） | `WORKSPACE_ADMIN+` 写 / `VIEWER+` 读 | 管理工作空间级/目标级网络访问黑白名单（编译为 `CiliumNetworkPolicy` + `169.254.169.254/32` 元数据 SSRF 防护或 K8s `NetworkPolicy`，支持 `:enable`/`:disable`）。 |

---

### 2.5 域五：四类存储 CRD 与免开机流式文件代理（`storage.scclabs.dev` + `/fs/*`）

| 方法与路由 | 权限级别 | 功能说明 |
| :--- | :--- | :--- |
| `GET\|POST\|DELETE /v1/sharedvolumes` | 集群读（按 `allowedWorkspaces` 过滤）/ `PLATFORM_ADMIN` 写 | 管理集群共享并行文件系统声明（`backend`: `Lustre|GPFS|NFS|Local`、`storageClassName`、`allowedWorkspaces`、`subPathTemplate`）。 |
| `GET\|POST\|DELETE /v1/publicdata` | 集群读 / `PLATFORM_ADMIN` 写 | 管理全局只读公共数据集。 |
| `GET\|POST\|DELETE /v1/workspaces/{ws}/clouddisks` | `MEMBER+` 写 / `VIEWER+` 读 | 管理独占 RWO 块盘（`spec.size`、`storageClassName`、`deleteWithOwner`；支持 `DevBox` / `TrainJob` / `InferService` 挂载）。 |
| `GET\|POST\|DELETE /v1/workspaces/{ws}/objectmounts` | `MEMBER+` 写 / `VIEWER+` 读 | 管理对象存储声明（`type`、`endpoint`、`bucket`、`prefix`、`region`、`credentialSecretRef`、`cacheSizeGiB`、`memoryLimitMB`），由 `InferService` 通过无特权 GeeseFS Native Sidecar 直接挂载。 |
| `GET /v1/workspaces/{ws}/volumes/{volume}/fs/ls`（或 `/v1/volumes/{volume}/fs/ls`） | `WORKSPACE_VIEWER+` | 通过工作空间 `kp-fileagent` 浏览共享卷/云盘目录（`?path=/...`，平面路径需 `?workspace={ws}` 或 `X-Kubeport-Workspace`）。 |
| `GET /v1/workspaces/{ws}/volumes/{volume}/fs/cat`（或 `/v1/volumes/{volume}/fs/cat`） | `WORKSPACE_VIEWER+` | 从 `kp-fileagent` 流式读取单文件或打包 Tar 下载（`?path=/...`）。 |
| `PUT\|POST /v1/workspaces/{ws}/volumes/{volume}/fs/put`（或 `/v1/volumes/{volume}/fs/put`） | `WORKSPACE_MEMBER+` | 向 `kp-fileagent` 流式上传文件或在线解压（`?path=/...&overwrite=true`），受 `pkg/volumeio` 路径穿越与压缩炸弹防护约束。 |

---

### 2.6 域六：镜像船坞与五模无特权构建（`image.scclabs.dev`）

| 方法与路由 | 权限级别 | 功能说明 |
| :--- | :--- | :--- |
| `GET\|POST\|DELETE /v1/clusterimages` | 全员读（支持 `?scope=`）/ `PLATFORM_ADMIN` 写 | 管理集群公共基础镜像目录及 DaemonSet 节点预热配置（`warmup.enabled`、`warmup.nodeSelector`）。 |
| `GET\|POST\|DELETE /v1/imageregistries` | 全员读 / `PLATFORM_ADMIN` 写 | **集群级** Harbor/OCI 仓库源配置（`host`、`insecure`、`adminSecretRef`、`default`、`replicas[]`）。 |
| `GET\|POST\|DELETE /v1/workspaces/{ws}/imagerepositories` | `MEMBER+` 写 / `VIEWER+` 读 | **工作空间级** Harbor 项目与配额配置（`registry`、`project`、`quotaGiB`、`retentionDays`、`public`）。 |
| `GET\|POST\|DELETE /v1/workspaces/{ws}/imagebuilds`（`:logs`） | `MEMBER+` 写 / `VIEWER+` 读 | 提交与跟踪 **5 种构建模式**（`spec.mode`: `BuildKit` \| `Snapshot` \| `Import` \| `Commit` \| `BaseImageScript`）镜像构建任务（支持 `:logs` 拉取构建日志）。 |

---

### 2.7 域七：模型与数据集目录（`catalog.scclabs.dev`）

| 方法与路由 | 权限级别 | 功能说明 |
| :--- | :--- | :--- |
| `GET\|POST\|DELETE /v1/workspaces/{ws}/models` | `MEMBER+` 写 / `VIEWER+` 读 | 管理模型家族（`visibility`: `workspace|public`、`family`、`parameterCount`、`modalities[]`、`license`）。 |
| `GET\|POST\|DELETE /v1/workspaces/{ws}/modelversions` | `MEMBER+` 写 / `VIEWER+` 读 | 管理不可变模型版本（`model`、`version`、`sourceType`: `HF|S3|OCI|SharedVolume`、`source`、`revision`、`format`、`sharedVolume`）。 |
| `GET\|POST\|DELETE /v1/workspaces/{ws}/datasets` | `MEMBER+` 写 / `VIEWER+` 读 | 管理数据集家族（`kind`: `pretrain|sft|rl-trajectory|eval|raw`、`visibility`、`task`）。 |
| `GET\|POST\|DELETE /v1/workspaces/{ws}/datasetversions` | `MEMBER+` 写 / `VIEWER+` 读 | 管理数据集版本（`dataset`、`version`、`sourceType`、`source`、`checksum`、`format`、`sharedVolume`）。 |

---

### 2.8 域八：核心计算负载与实验性模块（`devbox`、`train`、`infer`、`rl`、`sandbox`）

| 方法与路由 | 权限级别 | 功能说明与专用 `:action` |
| :--- | :--- | :--- |
| `GET\|POST\|DELETE /v1/workspaces/{ws}/devboxes` | `MEMBER+` 写 / `VIEWER+` 读 | 管理交互式 `DevBox`（支持 CPU/GPU、零配置自动推导默认镜像/规格/资源池、`ondemand` 默认队列、系统盘及 `sharedVolume`/`cloudDisk`/`publicData`/`pvc` 统一卷挂载且 `kind` 可省略自动探测）；<br>动作：`:logs`、`:stop` / `:suspend`、`:start` / `:resume`、`:resize`（省略 `resourcePool` 时清空原池限制由控制器跨池自动匹配）、`POST .../devboxes/{name}:commitImage`（别名 `:commit`）。 |
| `GET\|POST\|DELETE /v1/workspaces/{ws}/trainjobs` | `MEMBER+` 写 / `VIEWER+` 读 | 管理分布式 `TrainJob`（`DDP`/`Torchrun`/`MPI`/`Ray`、`preemptible` Spot、`maxRetries` 坏节点排除）；<br>动作：`:logs`、`POST .../{name}:exec`（进指定 rank 执行一条命令，`{"command":[...],"rank":N}` → `{stdout,stderr,exitCode,truncated}`，无 TTY/stdin）、`:stop`、`:suspend`、`:start`、`:resume`。 |
| `GET\|POST\|DELETE /v1/workspaces/{ws}/trainjobgroups` | `MEMBER+` 写 / `VIEWER+` 读 | 管理批量超参实验组 `TrainJobGroup`（`Sequential|Parallel` 失败策略、`maxParallelism` 成员滑窗、`sweep` 笛卡尔积）。 |
| `GET\|POST\|DELETE /v1/workspaces/{ws}/benchmarksuites` | `MEMBER+` 写 / `VIEWER+` 读 | 管理千卡压测套件 `BenchmarkSuite`（`all-reduce`/`nccl-test`/`llama-pretrain`/`resnet`/`custom`、`ladder[]`、`preemptible`）；`custom` 的启动器由调用方以 `command`/`args` 提供（argv，不经 shell），缺失或与具名 pattern 混用时套件在创建子作业之前即以 `MissingCommand`/`CommandNotAllowed` 置 `Failed`。 |
| `GET\|POST\|DELETE /v1/workspaces/{ws}/inferservices` | `MEMBER+` 写 / `VIEWER+` 读 | 管理在线推理 `InferService`（单机或 `LeaderWorkerSet` 多机分片、Cron `schedule` 定时缩零）；<br>动作：`:logs`、`:scale`、`:rollout`、`:pause`、`:unpause`。 |
| `GET\|POST\|DELETE /v1/workspaces/{ws}/rljobs` | `MEMBER+` 写 / `VIEWER+` 读 | *(实验模块)* 管理三角色 `RLJob`（`rollout` / `environment` / `trainer`、`weightSync`、`preemptible`）；支持 `:logs`、`:stop`、`:suspend`、`:start`。 |
| `GET\|POST\|DELETE /v1/workspaces/{ws}/sandboxpools` | `MEMBER+` 写 / `VIEWER+` 读 | *(实验模块，Namespaced)* 管理 gVisor/Kata 常驻温池 `SandboxPool`。 |
| `GET\|DELETE /v1/workspaces/{ws}/sandboxes` | `VIEWER+` 读 / 池管理 | *(实验模块)* 查看池内安全沙箱实例 `Sandbox` 与阶段状态。 |
| `GET\|POST\|DELETE /v1/workspaces/{ws}/sandboxclaims` | `MEMBER+` 写 / `VIEWER+` 读 | *(实验模块)* CAS 原子申领与销毁 `SandboxClaim`；支持 `:exec`、`:upload`、`:download`、`:release`。 |

---

## 3. 核心接口 JSON 报文示例（对齐 `apiserver/` 与 `apis/*/v1alpha1`）

### 3.1 创建工作空间、受管用户与定价规则

> **Payload 规范**：CRD `POST` 端点同时兼容**语义化扁平 JSON**（含 `name` 及对应 Spec 字段，由 `apiserver/kindapi.go` 自动组装为标准 K8s 资源）与完整 **Kubernetes 对象信封**（`apiVersion`/`kind`/`metadata`/`spec`）。

```http
POST /v1/workspaces
Authorization: Bearer <platform_admin_token>
Content-Type: application/json

{
  "name": "team-nlp",
  "displayName": "NLP 大模型研发组",
  "cohort": "acme-org",
  "resourcePools": ["h800-rdma", "elastic-cpu"],
  "quota": {
    "maxGPUs": 64,
    "maxDedicatedGateways": 2
  },
  "network": {
    "egressMode": "AllowAll",
    "isolateCrossWorkspace": true,
    "gatewayAccessMode": "Shared"
  },
  "externalLabels": {
    "customerId": "cust_88"
  }
}
```

> 商业用户、空间钱包充值、公开云定价与资源组按天订购接口，请参考 [`kubeport-cloud/docs/api-and-reconciliation.md`](../../kubeport-cloud/docs/api-and-reconciliation.md)。

### 3.2 创建 `DevBox` 与固化镜像（`:commitImage`）

> 极简创建只需 `{ "name": "qwen-dev-01" }`；`image`、`resourcePool`、`instanceType`、`queue` 与 `volumes[].kind` 均可按需省略，由控制器自动解析并在 `status` 中写回实际生效值。

```http
POST /v1/workspaces/team-nlp/devboxes
Authorization: Bearer <access_token>
Idempotency-Key: devbox-qwen-01
Content-Type: application/json

{
  "name": "qwen-dev-01",
  "workspace": "team-nlp",
  "displayName": "Qwen3 调试开发机",
  "resourcePool": "h800-rdma",
  "instanceType": "gpu-h800-1x",
  "image": "harbor.kubeport.internal/public/pytorch:2.5-cuda12.4",
  "systemDiskGiB": 100,
  "idleShutdownMinutes": 60,
  "extraPorts": [8888, 6006],
  "volumes": [
    {
      "name": "shared-lustre",
      "mountPath": "/workspace/shared",
      "readOnly": false
    }
  ]
}
```

```http
POST /v1/workspaces/team-nlp/devboxes/qwen-dev-01:commitImage
Authorization: Bearer <access_token>
Content-Type: application/json

{
  "targetImage": "harbor.kubeport.internal/team-nlp/qwen-train:v1.0"
}
```

### 3.3 提交分布式训练任务（`TrainJob`）与推理服务（`InferService`）

```http
POST /v1/workspaces/team-nlp/trainjobs
Authorization: Bearer <access_token>
Idempotency-Key: train-qwen3-01
Content-Type: application/json

{
  "name": "qwen3-sft-01",
  "workspace": "team-nlp",
  "displayName": "Qwen3-72B 4机训练",
  "framework": "Torchrun",
  "resourcePool": "h800-rdma",
  "queue": "team-nlp-high",
  "instanceType": "gpu-h800-8x",
  "workers": 4,
  "rdma": true,
  "preemptible": false,
  "maxRetries": 3,
  "image": "harbor.kubeport.internal/team-nlp/qwen-train:v1.0",
  "command": ["torchrun", "--nproc_per_node=8", "train.py"],
  "volumes": [
    { "kind": "sharedVolume", "name": "shared-lustre", "mountPath": "/workspace/shared" },
    { "kind": "datasetVersion", "name": "alpaca-zh-v2", "mountPath": "/data", "readOnly": true }
  ],
  "checkpoint": { "volume": "shared-lustre", "path": "/mnt/shared/checkpoints/qwen3-sft-01", "intervalSeconds": 1800 },
  "externalLabels": { "orderId": "ord_99201" }
}
```

```http
POST /v1/workspaces/team-nlp/inferservices
Authorization: Bearer <access_token>
Content-Type: application/json

{
  "name": "qwen3-chat-api",
  "workspace": "team-nlp",
  "resourcePool": "h800-rdma",
  "instanceType": "gpu-h800-4x",
  "image": "harbor.kubeport.internal/public/vllm-openai:v0.7.2",
  "modelVersion": "qwen3-72b-fp8-v1",
  "replicas": 2,
  "port": 8000,
  "servePath": "/health",
  "args": ["--served-model-name=qwen3-72b", "--tensor-parallel-size=4"],
  "schedule": {
    "timezone": "Asia/Shanghai",
    "scaleUpCron": "30 8 * * 1-5",
    "scaleDownCron": "0 21 * * 1-5"
  }
}
```

### 3.4 Server-Side Apply 更新、游标分页拉取物理计量流水与保盘冻结

```http
POST /v1/apply
Authorization: Bearer <access_token>
Content-Type: application/json

{
  "apiVersion": "gateway.scclabs.dev/v1alpha1",
  "kind": "GatewayRoute",
  "metadata": { "name": "qwen-api-route", "namespace": "team-nlp" },
  "spec": {
    "workspace": "team-nlp",
    "targetKind": "infer",
    "targetName": "qwen3-chat-api",
    "targetPort": 8000,
    "host": "qwen.apps.cluster.example.com",
    "tlsEnabled": true,
    "authMode": "workspace-member",
    "allowedCIDRs": ["203.0.113.0/24"]
  }
}
```

```http
GET /v1/workspaces/team-nlp/meteringRecords?from=2026-11-24T00:00:00Z&to=2026-11-25T00:00:00Z&page_size=2
Authorization: Bearer <access_token>
```

```json
{
  "items": [
    {
      "id": "trj-9f8e7d6c5b_1795251600",
      "workspace": "team-nlp",
      "cluster": "gpu-bj-1",
      "workloadUid": "trj-9f8e7d6c5b",
      "workloadKind": "TrainJob",
      "instanceType": "gpu-h800-8x",
      "resourceType": "nvidia.com/gpu",
      "metric": "gpu-hour",
      "quantity": "32",
      "usageSeconds": 3600,
      "externalLabels": { "orderId": "ord_99201" },
      "windowStart": "2026-11-24T09:00:00Z",
      "windowEnd": "2026-11-24T10:00:00Z",
      "createdAt": "2026-11-24T10:00:05Z"
    }
  ],
  "next_page_token": "eyJvZmZzZXQiOjJ9",
  "total_size": 12
}
```

```http
POST /v1/workspaces/team-nlp:suspend
Authorization: Bearer <platform_admin_token>
Content-Type: application/json

{ "reason": "INSUFFICIENT_BALANCE" }
```

### 3.5 签发 15 分钟边缘数据面降权 STS 令牌

```http
POST /v1/sts/token
# （兼容别名：POST /v1/iam:mintScopedToken）
Authorization: Bearer <access_token>
Content-Type: application/json

{
  "workspace": "team-nlp",
  "resource": "trainjobs/qwen3-sft-01",
  "scope": "logs.read metrics.read",
  "audience": "edge-gateway",
  "ttl_seconds": 900
}
```

```json
{
  "access_token": "eyJhbGciOiJFZERTQSIsImtpZCI6Imt1YmVwb3J0LWVkMjU1MTktMDEifQ...",
  "token_type": "Bearer",
  "expires_in": 900,
  "expires_at": "2026-11-24T09:30:00Z",
  "kid": "kubeport-ed25519-01"
}
```

---

## 4. 直连边缘数据面规范（旁路 API Server）

遵循**“大带宽数据面不经过控制面 API Server”**设计原则，数据面通道直连集群边缘网关：

| 边缘数据面通道 | 当前实现形态 | 鉴权与数据流特征 |
| :--- | :--- | :--- |
| **SSH 网关（`SSHGateway` + `SSHRoute`）** | 共享或工作空间独占网关服务（端口池映射），通过 `pkg/sshacl`（`acl.json`）在连接层执行源 IP 门禁 | 支持 `externalTrafficPolicy: Local`、`PROXY protocol v1/v2` 与独占 `loadBalancerSourceRanges`；`SSHKey` 自动同步至开发机 `authorized_keys`。 |
| **L7 HTTP/HTTPS 网关（`HTTPGateway` + `GatewayRoute`）** | Kubernetes Gateway API（`Gateway` / `HTTPRoute`）+ 可选 Envoy Gateway `SecurityPolicy`/`ClientTrafficPolicy` | 支持 `authMode: none \| workspace-member \| sts-jwt`（经 `/v1/auth/verify` 或离线 JWKS）、源 IP CIDR ACL 与 `trustedProxyHops`。 |
| **文件代理（`kp-fileagent`）** | 常驻静态 Deployment（`replicas: 1`，`charts/kp-cluster/templates/fileagent.yaml`），经 `/v1/workspaces/{ws}/volumes/{vol}/fs/{ls,cat,put}`（及 `/v1/volumes/{vol}/fs/{ls,cat,put}`）代理 | 内部暴露 `/volumes/{volume}/{ls,cat,put}`（`POST` / `PUT`），由 `pkg/volumeio` 实施路径穿越、符号链接逃逸与大小上限检查。 |
| **安全沙箱执行（`SandboxClaim`）** | `POST .../sandboxclaims/{claim}:exec\|:upload`、`GET ...:download` | CAS 领用温池内 gVisor/Kata 容器执行不可信命令与文件传输，用完即销毁。 |
| **可观测边缘网关（`kp-o11y-gateway` · *规划中*）** | 独立设计规范，参见 [可观测性子模块设计](../design/observability.md) | 规划以 15m Ed25519 STS JWT 直连 Prometheus/VictoriaLogs，AST 注入 `namespace="ws"` 隔离（当前日志由 `GET .../{name}:logs` 提供实时 Kubelet 流）。 |
