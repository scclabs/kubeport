# API Server 与客户端设计（`apiserver/` & `cli/`）

> **架构基线（极简无状态单集群 API Server + 独立多集群商业控制面 `kubeport-cloud/`）**：
> - 随算力集群部署的无状态 `kp-apiserver` + 集群内 11 个自治 Operators（`charts/kp-cluster` · **32 个 CRD**）+ 按调用方身份 Kubernetes RBAC Impersonation + **Trusted JWKS Bearer JWT**（`--trusted-jwks-url` / `--trusted-jwt-issuer`）+ 数据面 15 分钟 Ed25519 STS 直连——**零外部数据库、零商业钱包/定价/用户 Secret、零反向隧道**；
> - **开发调试与轻量单集群界面**：默认内嵌零构建 **Cluster & OpenAPI 3.1 Inspector**（`GET /` 与 `GET /docs`，无 `node_modules` 依赖），供人类在开发验证阶段直接交互调试接口；完整多租户 **React Web 控制台**与多集群商业管理已抽离至独立子项目 **[`kubeport-cloud/`](../../kubeport-cloud/README.md)**。
> - **纯物理对外契约**：统一暴露 Google AIP `/v1`（及兼容 `/api/v1`）RESTful JSON + OpenAPI 3.1、15 分钟 Ed25519 STS 令牌、`externalLabels` 透传以及**零定价纯物理计量（`/v1/metering` 与 `/v1/metering/records`）**。

- **核心组件**：
  - `cmd/kp-apiserver`：多副本无状态单集群 REST API Server 与内置 `/` & `/docs` Inspector（通过 `charts/kp-cluster` `--set api.enabled=true` 部署，可 `--enable-console=false` 关闭 Inspector 仅提供无头 REST API）；
  - `cli/`（`cmd/kpctl` 命令行与内置 MCP Server，支持 `kpctl config set-context / use-context` 在多个独立单集群或 `kp-cloud` 间切换）；
  - **独立 Web 控制台与商业控制面**：见同仓嵌套子项目 [`kubeport-cloud/web`](../../kubeport-cloud/web) 与 [`kubeport-cloud/`](../../kubeport-cloud/README.md)。
- **核心架构定位（平台唯一对外集成入口）**：
  - **私有化终端用户、内部研发团队与上层公有云产品后端统一且仅通过 `kp-apiserver` 暴露的 Google AIP `/v1`（及兼容 `/api/v1`）RESTful JSON + OpenAPI 3.1 接口对接**（不提供 gRPC / ConnectRPC，底层 K8s Operator 与 CRD 不对外开放直连），同时持短效 Ed25519 STS 令牌直连边缘数据面；
  - `kp-apiserver` 严守**“零外部数据库、单一 `Workspace` 隔离、参考规格定价仅用于统计而原始物理流水零定价、大带宽数据流不经 API Server”**的工程边界。

---

## 1. 设计原则与三层解耦拓扑

### 1.1 四大核心目标

1. **单集群开箱即用与极简运维**：一套智算集群只需安装 `charts/kp-cluster`（开启 `api.enabled=true`），即可立即获得完整的 `Workspace`、开发机、分布式训练、在线推理、容器镜像、存储、纯物理计量与可观测性 REST API 及内置 `/` & `/docs` 调试台，**零外部数据库、零反向隧道、零多余商业表**。
2. **统一对外契约与屏蔽异构底层**：对外提供单一标准 RESTful JSON 领域模型（OpenAPI 3.1），彻底隔离底层 Kubernetes CRD 演进、Kueue/LWS 调度器与异构 GPU/RDMA 驱动细节。
3. **Trusted JWKS 无状态身份委派**：`kp-apiserver` 通过 `--trusted-jwks-url` / `--trusted-jwt-issuer` 离线校验由上层 `kubeport-cloud` 签发的 60 秒 Ed25519/RS256 JWT，将身份映射为本地 K8s `Impersonate-User`/`Impersonate-Group`，彻底消除集中式反向隧道与双份用户表同步问题。
4. **控制面保护与零瓶颈数据面**：通过内存离散库存缓存（`inventory`）、24 小时内存幂等保护（`idempotency.go`）与边缘 15 分钟 Ed25519 STS 离线验签，避免高频列表与大带宽数据流冲击 `kube-apiserver`。

### 1.2 单集群三层解耦拓扑

