# KubePort Cloud (`kubeport-cloud`)

**KubePort Cloud**（Go Module：`github.com/scclabs/kubeport/kubeport-cloud`）是构建在单集群算力底座 [**KubePort (`..`)**](../README.md) 之上的**独立多集群商业化、统一 IAM 治理与 React Web 控制台子项目**。

> **架构分工一目了然**：
> - **单集群底座 (`../`)**：零外部数据库、32 个 CRD 的极简计算/存储/网关/物理计量执行引擎（`kp-apiserver` + 11 个自治 Operator），原生内嵌零构建诊断控制台（`/` & `/docs` Inspector）。
> - **多集群商业控制面 (`./`)**：独立部署、可连接任意数量的单集群 `kp-apiserver` 实例，统筹多集群聚合、统一账号/API Key 鉴权与 Ed25519 JWKS 身份委派、**工作空间内嵌钱包**、**独立包节点资源组订单**、公开云行情参考定价同步、增量去重计费扣款、欠费保盘冻结与完整 React 管理控制台。

## 核心能力

- **统一 IAM 与 Ed25519 JWKS 无密码/免配置委派鉴权**：集中维护用户、密码（bcrypt）、API Key（`kp_sk_*`）与会话令牌（`kp_sess_*`），通过 `GET /.well-known/jwks.json` 暴露公钥集，向下游单集群 `kp-apiserver` 发起请求时签发 60 秒短效 `EdDSA` JWT，下游开启 `--trusted-jwks-url` 即可无状态验签并以原调用方身份执行集群 RBAC 模拟。
- **多集群注册与智能反向代理**：注册多个 `ClusterRecord`（含独立 CA 证书配置），自动扇出聚合 `/v1/overview` 与 `/v1/inventory`，并通过 `X-Kubeport-Cluster` / `?cluster=` 透明转发全量单集群工作负载操作。
- **工作空间内嵌钱包与子钱包划拨（Wallet inside Workspace）**：每个 `Workspace` 拥有独立主钱包（主账户）及可选成员子钱包（`/v1/workspaces/{ws}/wallet*`），全部采用 `math/big.Rat` 精确十进制字符串算术与 PostgreSQL 事务防并发超卖，支持平台管理员充值/调账（`:credit`/`:debit`/`:set`）、工作空间管理者向成员划拨子预算（`:transfer`）及不可变审计流水（`/transactions`）。
- **独立资源组包节点采购（`ResourcePoolOrder`）**：向全员开放独立的物理资源组目录与按天包节点采购流程——实时报价（`:quote`）同步展示集群真实**空闲可售整机数 (`sellableNodes`)** 与钱包余额，下单后经 **Transactional Outbox** 向目标集群下发带 `spec.autoAllocate` 的 `ResourcePool`（`Dedicated` 或 `SharedDevBox`），库存不足或永久失败时自动幂等全额退款，退订（`:cancel`）按剩余整小时向下取整退回并释放整机节点。
- **物理计量增量拉取与实时行情定价（Metering Puller & Rater）**：游标分页拉取各集群无价格物理 `UsageRecord`，按 `(cluster, record_id, billed_quantity)` 增量幂等扣费；主钱包余额降为 `<= 0` 时异步驱动全关联集群 `Workspace:suspend` 保盘冻结计算 Pod，充值恢复后自动 `:unsuspend`。
- **Huma v2 + chi/v5 OpenAPI 3.1 引擎与内置 Web Console**：REST 路由统一由 Huma v2 生成标准 OpenAPI 3.1 契约（`/v1/openapi.json`）、离线零外部依赖的 `/docs` API 调试器及同域托管的 React 控制台（`web/`）。

## 目录结构

