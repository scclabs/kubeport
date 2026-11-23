# 多租户零信任安全模型与准入控制（Webhook / CEL）架构设计

本文档作为跨模块横切架构规范，系统定义 **KubePort** 在多租户共享 GPU 集群场景下的**四层纵深安全防御体系**与**准入控制（Admission Control）硬约束**。全部四道防线在**单集群无状态模式（`standalone`，零外置数据库）**下即可 100% 独立生效，彻底堵死越权占卡、计量标签伪造、存储路径穿越与容器内核逃逸风险；在多集群联邦扩展模式（`fleet`）下则进一步叠加跨集群前置校验。

## 1. 威胁模型与信任边界定义

在多团队共用的算力集群中，安全设计遵循**“零信任假设”**：
- **租户成员及其提交的训练脚本 / 推理镜像 / Agent 生成代码均视为潜在不可信输入**；
- 任何安全边界如果仅靠客户端（`kpctl` / 前端 UI）校验，攻击者只需绕过 UI 直接发送构造好的 API / YAML 请求即可击穿；因此**所有鉴权、配额、资源池归属、存储挂载边界与容器特权限制必须在集群控制面强制执行**。

```mermaid
graph TB
    Req["外部请求 (第三方 SaaS / Web 控制台 / kpctl / MCP)"] --> L1["第一道防线：无状态认证、K8s RBAC 模拟与边缘 STS 离线验签<br/>(API Key / Password / OIDC · Impersonate-User/Group · 15m Ed25519 STS + JWKS)"]
    L1 --> L2["第二道防线：集群内准入控制 (Validating Webhook & CRD CEL 六条铁律)<br/>(命名空间一致 · 资源池白名单 · 禁伪造系统标签 · HostNetwork 整机独占 · 防路径穿越)"]
    L2 --> L3["第三道防线：存储与运行时内核隔离<br/>(PV 物理根路径锚定 · 禁特权容器 · gVisor/Kata 沙箱)"]
    L3 --> L4["第四道防线：东西向与南北向网络微隔离<br/>(租户级默认拒绝 NetworkPolicy + 边缘观测 AST 语法树隔离)"]
```

## 2. 第一道防线：API 网关鉴权、RBAC 模拟与边缘短效 STS

### 2.1 单集群默认安全基线（零外部数据库）

1. **Fail-Closed 认证与最小权限 RBAC 模拟（`kp-hub --mode=standalone`）**：
   - API 网关默认 **Fail-Closed**：未配置 `--keys-file` / `--accounts-file` / OIDC 且未显式开启 `--allow-anonymous` 时拒绝启动；API Key（`kp_sk_...`）经恒定时间 SHA-256 哈希比对，自然人账号支持 bcrypt 口令登录与 OIDC PKCE 单点登录（会话令牌仅驻留内存，不落盘）；
   - **单一权限真相源（Per-Caller Impersonation）**：API 网关仅负责识别调用者身份（`*identity.Principal`），向本集群 `kube-apiserver` 转发的每一次用户请求都附带 `Impersonate-User: <user>@<keyID>#<workspace>` 与 `Impersonate-Group: kubeport:relay, kp:workspace:<ws>`，由集群自身 `pkg/tenancy` 生成的最小权限 RBAC 裁决具体读写权限——API 网关绝不维护第二套分裂的授权逻辑，也绝不能绕过模拟权限越权操作。
2. **数据面 15 分钟 Ed25519 STS 降权令牌（零中心库依赖离线验签）**：
   - 客户端访问开发机终端（Edge SSH Gateway）、推理接口或边缘日志/指标（`kp-o11y-gateway`）前，向集群 API 网关调用 `POST /v1/sts/token`（兼容别名 `POST /v1/iam:mintScopedToken`）换取 **15 分钟短效 Ed25519 STS JWT**，权限严格收敛至单个 `workspace`、单资源 `uid` 与指定动作集合；
   - 各集群边缘网关本地缓存 `GET /.well-known/jwks.json`（兼容 `/v1/.well-known/jwks.json`）公钥集完成离线验签，既防止长期凭证泄露至边缘数据面，又确保边缘热路径零外部依赖。
