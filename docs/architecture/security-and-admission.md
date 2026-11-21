# 多租户零信任安全模型与准入控制（Webhook / CEL）架构设计

本文档作为跨模块横切架构规范，系统定义 **KubePort** 在多租户共享 GPU 集群场景下的**四层纵深安全防御体系**与**准入控制（Admission Control）硬约束**，彻底堵死越权占卡、计量标签伪造、存储路径穿越与容器内核逃逸风险。

## 1. 威胁模型与信任边界定义

在多团队共用的算力集群中，安全设计遵循**“零信任假设”**：
- **租户成员及其提交的训练脚本 / 推理镜像 / Agent 生成代码均视为潜在不可信输入**；
- 任何安全边界如果仅靠客户端（`kpctl` / 前端 UI）校验，攻击者只需绕过 UI 直接发送构造好的 API / YAML 请求即可击穿；因此**所有配额、资源池归属、存储挂载边界与容器特权限制必须在集群控制面强制执行**。

```mermaid
graph TB
    Req["外部请求 (第三方 SaaS / 渠道商 / Web / kpctl / MCP)"] --> L1["第一道防线：中心 IAM、多租户隔离与边缘 STS 离线验签<br/>(Principal/iam_bindings · AK/SK & OIDC · 15min Ed25519 STS JWT + JWKS)"]
    L1 --> L2["第二道防线：双层准入控制 (Hub 事务前置校验 + Spoke Webhook/CEL)<br/>(租户 ACTIVE · 存储亲和 · 咨询锁配额 · 资源池白名单 · 禁伪造系统标签)"]
    L2 --> L3["第三道防线：存储与运行时内核隔离<br/>(PV 物理根路径锚定 · 禁特权容器 · gVisor/Kata 沙箱)"]
    L3 --> L4["第四道防线：东西向与南北向网络微隔离<br/>(租户级默认拒绝 NetworkPolicy + 边缘观测 AST 语法树隔离)"]
```

## 2. 第一道防线：中心 IAM、数据面短效 STS 与最小权限 RBAC

1. **身份域与资源域正交的中心 IAM（`kp-hub` PostgreSQL）**：
   - 身份主体（`principals`）与单个租户解耦：自然人（`USER`，对接 OIDC）与服务凭证（`SERVICE_ACCOUNT`，AK/SK 经 Argon2id/Bcrypt 哈希存储）通过 `iam_bindings` 以 $M:N$ 关系绑定至 `PLATFORM`、`TENANT` 或 `WORKSPACE` 作用域（如 `tenant.admin`、`tenant.reseller`、`workspace.developer`）；
   - **两级租户隔离与一键风控冻结**：`WHOLESALE` 渠道商仅能管理 `parent_tenant_id` 归属自身的 `SUB_TENANT`（数据库约束限定最大层级深度为 `1`）；BYOC 集群通过 `clusters.ownership_tenant_id` 强制隔离仅对归属租户可见；当租户被调用 `:suspend` 置为 `SUSPENDED` 时，API 层立即阻断新建请求并由 Sync Engine 下发存量停机指令。
2. **数据面 15 分钟 Ed25519 STS 降权令牌（零中心库依赖离线验签）**：
   - 客户端访问开发机终端（Edge SSH Gateway）、推理接口或边缘日志/指标（`kp-o11y-gateway`）前，向 `kp-hub` 调用 `POST /v1/iam:mintScopedToken` 换取 **15 分钟短效 Ed25519 STS JWT**，权限严格收敛至单个 `workspace`、单资源 `uid` 与指定动作集合；
   - 各子集群边缘网关本地缓存 `GET /v1/.well-known/jwks.json` 公钥集完成离线验签，既防止中心长期凭证泄露至边缘数据面，又确保边缘热路径对中心数据库零依赖。