```mermaid
graph TB
    subgraph "调用方 (Web 控制台 / kpctl CLI & MCP / 上层业务平台)"
        Clients["Web 控制台 · kpctl / AI Agent · 上层业务平台"]
    end

    subgraph "单集群一体化部署：charts/kp-cluster (api.enabled=true)"
        subgraph "控制面 API Server：kp-apiserver (多副本无状态)"
            APIGW["API & Auth Server 层<br/>• API Key / OIDC / Trusted JWKS JWT 认证 (Fail-Closed)<br/>• Per-Caller K8s RBAC Impersonation<br/>• 内存离散容量缓存 (inventory) & 24h 幂等缓存<br/>• 15min Ed25519 STS 签发 & /.well-known/jwks.json<br/>• 内置零构建 Cluster & OpenAPI Inspector (/ & /docs)"]
        end

        subgraph "集群内自治执行面 (K8s APIServer + 11 个 Operators / 32 CRDs)"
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
   - **纯物理计量统计学与流水导出**：`GET /v1/metering` 与 `GET /v1/workspaces/{ws}/metering`（及游标分页 **`GET /v1/metering/records`** / **`GET /v1/workspaces/{ws}/meteringRecords`**）均仅汇总集群本地物理 `UsageRecord`（`math/big.Rat` 精确求和），严格不含任何价格、单价或货币字段；商业计费归属上层 `kubeport-cloud`；
   - **边缘转发鉴权（`/v1/auth/verify`）**：提供 `GET|POST /v1/auth/verify`（兼容 `/api/v1/auth/verify`），供 Envoy `SecurityPolicy` (`extAuth`) 对 `GatewayRoute` 进行身份与工作空间成员校验。
4. **零信任身份透传（Per-Caller K8s RBAC Impersonation）**：`auth.New` 默认 **Fail-Closed**（未配置鉴权源且未显式 `--allow-anonymous` 时拒绝启动）；每个请求经校验后（含 Trusted JWKS JWT、API Key、`--accounts-file` 或 OIDC）附带 `Impersonate-User` / `Impersonate-Group` 访问本地 `kube-apiserver`，由集群 RBAC 唯一裁决权限。
5. **边缘数据面 Ed25519 STS 直连**：`POST /v1/sts/token`（别名 `POST /v1/iam:mintScopedToken`）签发 15 分钟短效 Ed25519 JWT；边缘网关缓存 `GET /.well-known/jwks.json` 离线验签。水平扩容多副本（`api.replicas >= 2`）时只需共享 `api.sts.signingKeySecret`。
6. **24 小时内存幂等保护（`apiserver/idempotency.go`）**：`POST /v1/*` 识别 **`Idempotency-Key`**（兼容 `X-Kubeport-Idempotency-Key`）请求头，并在对象写入 `kubeport.scclabs.dev/idempotency-key` 注解，保障客户端与 AI Agent 超时重试幂等。

> **编译隔离边界**：`apiserver/` 通过编译期 `depguard` 严禁 `import modules/*`，仅引用 `apis/`、`pkg/` 与 `cli/ui`。

---

## 3. `kpctl` 客户端、MCP Server 与内嵌 Web 控制台

### 3.1 确定性 CLI（`kpctl`）与内置 MCP Server

1. **Agent-First 确定性 CLI**：在管道或 `KP_AGENT=1` 下自动关闭交互与 ANSI 色彩，统一输出 JSON 与 `{"code","message","hint","retryable"}` 结构化自愈错误（可重试错误退出码 `75`），支持 `kpctl schema {kind}`、`--help-json`、`--wait` 与 `--idempotency-key`；支持 `kpctl config set-context / use-context` 管理多套端点或账号上下文，提供 `gateway`、`metering`、`pricing`、`user` 等管理与业务子命令。
2. **内置标准 MCP Server（`kpctl mcp serve`）**：一键向 Claude Code、Cursor、Codex 暴露容量探测、开发机/训练/推理/沙箱/RL/网关/工作空间编排与日志检索工具。

### 3.2 内置 Cluster & OpenAPI Inspector（`/` & `/docs`）与独立控制台

- **单集群开发调试零构建 Inspector**：`kp-apiserver` 内嵌单页原生 HTML 应用（`apiserver/server/inspector.html`），无需 Node/Bun 构建也不拉取任何外部 CDN，启动 `--enable-console=true` 后即可直接在浏览器打开 `/` 或 `/docs` 完成单集群登录凭证校验、实时节点/库存浏览、`UsageRecord` 物理流水查看与 OpenAPI 3.1 接口调试；
- **生产多集群 React Web 控制台**：面向多集群统一入口、工作空间内钱包、包节点购买资源组、账号管理与定价规则维护的完整 React 控制台位于独立子项目 **[`kubeport-cloud/web`](../../kubeport-cloud/web)**，由 `kp-cloud` 托管并经 60 秒委派 JWT 与任意数量的 `kp-apiserver` 协同工作。