```
kubeport-cloud/
├── go.mod                        # 独立嵌套模块 github.com/scclabs/kubeport/kubeport-cloud (仅依赖 ../apis)
├── Makefile                      # fmt / vet / test / web / build 目标
├── cmd/kp-cloud/main.go          # 控制面进程入口（flags/env 配置、PGStore/MemoryStore、后台 Reconciler、静态控制台托管）
├── pkg/
│   ├── api/                      # chi/v5 + Huma v2 OpenAPI 3.1 REST 服务、JWKS 端点、多集群反向代理、离线 /docs
│   ├── auth/                     # 中央用户/API Key/会话存储、Ed25519 JWKS 签名器 (MintDelegatedToken)
│   ├── clusterclient/            # 对接单集群 kp-apiserver 的 HTTPS 客户端、JWT 注入、库存探测与 AutoAllocate 建池
│   ├── order/                    # 资源组包节点报价、续费与按剩余整小时退款算术
│   ├── pricing/                  # 定价规则精准匹配、公开云行情抓取（Azure / RunPod / SkyPilot + 自定义 Feed）
│   ├── reconciler/               # Outbox 投递退避、订单状态收敛/过期、欠费冻结同步与增量计量扣款循环
│   ├── store/                    # 持久化抽象接口：PostgreSQL pgx/v5 PGStore (001_init.sql) + 事务型 MemoryStore
│   └── wallet/                   # 基于 math/big.Rat 的定点货币运算、幂等入账与划拨算子
├── web/                          # React + TypeScript + Vite 管理控制台（多集群切换、工作空间内钱包、独立资源组采购）
└── docs/
    ├── architecture.md           # 多集群聚合、状态持久化边界与 JWKS 委派架构设计
    ├── api-and-reconciliation.md # OpenAPI 接口目录与故障恢复/资金防重防漏一致性模型
    └── product/                  # 并行智算云产品方案与可交互原型归档
```

## 快速开始

### 1. 构建与测试

```bash
# 运行全部 Go 单元测试与 API 端到端测试 + Web 控制台类型检查/单测/打包
make vet test build
```

### 2. 本地开发启动（内存模式 / PostgreSQL 模式）

```bash
# 使用内存存储快速本地联调（内置初始管理员账号与目标单集群地址）
./bin/kp-cloud \
  --listen-addr :8090 \
  --issuer http://127.0.0.1:8090 \
  --bootstrap-admin-user admin \
  --bootstrap-admin-password change-me \
  --bootstrap-cluster-name local \
  --bootstrap-cluster-url http://127.0.0.1:8080 \
  --console-dir ./web/dist

# 生产模式请传入 PostgreSQL DSN 与持久化 Ed25519 PKCS#8 私钥 PEM：
#   --database-url postgres://kubeport:secret@pg:5432/kubeport_cloud?sslmode=disable \
#   --signing-key /etc/kubeport-cloud/signing-ed25519.pem
```

对应的单集群 `kp-apiserver` 启动时只需信任该 `kp-cloud` 实例的 JWKS 地址即可完成零隧道、无静态密钥的跨集群认证委派：

```bash
./bin/kp-apiserver \
  --trusted-jwks-url http://127.0.0.1:8090/.well-known/jwks.json \
  --trusted-jwt-issuer http://127.0.0.1:8090
```

打开浏览器即可访问：
- `http://127.0.0.1:8090/` — **Web 管理控制台**（多集群切换、工作空间与钱包管理、资源组独立购买、AI 负载管理）
- `http://127.0.0.1:8090/docs` — **离线 OpenAPI 3.1 交互式文档**
- `http://127.0.0.1:8090/.well-known/jwks.json` — **Ed25519 验证公钥集**

## 延伸文档

- [多集群商业控制面架构设计 (`docs/architecture.md`)](./docs/architecture.md)
- [Huma OpenAPI 接口与故障自愈/计费一致性模型 (`docs/api-and-reconciliation.md`)](./docs/api-and-reconciliation.md)
- [子项目研发约束 (`AGENTS.md`)](./AGENTS.md)
- [并行智算云产品 PRD (`docs/product/paratera-ai-cloud-prd.md`)](./docs/product/paratera-ai-cloud-prd.md)
- [AI Gateway 与按 Token 计费结算设计 (`docs/ai-gateway.md`)](docs/ai-gateway.md)
