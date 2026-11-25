# API Server 与客户端设计（`apiserver/` & `cli/` & `web/`）

> **双场景架构基线（极简无状态单集群 API Server：私有化开箱部署 + 对外 REST API 对接上层业务平台）**：
> - 随算力集群同部署的无状态 `kp-apiserver` API Server + 集群内全套 11 个自治 Operators（`charts/kp-cluster`）+ 按调用方身份 Kubernetes RBAC Impersonation + 数据面 15 分钟 Ed25519 STS 直连——**零外部数据库、零 `ManagedCluster` CRD、零反向隧道**；
> - **私有化部署**：内置 Web 控制台、单一 `Workspace` 多租户治理、两级权限（**平台管理员**管理工作空间、受管用户 `/v1/users`、规格参考定价 `/v1/pricing` 与集群基础设施；**普通用户**在授权工作空间内管理负载）以及按实例规格统计与估算费用（`/v1/metering`）；
> - **对外 REST API**：可通过 `--enable-console=false` 无头运行，统一暴露 Google AIP `/v1`（及兼容 `/api/v1`）RESTful JSON + OpenAPI 3.1、15 分钟 Ed25519 STS 令牌、`externalLabels` 透传以及**零定价纯物理计量 Outbox（`/v1/metering/records`）**。

- **核心组件**：
  - `cmd/kp-apiserver`：多副本无状态单集群 REST API Server 与内嵌控制台宿主（通过 `charts/kp-cluster` `--set api.enabled=true` 部署，可 `--enable-console=false` 关闭控制台仅提供无头 REST API）；
  - `cli/`（`cmd/kpctl` 命令行与内置 MCP Server，支持 `kpctl config set-context / use-context` 在多个独立单集群间切换）；
  - `web/`（编译期内嵌至 `kp-apiserver` 的 React 控制台）。
- **核心架构定位（平台唯一对外集成入口）**：
  - **私有化终端用户、内部研发团队与上层公有云产品后端统一且仅通过 `kp-apiserver` 暴露的 Google AIP `/v1`（及兼容 `/api/v1`）RESTful JSON + OpenAPI 3.1 接口对接**（不提供 gRPC / ConnectRPC，底层 K8s Operator 与 CRD 不对外开放直连），同时持短效 Ed25519 STS 令牌直连边缘数据面；
  - `kp-apiserver` 严守**“零外部数据库、单一 `Workspace` 隔离、参考规格定价仅用于统计而原始物理流水零定价、大带宽数据流不经 API Server”**的工程边界。

---

## 1. 设计原则与三层解耦拓扑

### 1.1 四大核心目标

1. **单集群开箱即用与极简运维**：一套智算集群只需安装 `charts/kp-cluster`（开启 `api.enabled=true`），即可立即获得完整的 `Workspace`、开发机、分布式训练、在线推理、容器镜像、存储、用户管理、按规格定价统计与可观测性 REST API 及内嵌控制台，**零外部数据库、零反向隧道、零额外中控集群**。
2. **统一对外契约与屏蔽异构底层**：对外提供单一标准 RESTful JSON 领域模型（OpenAPI 3.1），彻底隔离底层 Kubernetes CRD 演进、Kueue/LWS 调度器与异构 GPU/RDMA 驱动细节。
3. **多独立集群轻量协同**：若团队维护多个独立集群（如 `dev`、`staging`、`bj-h100`、`sh-rtx5090`），每个集群独立运行 `charts/kp-cluster`，工程师与 AI Agent 通过 `kpctl config set-context / use-context` 切换上下文，上层商业平台通过统一 `/v1` REST API 自行聚合，避免在底座引入中心联邦数据库单点与反向隧道复杂度。
4. **控制面保护与零瓶颈数据面**：通过内存离散库存缓存（`inventory`）、24 小时内存幂等保护（`idempotency.go`）与边缘 15 分钟 Ed25519 STS 离线验签，避免高频列表与大带宽数据流冲击 `kube-apiserver`。

### 1.2 单集群三层解耦拓扑

