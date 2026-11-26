# KubePort Cloud 多集群商业控制面架构设计

本文档阐述 `kubeport-cloud` 的系统架构拓扑、**单集群执行面 vs 多集群商业面的数据归属边界**、基于 **Ed25519 JWKS 的免隧道身份委派模型**，以及**钱包归于工作空间（Wallet in Workspace）与资源组独立管理**的产品领域模型。

---

## 1. 总体分层架构拓扑

```mermaid
flowchart TB
    User["终端用户 / 企业管理员 / CLI & OpenAPI 客户端"]
    subgraph Cloud["kubeport-cloud (多集群商业与治理控制面 · Huma v2 + chi/v5)"]
        UI["React 管理控制台 (web/)<br/>工作空间内钱包 · 资源组按天包节点 · 多集群切换"]
        APISrv["Huma v2 REST & OpenAPI 3.1 服务<br/>• 中央 IAM (/v1/users, /v1/keys, /v1/auth/login)<br/>• Ed25519 JWKS 签发 (/.well-known/jwks.json)<br/>• 商业 API (Wallet / Pricing / PoolOrders / Metering)<br/>• 透传代理 (/v1/* & /api/v1/* → 目标集群)"]
        Rec["后台协调器 (pkg/reconciler)<br/>• Transactional Outbox 下发与退避重试<br/>• 订单状态收敛、失败自动退款与到期释放<br/>• 增量游标物理计量拉取与扣费<br/>• 余额 <=0 自动触发跨集群 Workspace :suspend"]
        PG[("PostgreSQL (PGStore)<br/>用户 · 集群清单 · 钱包账本 · 订单<br/>Outbox · 定价规则 · 计量游标与扣费流水")]
        UI --> APISrv
        APISrv <--> PG
        Rec <--> PG
    end

    subgraph ClusterA["单集群 A: kp-apiserver (零外部 DB · --trusted-jwks-url)"]
        KPA["无状态 API + RBAC Impersonation<br/>(DevBox / TrainJob / InferService / ResourcePool.autoAllocate / UsageRecord)"]
    end

    subgraph ClusterB["单集群 B: kp-apiserver (零外部 DB · --trusted-jwks-url)"]
        KPB["无状态 API + RBAC Impersonation<br/>(DevBox / TrainJob / InferService / ResourcePool.autoAllocate / UsageRecord)"]
    end

    User -->|"1. Bearer kp_sess_* / kp_sk_*"| APISrv
    APISrv -->|"2. 注入 60s Ed25519 JWT (iss/sub/groups/workspaces)"| ClusterA & ClusterB
    Rec -->|"3. Admin JWT + Idempotency-Key (建池/冻结/拉取计量)"| ClusterA & ClusterB
    ClusterA -. "4. 启动时与定期缓存公钥 (/.well-known/jwks.json)" .-> APISrv
    ClusterB -. "4. 启动时与定期缓存公钥 (/.well-known/jwks.json)" .-> APISrv
```

---

## 2. 核心架构决策：什么进 PostgreSQL，什么绝不同步进 PG？

多集群控制面最容易踩的坑，是把各个 Kubernetes 集群的 Pod / DevBox / TrainJob / PVC 全量同步进中心 PG 库——一旦集群网络闪断、Watch 丢事件或状态字段演变，中心数据库与底层集群立刻出现“双真相脑裂”。

`kubeport-cloud` 坚持严格的**单事实源（SSOT）隔离原则**：