3. **子集群最小权限 RBAC 与禁止裸 Pod 铁律（纵深防御 & Tier-2 内核路径）**：
   - 在中心 Sync Engine 模式中，子集群仅开放受控的 `kp-hub` 同步凭证对白名单 CRD（`*.scclabs.dev`）执行 Server-Side Apply；在 Tier-2 纯 Operator 模式或原生透传路径中，经 Kubernetes `Impersonate-User` / `Impersonate-Group: kp:workspace:{ws}` 落入 `WorkspaceReconciler` 下发的四级角色（`viewer` / `member` / `admin` / `owner`）；
   - **严禁授予租户成员直接 `create` / `patch` 原生裸 `Pod` / `PV` 的权限**：否则攻击者可手写一个 `privileged: true`、`hostNetwork: true`、挂载宿主机根目录且不带计量标签的裸 Pod，瞬间击穿全部隔离与计费体系！

## 3. 第二道防线：双层准入控制（Hub 事务前置校验 + Spoke Webhook / CEL）

在请求落盘与下发子集群前，系统执行两级强一致校验：
- **中心控制面 Fail-Fast 事务校验（`kp-hub` PostgreSQL）**：在单库 ACID 事务内同步校验租户状态 `ACTIVE`、`CLUSTER_LOCAL` 存储卷与目标 `Queue` 所属 `cluster_id` 一致性（不一致即刻返回 `400 INVALID_ARGUMENT`），并通过 `pg_advisory_xact_lock(hashtext(queue_id))`（渠道子租户按固定序同时锁定父租户批发池）对 `is_active = TRUE` 活跃算力实时 `SUM` 聚合校验 `burst_gpus` 与 `wholesale_quotas` 上限，彻底消灭配额死账；
- **子集群侧准入控制六条铁律（Validating Webhook & CRD CEL）**：针对跨对象引用与标签完整性校验，通过 CRD 内置 CEL 校验规则结合 `kp-operator-core` 内嵌的轻量 `ValidatingAdmissionWebhook` 强制实施：

| 准入规则编号 | 拦截的越权攻击场景 | 强制校验逻辑 |
| :--- | :--- | :--- |
| **Rule 1：命名空间与 `spec.workspace` 强一致** | 用户在自己有权限的 `team-a` 命名空间提交 `DevBox`，却将 `spec.workspace` 写成 `team-b`，试图把账单嫁祸给 `team-b` 或触发控制器跨空间创建资源 | 强制要求 `metadata.namespace == wellknown.WorkspaceNamespace(spec.workspace)`，且 `spec.workspace` 字段创建后不可变（CEL `self == oldSelf`） |
| **Rule 2：物理资源池与规格准入白名单** | 普通租户在 YAML 中将 `spec.resourcePool` 改为其他部门的独占 H800 池 | 实时读取集群 `Workspace` 与 `ResourcePool` 对象，校验 `spec.resourcePool ∈ Workspace.spec.resourcePools` 且 `spec.instanceType ∈ ResourcePool.spec.instanceTypes` |
| **Rule 3：系统契约标签与计量对象防篡改** | 租户调用 Patch 删除或修改对象上的 `workspace.scclabs.dev/*`、`metering.scclabs.dev/*` 标签以逃避计量与监控归集 | 仅允许 `kubeport-system` 控制器 ServiceAccount 写入 `*.scclabs.dev/*` 受保护前缀标签及创建/修改 `UsageRecord` 对象 |
| **Rule 4：`HostNetwork` 整机独占限制** | 在多租户共享节点池提交开启 `rdma: true`（触发 `hostNetwork: true`）的小规格任务，监听宿主机端口嗅探邻租户流量 | 校验仅当所选 `InstanceType` 为整机独占规格或所在 `ResourcePool` 声明为单租户独占池时才允许启用 `HostNetwork` |
| **Rule 5：跨空间构建上下文越界拦截** | 在 `ImageBuild` 或 `DevBoxVolume` 的 `subPath` 中填入 `../../other-tenant` 路径穿越字符 | 静态正则与 `filepath.Clean` 校验所有 `subPath` / `mountPath`，严禁包含 `..` 段或覆盖平台保留挂载点 |
| **Rule 6：租户硬配额前置拦截** | 当 `Workspace.spec.suspend == true` 或并发作业数已达 `quota.maxConcurrentJobs` 时继续堆积提交新作业 | 在准入阶段快速返回 `403 Forbidden` 结构化配额超限提示，避免产生大量无效 Pending 对象 |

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