```mermaid
graph TB
    subgraph "调用方 (Web 控制台 / kpctl CLI & MCP / 上层业务平台)"
        Clients["Web 控制台 · kpctl / AI Agent · 上层业务平台"]
    end

    subgraph "单集群一体化部署：charts/kp-cluster (api.enabled=true)"
        subgraph "控制面 API Server：kp-apiserver (多副本无状态)"
            APIGW["API & Auth Server 层<br/>• API Key / Password / OIDC 认证 (Fail-Closed)<br/>• Per-Caller K8s RBAC Impersonation<br/>• 内存离散容量缓存 (inventory) & 24h 幂等缓存<br/>• 15min Ed25519 STS 签发 & /.well-known/jwks.json<br/>• 可选内嵌 Web 控制台 (--enable-console)"]
        end

        subgraph "集群内自治执行面 (K8s APIServer + 11 个 Operators / 33 CRDs)"
            Operators["Kueue (Cohort / LocalQueue / PodGroup) + kube-scheduler<br/>Workspace / Image / Storage / Catalog / Gateway / Metering / DevBox / Train / Infer / RL / Sandbox<br/>RBAC Impersonation + API 边界守卫 + ResourceQuota"]
        end

        subgraph "直连数据面网关 (JWKS 离线验签 & /v1/auth/verify 转发鉴权)"
            EdgeDP["• 共享/专属 SSHGateway (pkg/sshacl 连接层门禁)<br/>• HTTPGateway + GatewayRoute (Gateway API / Envoy)<br/>• 静态 kp-fileagent (/api/v1/volumes/{vol}/fs/*)<br/>• 规划中 kp-o11y-gateway (VictoriaLogs / VictoriaMetrics)"]
        end
    end

    Clients -->|"1. 控制面 REST (/v1/* & /api/v1/*)"| APIGW
    APIGW -->|"2. In-Cluster Client + RBAC Impersonation"| Operators
    Clients -. "3. 持 15min Ed25519 STS JWT 直连边缘数据面" .-> EdgeDP
    EdgeDP -. "定时缓存 JWKS 公钥" .-> APIGW
```

---

## 2. 无状态控制面运行机制

1. **单集群语义控制面（`apiserver/apiserver.go`）**：`kp-apiserver` 直接使用集群内 `InClusterConfig`（或本地 kubeconfig）连接当前唯一算力集群（默认名 `local`，可通过 `--cluster-name` / `api.clusterName` 定制为如 `gpu-bj-1`），通过 `GET /v1/overview` 与 `GET /v1/inventory` 对外提供集群概览与实时离散库存。
2. **单一 `Workspace` 隔离与两级权限**：
   - `Workspace` 是唯一的租户/项目隔离原语，支持 `spec.cohort`（映射至 Kueue `ClusterQueue.spec.cohort` 实现跨空间空闲借用）、`spec.externalLabels`（上层元数据透传）与 `spec.suspend`（保盘冻结）；
   - 平台级角色简化为 **`platform_admin`**（平台管理员，管理 `ResourcePool`、`InstanceType`、`Workspace` 等集群级基础设施）与 **`user`**（普通用户，在所属 `Workspace` 内依 `owner`/`admin`/`member`/`viewer` RBAC 操作工作负载）。
3. **产品无关技术原语**：
   - **可配置品牌与 CLI 提示**：通过 `--brand-name` / `KP_APISERVER_BRAND_NAME` 与 `--cli-binary` / `KP_APISERVER_CLI_BINARY` 定制标识（`GET /v1/version` 返回 `brand` 字段，错误提示自动使用定制 CLI 名称）；
   - **不透明业务标签透传（`externalLabels`）**：创建/更新 `Workspace` 与工作负载时可写入任意 `externalLabels`，在列表、详情及计量流水 `UsageRecord` 中原样透传；
   - **保盘冻结与标准化故障码**：`POST /v1/workspaces/{ws}:suspend`（别名 `:freeze`）/ `:unsuspend`（别名 `:unfreeze`）在 `pkg/tenancy` 强制收紧 `hard["pods"]=0` 同时保留存储 PVC；响应自动投影归一化 `diagnosisCode`；
   - **双轨用量统计与纯物理流水导出**：`GET /v1/metering` 与 `GET /v1/workspaces/{ws}/metering` 基于集群本地 `UsageRecord`（`math/big.Rat` 精确求和）并套用 `BillingRule` / `/v1/pricing` 规则返回参考估算费用（`byInstanceType`）；面向 Layer 3 公有云的 **`GET /v1/metering/records`** 与 **`GET /v1/workspaces/{ws}/meteringRecords`** 则严格不含任何价格或货币字段；
   - **边缘转发鉴权（`/v1/auth/verify`）**：提供 `GET|POST /v1/auth/verify`（兼容 `/api/v1/auth/verify`），供 Envoy `SecurityPolicy` (`extAuth`) 对 `GatewayRoute` 进行身份与工作空间成员校验。