| 数据类别 | 事实源 (SSOT) | 是否存入 PG | 同步与一致性机制 |
| :--- | :--- | :---: | :--- |
| **用户、API Key、多集群注册清单** | `kubeport-cloud` PG | ✅ **是** | 主控直接写入 PG；通过 60 秒 JWT 动态投射至下游集群，不在集群内创建冗余 Secret。 |
| **钱包余额、划拨流水、定价规则、资源组订单** | `kubeport-cloud` PG | ✅ **是** | 本地 ACID 事务 + `EntryID` 幂等键 + **Transactional Outbox** 异步交付下游集群。 |
| **物理用量增量游标与计费流水 (`billing_charges`)** | 单集群 `UsageRecord` → PG 增量归档 | ✅ **部分归档** | 按 `(cluster, record_id)` 持续对齐并记录已扣费快照 `billed_quantity`，保证崩溃恢复永不重扣/漏扣。 |
| **工作负载与计算资源（`DevBox`、`TrainJob`、`InferService`、`Queue`、`SharedVolume` 等 32 个 CRD）** | **各单集群 `kube-apiserver`** | ❌ **绝不落库** | 列表/详情/生命周期动作由 `pkg/api/proxy.go` 携带 60s Delegated JWT 直连实时透传，仅 `/v1/overview` 与 `/v1/inventory` 并行扇出内存聚合。 |
| **专属资源组与空闲物理节点纳管结果 (`status.allocatedNodes`)** | 单集群 `ResourcePool` 控制面 | ⚠️ **结果投影** | 订单目标态与费用在 PG，实际选中并加污点的节点列表通过 `ReconcileOrders` 反写回订单的 `allocatedNodes`。 |

---

## 3. 出向直连 + 60 秒 Ed25519 JWT 身份委派（零反向隧道）

1. 用户在 `kubeport-cloud` 登录获取 `kp_sess_*` 或配置 `kp_sk_*` 密钥。
2. 当请求访问某集群（由 `X-Kubeport-Cluster` 请求头、?cluster= 查询参数或单一默认集群指定）时：
   - `pkg/api/proxy.go` 或 `pkg/clusterclient` 先在云侧校验证书与租户空间归属（`principal.Authorize(ws)`）；
   - 通过私钥为本次上游请求现场签发一个有效期 **60 秒** 的 `EdDSA` JWT（`iss`、`sub`、`groups`、`workspaces`、`jti`、`exp`）。
3. 下游各单集群 `kp-apiserver` 启动时配置：
   ```bash
   --trusted-jwks-url https://cloud.example.com/.well-known/jwks.json
   --trusted-jwt-issuer https://cloud.example.com
   ```
   下游通过 `apiserver/auth/jwt.go` 本地缓存 JWK 公钥集离线验证签名，并在审计与 STS 主体映射中使用 `sub`；多租户 RBAC 授权已在 `kubeport-cloud` 代理层完成，不再依赖单集群 Kubernetes `Impersonate-User` / `Impersonate-Group`。

---

## 4. 商业领域模型：钱包在空间内、资源组独立管理

### 4.1 钱包归属工作空间（`Wallet in Workspace`）

- 费用结算与团队预算归属自然对齐 **`Workspace`** 边界：
  - 每个工作空间拥有一个**工作空间主钱包**（`owner == ""`），用于团队共享负载后付费扣款与整机包节点采购；
  - 空间所有者或管理员可通过 `POST /v1/workspaces/{ws}/wallet:transfer` 将主钱包资金划拨至**成员子钱包**（`owner == "<username>"`），便于在共享集群中为团队成员核定独立消费预算。
- 所有金融操作使用 `math/big.Rat` 精确十进制运算与 PostgreSQL `FOR UPDATE` 行锁事务，通过 `wallet_transactions` 只追加账本保障审计可追溯。

### 4.2 资源组独立管理与包节点闭环（`ResourcePool` & `ResourcePoolOrder`）

- 资源组（`ResourcePool`）在导航与视野上保持**独立与全员可见**，而非隐藏在独立“计费”菜单或仅限管理员可见：
  - 平台管理员可通过手动 `nodeSelector` 或声明式 `spec.autoAllocate` 在 `kubeport-cloud` 控制台直接编排共享/专属物理资源池；
  - 工作空间成员在资源组页面即可直接查看集群**实时空闲整机可售数量（`sellableNodes`）** 与当前钱包余额（`:quote`），发起 `Dedicated`（全负载）或 `SharedDevBox`（高密度开发机）包节点购买，并在订单到期前续费（`:renew`）或提前退订释放（`:cancel`，按剩余整小时向下取整原路退款）。