3. **底层 `kube-apiserver` 不对外暴露与禁裸 Pod 铁律**：
   - 算力集群的 Kubernetes API 与 `*.scclabs.dev` CRD **严禁向任何外部业务方或租户开放直接访问**（无 kubeconfig 分发与 `/k8s/*` 透传）；
   - 集群内部各工作负载 Pod 默认禁用或最小化 ServiceAccount Token，**严禁向任何租户命名空间或业务容器授予创建/修改原生裸 `Pod` / `PV` / `ResourceQuota` / `NetworkPolicy` 的权限**：即便单个业务容器或上游凭证遭遇异常，也绝不可能绕过受控 Operator 启动 `privileged: true`、`hostNetwork: true` 且脱离计量的裸 Pod！

### 2.2 多集群联邦扩展（`--mode=fleet`，可选）

启用多集群联邦与单套 PostgreSQL 持久化扩展时，可在上述单集群基线之上叠加中心 IAM 与商业多租户边界：
- **三层分级 IAM 与扁平租户隔离**：`kp-hub` 内置三层角色模型——**超级管理员（`platform_admin`）**可管理全部租户、工作空间、用户、规格定价与集群基础设施；**租户管理员（`tenant_admin`）**仅可管理归属自身租户的用户（不可操作超级管理员或跨租户用户）与工作空间（受限于租户 `allowedResourcePools` 与 `quota`）；**普通用户（`user`）**仅限授权工作空间内操作。所有写接口（含 `POST /api/v1/apply`）均在服务端强制校验租户边界；
- **mTLS 反向隧道证书钉死**：边缘/BYOC 算力集群经一次性 Bootstrap Token 换取绑定集群名 DNS SAN 的客户端证书，建立 `:9443` mTLS 反向隧道，杜绝集群冒充；
- **欠费/风控一键冻结**：调用 `:suspend` 将租户置为 `SUSPENDED` 后，联邦控制面立即阻断新建请求并异步下发存量停机指令。

## 3. 第二道防线：集群准入控制（Validating Webhook & CRD CEL 六条铁律）

在单集群内，所有跨对象引用与标签完整性校验均通过 CRD 内置 CEL 校验规则结合 `kp-operator-core` 内嵌的轻量 `ValidatingAdmissionWebhook` 强制实施，不依赖任何外置数据库：

| 准入规则编号 | 拦截的越权攻击场景 | 强制校验逻辑 |
| :--- | :--- | :--- |
| **Rule 1：命名空间与 `spec.workspace` 强一致** | 用户在自己有权限的 `team-a` 命名空间提交 `DevBox`，却将 `spec.workspace` 写成 `team-b`，试图把账单嫁祸给 `team-b` 或触发控制器跨空间创建资源 | 强制要求 `metadata.namespace == wellknown.WorkspaceNamespace(spec.workspace)`，且 `spec.workspace` 字段创建后不可变（CEL `self == oldSelf`） |
| **Rule 2：物理资源池与规格准入白名单** | 普通租户在请求中将 `spec.resourcePool` 改为其他部门的独占 H800 池 | 实时读取集群 `Workspace` 与 `ResourcePool` 对象，校验 `spec.resourcePool ∈ Workspace.spec.resourcePools` 且 `spec.instanceType ∈ ResourcePool.spec.instanceTypes` |
| **Rule 3：系统契约标签与计量对象防篡改** | 租户调用 Patch 删除或修改对象上的 `workspace.scclabs.dev/*`、`metering.scclabs.dev/*` 标签以逃避计量与监控归集 | 仅允许 `kubeport-system` 控制器 ServiceAccount 写入 `*.scclabs.dev/*` 受保护前缀标签及创建/修改 `UsageRecord` 对象 |
| **Rule 4：`HostNetwork` 整机独占限制** | 在多租户共享节点池提交开启 `rdma: true`（触发 `hostNetwork: true`）的小规格任务，监听宿主机端口嗅探邻租户流量 | 校验仅当所选 `InstanceType` 为整机独占规格或所在 `ResourcePool` 声明为单租户独占池时才允许启用 `HostNetwork` |
| **Rule 5：跨空间构建上下文越界拦截** | 在 `ImageBuild` 或 `DevBoxVolume` 的 `subPath` 中填入 `../../other-tenant` 路径穿越字符 | 静态正则与 `filepath.Clean` 校验所有 `subPath` / `mountPath`，严禁包含 `..` 段或覆盖平台保留挂载点 |
| **Rule 6：租户硬配额前置拦截** | 当 `Workspace.spec.suspend == true` 或并发作业数已达 `quota.maxConcurrentJobs` 时继续堆积提交新作业 | 在准入阶段快速返回 `403 Forbidden` 结构化配额超限提示，避免产生大量无效 Pending 对象 |

