# Huma OpenAPI 接口清单与故障一致性保障（`kubeport-cloud`）

本文档说明 `kubeport-cloud` 基于 **chi/v5 + Huma v2 (`humachi`)** 构建的标准 REST API，以及面向**网络抖动、节点抢占、部分失败和重复回调**场景的数据一致性保证机制。

---

## 1. Huma v2 OpenAPI 3.1 API 接口清单

所有路由同时在 **`/v1/*`**（CLI / SDK）与 **`/api/v1/*`**（Web 控制台同源）暴露；完整机器学习与人机交互式契约见：
- **OpenAPI 3.1 JSON Schema**：`GET /v1/openapi.json`
- **零外部依赖离线 API Explorer**：`GET /docs`
- **统一错误信封（兼容 `kpctl` / `kp-apiserver`）**：`{"code","message","hint","retryable"}`

### 1.1 系统与中央 IAM / 集群注册

| 方法与路径 | 权限 | 说明 |
| :--- | :--- | :--- |
| `GET /healthz` / `GET /readyz` | 公开 | 存活检查与 PostgreSQL/Store 就绪检查 |
| `GET /.well-known/jwks.json` | 公开 | 暴露 `Ed25519` 公钥 JWK 集合（供下游 `kp-apiserver` `--trusted-jwks-url` 校验） |
| `GET /v1/version` / `GET /v1/auth/methods` | 公开 | 服务版本、JWT `issuer`、认证方式元数据 |
| `POST /v1/auth/login` / `POST /v1/auth/logout` | 公开 / 已认证 | bcrypt 校验签发 12h 会话令牌（Cookie + Bearer `kp_sess_*`） |
| `GET /v1/whoami` | 已认证 | 返回当前调用主体、所属组与授权 `workspaces` |
| `GET\|POST /v1/users`、`GET\|PATCH\|DELETE /v1/users/{username}`、`POST ...:{enable,disable,resetPassword}` | `platform_admin` | 管理平台用户与工作空间成员权限列表（支持 `displayName`/`role`/`workspaces` 局部更新） |
| `GET\|POST /v1/keys`、`DELETE /v1/keys/{keyId}` | 已认证 | 签发与吊销长期程序化 API Key（`kp_sk_*`） |
| `GET\|POST /v1/clusters`、`GET\|DELETE /v1/clusters/{name}` | 读全员 / 写 `platform_admin` | 注册下游单集群 `kp-apiserver` 端点、区域与 CA 证书 |
| `GET /v1/overview` / `GET /v1/inventory` | 已认证 | 并行扇出多集群实时概览与 GPU/CPU 空闲库存汇总（支持 `?cluster=` / `X-Kubeport-Cluster` 与 `?resourcePool=` / `?pool=` 过滤） |
| `GET /v1/fleet/resourcepools` | 已认证 | 并行扇出多集群全量 `ResourcePool`（自动过滤租户可见性并附带 `cluster`/`region`，支持 `?cluster=` 与 `?workspace=` 过滤） |

### 1.2 工作空间钱包、定价与独立资源组订单

| 方法与路径 | 权限 | 说明 |
| :--- | :--- | :--- |
| `GET /v1/wallets` | 已认证（按授权空间过滤） | 汇总各工作空间钱包余额 |
| `GET /v1/workspaces/{workspace}/wallet` | 空间授权 | 查询工作空间主钱包或 `?owner=<user>` 成员子钱包（不存在自动初始化 CNY 零余额账户） |
| `POST /v1/workspaces/{workspace}/wallet:{credit,debit,set}` | `platform_admin` | 幂等（`Idempotency-Key` / `entryId`）充值、扣减或重置余额/限额/冻结状态；主钱包恢复 `> 0` 时自动写入解冻同步任务 |
| `POST /v1/workspaces/{workspace}/wallet:transfer` | 空间管理员 / `platform_admin` | 从工作空间主钱包原子划拨余额至成员子钱包 |
| `GET /v1/workspaces/{workspace}/wallet/transactions` | 空间授权 | 按倒序分页查询不可变审计流水（支持 `?owner=&limit=`） |
| `GET\|POST /v1/pricing`（支持 `?action=sync`）、`POST /v1/pricing:sync`、`GET\|DELETE /v1/pricing/{id}` | 读全员 / 写 `platform_admin` | 维护 `(metric, cluster, resourcePool, instanceType, billingMode)` 计费规则或抓取公开云行情一键同步 |
| `GET /v1/resourcePoolOrders`、`GET /v1/workspaces/{workspace}/resourcePoolOrders` | 空间授权 | 列出包节点资源组订单 |
| `POST /v1/workspaces/{workspace}/resourcePoolOrders:quote` | 空间授权 | 依据 GPU 实例规格 (`spec.gpu > 0`)、`"gpu-hour"` 定价与实时集群可售余量返回含 `sellableNodes` 和 `walletBalance` 的冻结报价 |
| `POST /v1/workspaces/{workspace}/resourcePoolOrders` | 空间授权 | 校验 GPU 规格与 `sellableNodes >= nodeCount`，在一个本地 ACID 事务内**扣减钱包 + 创建订单 + 写入 `outbox_events`** |
| `GET /v1/workspaces/{workspace}/resourcePoolOrders/{id}` | 空间授权 | 查询单笔 GPU 保底配额订单的实时收敛状态与周期 |
| `POST /v1/workspaces/{workspace}/resourcePoolOrders/{id}:renew` | 空间授权 | 续订延长 `addDays` 天数并更新 `expires_at` |
| `POST /v1/workspaces/{workspace}/resourcePoolOrders/{id}:cancel` | 空间授权 | 立即取消订单，按 `Order.RemainingWholeHours` 向下取整原路退款至原钱包并写入 `release_pool` Outbox 事件扣减逻辑配额 |
| `GET /v1/metering`、`GET /v1/workspaces/{workspace}/metering` | 空间授权 | 查询物理用量流水与已费率化账单汇总（`totalAmount`, `totals[]`, `byInstanceType[]`, `clusters[]`, `charges[]`, `records[]`） |
| `* /v1/*`（未匹配云侧路由时） | 已认证（含工作空间校验） | 多集群透传代理，附加 60s Ed25519 JWT 转发至目标单集群 `kp-apiserver` |

