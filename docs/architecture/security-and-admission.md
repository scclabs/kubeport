# 多租户零信任安全模型与边界校验架构设计

本文档作为跨模块横切架构规范，系统定义 **KubePort** 在多工作空间共享 GPU 集群场景下的**四层纵深安全防御体系**与**控制面服务端 / 控制器边界校验约束**。全部防线在单集群无状态架构下 100% 独立生效，零外部数据库依赖，彻底堵死越权占卡、计量标签伪造、存储路径穿越、SSRF 与容器内核逃逸风险。

## 1. 威胁模型与信任边界定义

在多团队共用的算力集群中，安全设计遵循**“零信任假设”**：
- **工作空间成员及其提交的训练脚本 / 推理镜像 / Agent 生成代码均视为潜在不可信输入**；
- 任何安全边界如果仅靠客户端（`kpctl` / 前端 UI）校验，攻击者只需绕过 UI 直接发送构造好的 API / YAML 请求即可击穿；因此**所有鉴权、配额、资源池归属、存储挂载边界、网络访问列表与容器特权限制必须在 `kp-apiserver`、Kubernetes RBAC 及集群控制器内强制执行**。

```mermaid
graph TB
    Req["外部请求 (上层业务平台 / Web 控制台 / kpctl / MCP)"] --> L1["第一道防线：无状态认证、K8s RBAC 模拟与边缘鉴权<br/>(API Key / Password / OIDC · Impersonate-User/Group · /v1/auth/verify · 15m STS)"]
    L1 --> L2["第二道防线：API Server 守卫 · OpenAPI Schema · 控制器准入核验<br/>(命名空间一致 · 池白名单 · 冻结/配额 · 禁止裸 Pod · 路径穿越检查)"]
    L2 --> L3["第三道防线：存储与运行时内核隔离<br/>(SubPath / 独立构建命名空间 · 禁特权容器 · GeeseFS 凭据隔离 · gVisor/Kata 沙箱)"]
    L3 --> L4["第四道防线：东西向与南北向多面网络微隔离<br/>(kp-ws-baseline-ingress · Workspace.spec.network · Cilium SSRF/FQDN · pkg/sshacl)"]
```

## 2. 第一道防线：API 网关鉴权、RBAC 模拟与边缘短效 STS

1. **Fail-Closed 认证与最小权限 RBAC 模拟（`kp-apiserver`）**：
   - API 网关默认 **Fail-Closed**：未配置 `--keys-file` / `--accounts-file` / OIDC / `--trusted-jwks-url` 且未显式开启 `--allow-anonymous` 时拒绝启动；支持 API Key（`kp_sk_...` SHA-256 哈希比对）、`--accounts-file` 静态口令、OIDC PKCE 以及由上层 `kubeport-cloud` 经 **Trusted JWKS** 签发的短效 `EdDSA`/`RS256` JWT；
   - **两级平台权限 + 单一权限真相源（Per-Caller Impersonation）**：身份模型仅保留 `PlatformAdmin`（集群平台管理员）与普通用户（按 `Workspace.spec.members` 角色 `owner`/`admin`/`member`/`viewer` 授权）。`kp-apiserver` 仅负责识别调用者身份（`*identity.Principal`），向本集群 `kube-apiserver` 转发请求时依据 `wellKnownUID` 设置 `Impersonate-User`，并附带 `Impersonate-Group: kubeport:relay, kp:workspace:<ws>`（仅平台管理员追加 `kp:platform-admin`），由 `modules/workspace` (`pkg/tenancy`) 生成的最小权限 RBAC 裁决具体读写权限。
2. **边缘数据面鉴权（`/v1/auth/verify` 与 15 分钟 Ed25519 STS JWT）**：
   - 浏览器/API 客户端访问 `GatewayRoute`（`AuthModeWorkspaceMember`）暴露的推理服务或 `DevBox` 预览端口时，Envoy `SecurityPolicy` 经 `GET|POST /v1/auth/verify` 向 `kp-apiserver` 执行转发鉴权（校验持有凭证是否有效且具备目标 `workspace` 成员资格）；
   - 客户端接入 STS 保护的数据面通道前，可调用 `POST /v1/sts/token`（兼容别名 `POST /v1/iam:mintScopedToken`）签发 **15 分钟短效 Ed25519 STS JWT**，各边缘网关定期拉取 `GET /.well-known/jwks.json`（兼容 `/v1/.well-known/jwks.json`）完成离线验签。