4. **零信任身份透传（Per-Caller K8s RBAC Impersonation）**：`auth.New` 默认 **Fail-Closed**（未配置鉴权源且未显式 `--allow-anonymous` 时拒绝启动）；每个请求经校验后附带 `Impersonate-User` / `Impersonate-Group` 访问本地 `kube-apiserver`，由集群 RBAC 唯一裁决权限。
5. **边缘数据面 Ed25519 STS 直连**：`POST /v1/sts/token`（别名 `POST /v1/iam:mintScopedToken`）签发 15 分钟短效 Ed25519 JWT；边缘网关缓存 `GET /.well-known/jwks.json` 离线验签。水平扩容多副本（`api.replicas >= 2`）时只需共享 `api.sts.signingKeySecret`。
6. **24 小时内存幂等保护（`apiserver/idempotency.go`）**：`POST /v1/*` 识别 **`Idempotency-Key`**（兼容 `X-Kubeport-Idempotency-Key`）请求头，并在对象写入 `kubeport.scclabs.dev/idempotency-key` 注解，保障客户端与 AI Agent 超时重试幂等。

> **编译隔离边界**：`apiserver/` 通过编译期 `depguard` 严禁 `import modules/*`，仅引用 `apis/`、`pkg/` 与 `cli/ui`。

---

## 3. `kpctl` 客户端、MCP Server 与内嵌 Web 控制台

### 3.1 确定性 CLI（`kpctl`）与内置 MCP Server

1. **Agent-First 确定性 CLI**：在管道或 `KP_AGENT=1` 下自动关闭交互与 ANSI 色彩，统一输出 JSON 与 `{"code","message","hint","retryable"}` 结构化自愈错误（可重试错误退出码 `75`），支持 `kpctl schema {kind}`、`--help-json`、`--wait` 与 `--idempotency-key`；支持 `kpctl config set-context / use-context` 管理多套端点或账号上下文，提供 `gateway`、`metering`、`pricing`、`user` 等管理与业务子命令。
2. **内置标准 MCP Server（`kpctl mcp serve`）**：一键向 Claude Code、Cursor、Codex 暴露容量探测、开发机/训练/推理/沙箱/RL/网关/工作空间编排与日志检索工具。

### 3.2 内嵌 Web 控制台（`web/`）

编译期内嵌至 `kp-apiserver` 单一二进制（`--enable-console=true`），采用**去顶部栏的左侧边栏优先（Sidebar-First）布局**，配套全新 KubePort 几何品牌标识与独立登录页：

- **独立登录页**：未登录或会话过期时仅呈现居中登录卡片（支持账号密码 / OIDC SSO、API Key 标签切换与已保存账号一键切回），不渲染侧边栏、命令面板或终端抽屉。
- **统一左侧可折叠边栏**：集成品牌标识、**工作空间选择器**、主导航域以及底部工具区（深浅主题、中英文切换与多账号切换菜单；全局命令面板通过 `⌘K` 快捷键唤起，集群元数据收敛展示于「全局配置」）。
- **语义化 `/v1` 负载创建**：开发机、训练任务与推理服务均提供全页向导式创建（通过 `kp-apiserver` 标准 `/v1/workspaces/{ws}/{collection}` REST 接口提交）。