> **多集群扩展前置校验（`fleet` + PostgreSQL 可选）**：在多集群联邦持久化模式下，中心 `kp-hub` 在落盘事务内额外执行 Fail-Fast 校验——包括租户 `ACTIVE` 状态、`CLUSTER_LOCAL` 存储卷与目标 `Queue` 所属 `cluster_id` 一致性（不一致即刻返回 `400 INVALID_ARGUMENT`），以及基于 `pg_advisory_xact_lock` 的队列 `burst_gpus` / 父租户 `wholesale_quotas` 实时聚合拦截。

## 4. 第三道防线：容器运行时与存储物理边界加固

1. **常规工作负载默认无特权基线**：
   - `DevBox`、`TrainJob`、`InferService` 容器默认禁止 `privileged: true`、禁止挂载宿主机 Docker / containerd 套接字、禁止 `hostPID` / `hostIPC`；
   - 在线构建 `Dockerfile` 强制在独立 `{workspace}-build` 命名空间以 Rootless BuildKit 非 root UID 运行；
   - AI Agent 不可信代码执行强制落入 [gVisor](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/) 或 [Kata Containers](https://katacontainers.io/) 虚拟化沙箱，剥离全部 Linux Capabilities 并禁用集群 Token 自动挂载。
2. **存储卷物理根隔离与密钥零拷贝**：
   - `SharedVolume` 在集群静态 `PersistentVolume` 层直接将导出根路径锚定在租户专属子目录，消除客户端侧 `SubPath` 绕过面；
   - `ObjectMount` 引用的 AK/SK Secret 始终保留在租户自身命名空间，控制面绝不打印或跨空间复制明文凭据。

## 5. 第四道防线：网络微隔离与可观测查询沙箱

1. **东西向默认零信任网络策略**：每个租户命名空间自动物化基准 `NetworkPolicy`（推荐底层采用 [Cilium](https://docs.cilium.io/en/stable/) eBPF 策略执行），阻断跨租户容器互访与 `{workspace}-build` 构建容器向业务空间的横向连接。
2. **推理引擎 `/metrics` 内部保护**：许多开源推理服务（如 [vLLM](https://docs.vllm.ai/en/latest/design/metrics/)）在同一端口同时提供带 API Key 保护的 `/v1/*` 接口与无鉴权的 `/metrics` 接口；南北向七层网关路由规则显式屏蔽外部路径访问 `/metrics`，仅允许集群内部采集器抓取。
3. **可观测查询语法树强隔离**：`kp-o11y-gateway` 对所有外部传入的 PromQL 与 LogsQL 在抽象语法树（AST）级别强制重写注入 `namespace="{ws}"`（参考 [prom-label-proxy](https://github.com/prometheus-community/prom-label-proxy)），确保任何监控查询绝不可能越过当前授权工作空间边界。