### 1.3 内置 AI Gateway 与 Token 级结算路由（详见 [`ai-gateway.md`](./ai-gateway.md)）

- `/ai/v1/{models,chat/completions,completions,embeddings,responses}`（及 `/api/ai/v1/*`）：OpenAI 兼容推理代理，使用 `kp_ai_*` 密钥与 2s 钱包偿付缓存。
- `/v1/ai/{models,usage,ext-authz,usage:ingest,billing:settle}` 及 `/v1/workspaces/{ws}/ai/{keys,usage}`：模型费率目录、密钥配额与亚分批量钱包结算控制面。

---

## 2. 网络异常与故障恢复：四大资金与状态一致性保障

面对单集群失联、网络超时、控制面重启或并发额度冲突等异常情况，`pkg/store` 与 `pkg/reconciler` 贯彻以下四重机制：

### 2.1 订单购买与交付：Transactional Outbox + 确定性幂等重投 + 失败自动退款

```mermaid
stateDiagram-v2
    [*] --> Provisioning: POST resourcePoolOrders (PG 同事务扣款 + 写 outbox)
    Provisioning --> Active: Outbox 完成 PATCH Workspace.spec.computeQuotas 且工作空间就绪
    Provisioning --> Failed: 遇永久 4xx 拒绝或不可恢复失败
    Active --> Cancelled: POST :cancel (按剩余整小时退款 + Outbox 扣减配额)
    Active --> Expired: ReconcileOrders 巡检到 expiresAt 已过 (+ Outbox 扣减配额)
    Failed --> [*]: 幂等退款 entry "fail-refund:{id}" + Outbox 配额回滚
```

1. **防断网双花或资金悬空**：用户点击购买时，`CreatePoolOrderWithDebit` 在同一个 PostgreSQL 事务中同时扣款、落订单和写 `outbox_events`。如果提交期间进程崩溃，扣款绝不会独立发生。
2. **网络闪断（5xx / 超时）不丢单、不重授配额**：`ReconcileOutbox` 读取集群 `Workspace` 并以固定 `Idempotency-Key`（例如 `provision:<orderID>`）提交 `POST /v1/apply` 更新 `spec.computeQuotas`。若出现 5xx 或连接超时，事件按指数退避（`2s, 4s, 8s...`）保留 `pending`，等待集群恢复后携同一幂等键重投。
3. **永久失败自动补偿退款**：当单集群接口对配额注入返回永久 4xx 拒绝、或订单进入终态异常时，`ReconcileOrders` 调用 `MarkPoolOrderFailedAndRefund`：在同事务内把订单改为 `Failed`、通过唯一退款键 `fail-refund:<orderID>` 将 `charged_amount` 全额原路退回原钱包，并投递 `release_pool` 回滚已增加的配额。

### 2.2 计量拉取与后付费计费：游标 + `(cluster, record_id, billed_quantity)` 增量防重

集群侧的弹性与抢占式物理 `UsageRecord` 在跨小时窗口推进过程中，其 `quantity` 字段可能从 `0.5` 单调递增至 `1.0`（开放窗口累积）。`IngestAndRateUsage` 采用增量账单契约：
- 仅对 `elastic` 与 `spot` 计费模式的记录执行后付费扣款（`subscription` 已在包节点订单预扣，`free` 免费）；
- 对比数据库已有记录的 `billed_quantity` 与最新拉取到的 `rec.Quantity`，仅对正增量 `delta = newQty - prevBilled` 计费；
- 构造唯一 `charge_key = <cluster>:<record_id>:<new_qty>` 与钱包幂等键 `usage:<charge_key>` 在同一事务内入账、更新 `raw_usage_records.billed_quantity` 并写 `billing_charges`——即便进程多次重复扫过同一个时间窗或拉取游标重置，同一物理增量也**绝对只扣费一次**。

### 2.3 余额归零欠费保盘冻结：期望状态持续对账

当某工作空间主钱包余额因后付费计量或管理员扣减降到 `<= 0`（或显式设为 `suspended=true`）时：
- 存储层在事务内为该工作空间在所有启用集群生成一条 `workspace_suspensions (suspended=true, synced=false)` 期望记录；
- `ReconcileSuspensions` 循环向各个单集群持续推送 `POST /v1/workspaces/{ws}:suspend`（仅清理计算 Pod 并将 Quota 置零，**保留 PVC 与系统盘数据**），直到返回 200 并标记 `synced=true`；当充值恢复 `balance > 0` 后，反向推送 `:unsuspend` 自动解冻。