3. **底层 `kube-apiserver` 不对外暴露与服务端管理边界守卫**：
   - 算力集群的 Kubernetes API 与 `*.scclabs.dev` CRD **严禁向任何外部业务方或用户开放直接访问**（无 kubeconfig 分发与 `/k8s/*` 透传）；
   - 集群工作负载 Pod 禁用自动挂载控制面特权 Token，**严禁向任何工作空间成员授予直接创建原生 `Pod` / `PV` / `ResourceQuota` / `NetworkPolicy` / `CiliumNetworkPolicy` 的写权限**；
   - `kp-apiserver` 对管理写操作执行显式服务端边界守卫：创建/删除 `Workspace`、写/改 `ResourcePool`（含 `autoAllocate`）与写入 `UsageRecord` 仅限 `platform_admin`（工作空间 `owner`/`admin` 可通过 `POST /v1/apply` 经 `sanitizeWorkspaceUpdateForAdmin` 受限更新本空间成员/展示信息，绝不可自提配额、资源池或 `cohort`）；普通成员创建/删除 `SSHKey` 由 `enforceSSHKeyOwner` 锁定只能操作自身身份的公钥；用户管理与商业钱包鉴权则由独立服务 `kubeport-cloud` 在上层统一强制执行。

## 3. 第二道防线：API 服务端约束、OpenAPI 校验与控制器边界守卫

> **当前实现机制说明**：KubePort 当前未启用独立的内嵌 `ValidatingAdmissionWebhook` 或跨对象 CRD `XValidation` CEL 钩子，而是通过 **`kp-apiserver` 服务端写入守卫 + CRD OpenAPI Schema 校验 + Kubernetes `ResourceQuota` + 控制器 `Reconcile` 前置校验** 四重协同确保多租户硬边界无法被绕过（Webhook / CEL 为可选的纵深加固增强项）。

| 约束维度 | 拦截的越权风险场景 | 当前集群内实际强制执行机制 |
| :--- | :--- | :--- |
| **1. 命名空间与 `spec.workspace` 一致** | 提交 `DevBox` / `TrainJob` 时将 `spec.workspace` 写成邻团队工作空间以转嫁用量或触发跨空间操作 | `apiserver/kindapi.go` / `apply.go` 与 `pkg/kubeutil.ValidateWorkspaceNamespace` 校验 `metadata.namespace == wellknown.WorkspaceNamespace(spec.workspace)` |
| **2. 物理资源池与规格准入白名单** | 普通用户指定未授权的独占 `ResourcePool` 或不兼容 `InstanceType` | 控制器调用 `kubeutil.ValidatePoolAccess` 校验 `spec.resourcePool ∈ Workspace.spec.resourcePools` 且 `InstanceType` 属于该池，违规立即置为 `Invalid` 并拒绝创建 Pod；网关读取时过滤未授权独占/共享池 |
| **3. 专有标签、计量与服务端只读字段防护** | 用户伪造 `status`、`UsageRecord` 或篡改专属构建命名空间/网关配额 | SSA 写入入口（`apiserver/apply.go`）在服务端强制剥离 `status` 与只读 `metadata` 字段；`UsageRecord` 仅限系统/管理员；`modules/gateway` 独立核验 `Workspace.spec.quota.maxDedicatedGateways`；控制器强制覆写标准 `WorkloadLabels` |
| **4. 独占网关访问与硬件拓扑隔离** | 未启用独占能力的工作空间访问共享网关之外的独占网关，或在非独占池混部高风险任务 | `Workspace.spec.network.gatewayAccessMode` 约束路由绑定与网关可见性（`gatewaySharePolicy`）；独占 `ResourcePool` 自动同步节点 Taint 并强制注入 `nodeSelector` 与 `Toleration` |
| **5. 跨空间构建、挂载与压缩包路径穿越** | 在 `SharedVolume`、`DevBoxVolume`、`kp-fileagent` 或 `:upload` 中构造 `../` 或符号链接逃逸 | `storagepack` / `devboxpack.ValidateVolumes` / `pkg/volumeio` 对 `subPath`、挂载路径（`DevBox` 亦拒绝不支持的 `cloudDisk`）、归档路径、绝对符号链接与体积上限执行严格校验与拒绝 |
| **6. 工作空间冻结与物理配额拦截** | `Workspace.spec.suspend == true` 或达到并发/GPU 配额上限后继续提交算力任务 | `modules/workspace` 将挂起空间的 Kubernetes `ResourceQuota` `hard["pods"]` 置为 `"0"` 阻断算力 Pod 调度同时保留持久化 PVC；Kueue `ClusterQueue`/`LocalQueue` 拦截超额并发 |