| 导航域 | 侧边栏入口与子标签 | 对应后端 CRD 与能力 |
| :--- | :--- | :--- |
| **概览** | 集群欢迎栏、快速入门/深度使用三列卡片、GPU/节点/负载 KPI 与资源组可启动槽位 | `ResourcePool` 容量、`/v1/inventory` 离散可启动槽位、`DevBox`/`TrainJob`/`InferService` 快照 |
| **负载** | `开发机`、`训练任务`、`推理服务` | `DevBox`、`TrainJob`、`InferService` 全生命周期、`/v1` 语义化创建、`:logs`、`:commitImage`/`:resize`、`:scale`/`:rollout` |
| **实验性**（默认隐藏） | `强化学习`、`AI 沙箱`（`沙箱申请`/`沙箱池`/`沙箱实例`） | 标记为**实验性**，默认关闭；需用户在「全局配置 → 实验性功能」中显式开启后方在侧边栏、命令面板与概览中显示（`RLJob`、`SandboxClaim`、`:exec`/`:release`、`SandboxPool`、`Sandbox`） |
| **存储** | `镜像中心`、`模型仓库`、`数据集`、`存储挂载` | `ClusterImage`/`ImageRepository`/`ImageBuild`/`ImageRegistry`、`Model`/`Dataset`/`PublicData`、`SharedVolume`/`CloudDisk`/`ObjectMount` |
| **资源** | `队列管理`、`资源组` | Kueue `Queue`、`ResourcePool`（仅绑定标记为 `isResourceSpec: true` 的整机资源规格） |
| **网络** | `SSH 网关`（`SSH 网关`/`SSH 路由`/`SSH 密钥`）、`HTTP 网关`（`网关路由`/`HTTP 网关`）、`网络访问黑白名单` | `SSHGateway`/`SSHRoute`/`SSHKey`、`HTTPGateway`/`GatewayRoute`（仅支持 Kubernetes Gateway API `Gateway`/`HTTPRoute` 与可选 Envoy Gateway `SecurityPolicy`）、按工作空间多目标编译（Cilium `CiliumNetworkPolicy` 优先，自动降级至 `NetworkPolicy`，并联动投影至 HTTP/SSH 网关客户端 IP ACL）的 `NetworkAccessPolicy`（黑名单优先于白名单） |
| **管理** | `工作空间`、`用户管理`（仅平台管理员可见）、`用量与定价`（`使用情况统计` / `计费规则 BillingRule` / 平台管理员 `实例规格与定价`）、`全局配置` | 单一 `Workspace`（含 `spec.cohort`、`spec.network`、`maxDedicatedGateways` 与成员/配额管理）、`/api/v1/users` 受管用户管理、按规格用量统计与估算费用（`byInstanceType`）、`InstanceType` 硬件规格与 `spec.referencePrice` 统一管理（含 Operator 自动探测与公开云参考价同步 `POST /v1/pricing?action=sync`）、`UsageRecord`/`BillingRule`、账号/SSO/API Key、工作空间真实 `SSHKey` CRUD、实验性功能开关、中英文与深浅主题 |

- **两级角色视角**：**平台管理员（`platform_admin`）**可管理集群基础设施（`ResourcePool`、`InstanceType`、`ClusterImage`、`ImageRegistry`、`SharedVolume`、`PublicData`、`SSHGateway`、`HTTPGateway`、`BillingRule`）、受管用户（`/v1/users`）、规格参考定价（`/v1/pricing`）及所有 `Workspace` 并可选择“全部工作空间”；**普通用户（`user`）**自动收敛至获授权的 `Workspace` 作用域（对工作空间可及的共享/专属网关与计量规则保持只读，严格遵循 `viewer`/`member`/`admin`/`owner` 分级写入权限），专注开发机、训练、推理、存储、镜像与用量统计使用。
- **能力边界透明**：参考规格定价（`/v1/pricing`）仅用于内部使用情况统计与成本估算（`/v1/metering`）；面向 Layer 3 公有云的原始物理计量 Outbox（`/v1/metering/records`）严格保持零定价、不含价格/金额字段。