## 4. 第三道防线：容器运行时与存储物理边界加固

1. **常规工作负载默认无特权基线与构建命名空间隔离**：
   - `DevBox`、`TrainJob`、`InferService` 容器默认禁止 `privileged: true`、禁止挂载宿主机 Docker / containerd 套接字、禁止 `hostPID` / `hostIPC`；
   - `ImageBuild`（`BuildKit` 模式）在独立隔离构建命名空间 `{workspace}-build`（`BuildNamespace`）内的无特权 Rootless BuildKit 容器运行，并与工作空间业务网络隔离（禁止访问业务存储卷与邻租户网段）；
   - AI Agent 不可信代码执行强制落入 [gVisor](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/) 或 [Kata Containers](https://katacontainers.io/) 虚拟化沙箱（`SandboxPool` / `Sandbox`），配置严格 `SecurityContext`、剥离全部 Linux Capabilities 并禁用集群 `ServiceAccount` Token 自动挂载。
2. **存储隔离与密钥零拷贝**：
   - `SharedVolume` 在工作空间内部生成 PVC 并按工作空间白名单（`reservedForWorkspaces`）授权访问与子路径划分（`SubPath`）；
   - `ObjectMount` 引用的 AK/SK Secret 始终保留在工作空间自身命名空间，由 `DevBox` GeeseFS Native Sidecar 原地加载，控制面绝不跨空间复制明文凭据。

## 5. 第四道防线：多平面网络微隔离与网关 ACL 防护

1. **工作空间基准入站隔离与 `spec.network` / `NetworkAccessPolicy` 零信任控制**：
   - `modules/workspace` 为工作空间默认生成 `kp-ws-baseline-ingress` `NetworkPolicy`（除非显式设置 `spec.network.isolateCrossWorkspace: false`）；
   - `modules/gateway` 联合调谐 `Workspace.spec.network`（`egressMode: AllowAll | Allowlist | Blocklist | DenyAll`、CIDR/域名黑白名单）与 `NetworkAccessPolicy`，下发 `CiliumNetworkPolicy`（自动在出站规则注入 **`169.254.169.254/32` 云厂商元数据 SSRF 阻断**、放行内部核心 DNS 与集群服务并支持 `toFQDNs` 域名级过滤；非 Cilium 集群降级生成标准 K8s `NetworkPolicy`）并对 `{workspace}-build` 构建命名空间执行隔离约束。
2. **SSH 与 L7 网关细粒度访问控制**：
   - `SSHGateway` & `SSHRoute` 通过 `pkg/sshacl`（`acl.json`）在启用 `externalTrafficPolicy: Local` / `PROXY protocol v2` 保留真实源 IP 的前提下执行 `allowedCIDRs`/`deniedCIDRs` 白黑名单核验（全局规则与路由规则无交集时默认失败关闭 Fail-Closed），专属 `SSHGateway` 还将允许的源网段同步至 Service `loadBalancerSourceRanges`；
   - `HTTPGateway` & `GatewayRoute` 统一由 Gateway API（可选 Envoy Gateway `SecurityPolicy` / `ClientTrafficPolicy` `trustedProxyHops`）执行源 IP CIDR 过滤与 `/v1/auth/verify` 成员态转发鉴权；
   - *(规划扩展)* 针对可观测查询的 `kp-o11y-gateway`（PromQL/LogsQL AST `namespace="{ws}"` 强制改写）设计规划详见 [可观测性架构设计](../design/observability.md)。
