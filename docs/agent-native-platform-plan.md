# Agent 原生多集群 AI 训练平台演进与落地执行方案

> **适用范围**：`scclabs/kubeport`（单集群算力底座发行包）、`scclabs/kubeport-cloud`（多集群商业控制面）及关联 Operator 子项目（`workspace`、`metering`、`training`、`devbox`、`fileserver`、`voltrash`、`inference`、`datadock`、`modeldock`、`imgbuild`、`sshgw`、`observability`）。
>
> **核心定位**：**薄中心（管钱、管权、管配额、管入口）+ 强集群（管算、管护栏、管自治）+ 多模态直连（Agent 用 `kubectl` + `kubectl-*` + Skill 为主路径，人类按需跳链单集群轻量 UI / Grafana）**。

---

## 1. 背景与核心架构决策（ADR）

### 1.1 问题背景

随着 Coding / Ops Agent（Claude Code、Codex、Cursor、Pi 等）的普及，AI 训练平台的核心用户越来越多地直接通过 Agent 编排训练任务、排障与管理数据，而非在传统 Web 控制台中逐页点选表单。

如果继续沿用传统“中心聚合重型控制台”模式，会面临三重结构性负担：

1. **高昂的翻译与前端维护税**：12 个 Operator 子项目持续演进，中心网关和 React 控制台不得不持续同步几十个 CRD 的表单、校验与代理转发逻辑。
2. **中心单点与体验割裂**：高频 CRUD、日志流、Watch 全部绕行中心代理，既放大延迟与故障面，又与 Agent 原生擅长的 `kubectl` / YAML / GitOps 工作流背道而驰。
3. **安全爆炸半径过大**：中心直连所有集群 `kube-apiserver` 意味着中心数据库必须保存各集群高权限凭据，且缺乏面向“失控 Agent”的独立防护体系。

### 1.2 已拍板的 5 项架构决策

| 编号 | 决策主题 | 最终方案 | 核心收益 |
| :--- | :--- | :--- | :--- |
| **ADR-1** | **仓库边界** | **`kubeport` 与 `kubeport-cloud` 继续分仓独立维护**，彻底解耦 `go.mod` 直接依赖 | 守住 `kubeport` 零数据库/零业务逻辑红线；底座可独立开源/标准交付，商业控制面高频独立演进 |
| **ADR-2** | **中心瘦身** | **`kubeport-cloud` 下线所有工作负载代理与重型资源表单**，仅保留 IAM、钱包账本、GPU 保底配额订单、计费账单、AI Gateway（Token 计费）、集群目录与接入引导 | 砍掉 60%+ 低 ROI 前端与胶水代码；上游 CRD 演进不再拖累中心发版 |
| **ADR-3** | **中心 ↔ 集群通信** | **集群侧部署 `kp-cloud-agent` 反向连接 `kubeport-cloud`**，遵循 `workspace` Tier-1 契约并内置防空列表误杀熔断，仅同步低频商业期望态与库存观测态，**绝不代理用户高频流量**；多副本中心经 PostgreSQL `LISTEN/NOTIFY` 协同 | 中心零高权限密钥留存；穿透 NAT/私有 VPC/异地 IDC；Pull Reconcile 消除状态漂移且支持中心多副本 HA |
| **ADR-4** | **CLI 与 Agent 形态** | **先补齐替代能力（`kubectl-ffs` External Auth、空间级槽位/存储类投影、审计注解、排障 Runbook），再移除 `kpctl`（含 STDIO MCP）**，全面收敛至原生 `kubectl` + 租户精选 `kubectl-*` 插件 + 随 CRD 契约生成的官方 **Agent Skill** | 平滑过渡零断档；消灭第二套客户端与独立鉴权配置；统一复用 `KUBECONFIG`；Agent 零常驻 MCP 负担 |
| **ADR-5** | **集群 API 暴露与防护** | **绝不裸露 `kube-apiserver:6443`**；凭据默认走 **Tier-2 SA `TokenRequest` + 轻量 `exec` 自动续期插件**（有现成企业 OIDC IdP 时可选对接，不在中心手写完整 OIDC Server）；按场景分层采用 DevBox 受控内网、VPN 或集群边缘 L7 安全代理，叠加 **边缘预鉴权 + HTTP/2 与身份限流 + K8s APF 洗牌分片 + 对象配额** | 阻断公网扫描与爆破；集群控制面零出网/启动参数改造；单个失控 Agent 被严格隔离，不波及其他租户与集群核心组件 |

---

## 2. 目标总体架构

```mermaid
flowchart TB
  subgraph Users["接入层 · 用户与 AI Agent"]
    direction LR
    AGENT["AI Agent / 终端研发<br/>kubectl + kubectl-{training,devbox,ffs,voltrash}<br/>+ 轻量 exec 续期插件 + 官方 Agent Skill"]
    HUMAN["团队负责人 / 算法工程师<br/>浏览器访问中心门户 / 跳链集群 UI"]
  end

  subgraph Cloud["kubeport-cloud（独立仓 · 薄中心商业控制面 · PostgreSQL HA）"]
    direction TB
    PORTAL["精简 React 门户（6 核心视图）<br/>总览入口 · 钱包/配额订单 · 计费账单 · AI Gateway · 集群 · IAM"]
    CLOUDAPI["kp-cloud REST / 凭据换发 / PG LISTEN-NOTIFY<br/>workspaces & members · 钱包账本 · 订单 · 计费汇总<br/>Agent 同步协议 · /v1/metering/ingest · /.well-known/jwks.json"]
    PORTAL --> CLOUDAPI
  end

  subgraph Cluster["目标计算集群（每集群自治 · 无中心流量瓶颈）"]
    direction TB
    subgraph Edge["集群边缘安全层（公网必选 · 内网/DevBox 推荐复用限流）"]
      PROXY["边缘 L7 安全代理（Envoy / APISIX）<br/>443 统一入口 · mTLS / 集群 SA + 企业 OIDC JWKS 预验签<br/>IP 惩罚 · sub/workspace 两级限流 · HTTP/2 流控 · 完整发现白名单"]
    end

    subgraph Control["集群控制面与同步代理"]
      SYNCAGENT["kp-cloud-agent（来自 kubeport-cloud 仓）<br/>复用 workspace Tier-1 RBAC/VAP · 防误杀熔断<br/>对齐 Workspace/reserved.quotas/冻结/RBAC · 上报库存与订单回执"]
      KUBEAPI["kube-apiserver（APF ByUser + Shuffle Sharding）<br/>created-by 审计注入 · AuditPolicy · 对象数配额"]
      KPUI["可选单集群 kp-apiserver + 内嵌 Web UI<br/>OIDC PKCE / 校验 role+aud 跳链 · Harbor 凭证 · Grafana"]
    end

    subgraph Ops["kubeport 伞状 Chart（12 个自治 Operator）"]
      L1["L1: workspace（直连 RBAC 聚合）· metering（5m-15m 窗口）· observability"]
      L2["L2: training · devbox · inference"]
      L3["L3: sshgw · fileserver（External Auth）· voltrash"]
      L4["L4: imgbuild · modeldock · datadock"]
    end

    PROXY -->|"验签限流后透传"| KUBEAPI
    SYNCAGENT -->|"In-Cluster Reconcile / TokenRequest"| KUBEAPI
    KPUI -.->|"按需诊断/可视化/Harbor"| KUBEAPI
    KUBEAPI --> Ops
  end

  HUMAN -->|"账单 / 配额 / 凭据 / 跳链"| PORTAL
  HUMAN -.->|"OIDC PKCE 或校验 role+aud 跳链"| KPUI
  AGENT -->|"高频执行面：直连目标集群（不绕中心）"| PROXY
  AGENT -.->|"或经 sshgw 进 DevBox（受控网络策略经限流代理）"| Ops
  SYNCAGENT -->|"1. 低频反向连接：拉期望态 / 上报库存与回执"| CLOUDAPI
  L1 -->|"2. metering Webhook Sink（secretRef HMAC 签名推送）"| CLOUDAPI
```

---

## 3. 仓库职责与边界矩阵

改造完成后，各方职责严格锁定，严禁越界：

| 归属 | 保留 / 新增职责 | 明确移除 / 禁止事项 |
| :--- | :--- | :--- |
| **`kubeport` 仓库** | • `charts/kubeport`：12 个 Operator 伞状 Chart + **APF 限流模板**（注意：`templates/tenant-rbac*.yaml` 仅服务 `kp-apiserver` Impersonation，保持与 `contracts/policy.go` 1:1 镜像，**不混用作直连 RBAC**）<br>• `contracts/`：35 个 CRD 契约锁 + 示例 + **升级版 Agent 友好度门禁测试**（printerColumns / 嵌套必填说明 / Skill YAML 校验）<br>• `skills/kubeport/`：随 `contracts/` 同步生成的官方 **Agent Skill 包**（含标准排障 Runbook）<br>• `kp-apiserver` + 内嵌轻量 Web UI（可选开启）：补齐 `jwt.go` `role`/`aud` fail-closed 校验、`workspace.go` `Hold` 只读排障支持、Harbor 推送凭证入口与单点跳链 | • **M0 冻结 `kpctl`，待替代能力就绪后（M2）正式移除 `cmd/kpctl/`、`cli/`、`docs/cli-mcp.md`**，同步清理 `test/boundary`、`AGENTS.md` 及文档<br>• 严禁引入数据库、计费、钱包、多集群同步逻辑（坚守 `AGENTS.md` 红线） |
| **`kubeport-cloud` 仓库** | • `cmd/kp-cloud`：统一 IAM、`workspaces` 与 `workspace_members` 主数据、钱包/子钱包、GPU 保底配额订单（含防超卖预占）、`POST /v1/metering/ingest`（免双重计费）、统一分级熔断（覆盖算力与 **保留的 `AIGateway` Token 计费**）、接入引导与凭据/跳链签发<br>• **`cmd/kp-cloud-agent`**：集群侧反向同步代理及其独立 Helm Chart（遵循 `workspace` Tier-1 契约，含防空列表误杀熔断与订单回执）<br>• 轻量 `kubeconfig` **`exec` 凭据插件**（自动刷新短效 SA Token）<br>• 精简 React 门户（**6 个核心视图**：Overview、Workspace、Metering、Clusters、Users、AIGateway） | • **移除 `pkg/api/proxy.go`、`pkg/api/crd_sanitize.go`** 及工作负载透传<br>• **移除 `web/src/resources/` 重型表单**、`Resources.tsx`、`ImageCenter.tsx`、`terminal.tsx`<br>• 移除 `go.mod` 对旧 `github.com/scclabs/kubeport/apis` 的强依赖<br>• **不在 `kubeport-cloud` 内从零自研完整 OAuth2/OIDC 授权码服务器** |
| **上游 Operator 子项目** | • **`workspace`**：<br>  1. 收紧 `workspace-external-runner`（**移除裸 `pods` 写权限**）、收紧 `workspace-admin`（**禁止读系统 `secrets`**）、更新 `integration-roles.yaml` 对齐新版 `inference.scclabs.dev`、`workspace-catalog-viewer` 按需扩展 OIDC 组并移除原始 `storageclasses`；<br>  2. 扩展 `Workspace.spec.quota.maxObjects`（或与 Agent 独立 `ResourceQuota` 约定命名隔离），并在 Mutating Webhook（或原生 `MutatingAdmissionPolicy`）自动注入并锁定 `kubeport.scclabs.dev/created-by`；<br>  3. 基于 `ResourcePool.status.freeGPUBuckets`，节流投影“当前空间可见池可用槽位 + 允许存储类”至**命名空间级**摘要（`Workspace.status` 或命名空间只读 ConfigMap `workspace-catalog`）<br>• **其余 9 算子**（`datadock`/`imgbuild`/`voltrash`/`fileserver`/`modeldock`/`sshgw`/`metering`/`inference`/`observability`）：统一补齐 `workspace.scclabs.dev/aggregate-to-{external-runner,admin,view,catalog-viewer}` 聚合标签<br>• **`fileserver` + `kubectl-ffs`**：全面迁移至 **External Auth**（校验 Bearer/STS Token），彻底去除对系统 `ConfigMap` 与租户 `Secret` 的读写依赖<br>• **`training` / `devbox` / `voltrash`**：补齐 Kueue `Workload` + `Events` + `previous logs` 诊断、统一 `-o json` 输出与退出码，通过私有 Krew Index / Homebrew Tap 分发 | • 租户侧 `kubectl-*` 插件严禁读取平台系统命名空间 ConfigMap、租户命名空间 Secret 或 Node<br>• 严禁将全局实时槽位高频写入集群级 `InstanceType.status`（防跨租户隔离池泄漏与 etcd 写放大） |

---

## 4. 核心协议与接口契约设计

### 4.1 `kp-cloud-agent` ↔ `kubeport-cloud` 控制面同步协议

#### 认证、连接与中心多副本（HA）协同
- 管理员在 `kubeport-cloud` 注册集群时，系统生成唯一的 `(clusterId, clusterToken)`（中心仅存 `sha256(clusterToken)`，支持双 Token 平滑轮换）。
- `kp-cloud-agent` 以 `Authorization: Bearer <clusterToken>` 主动出向 HTTPS 连向 `kubeport-cloud`：
  - **基线同步**：每 `15s` 拉取一次期望态（携带 `If-None-Match: <desiredRevision>`，无变更返回 `304 Not Modified`）；
  - **实时唤醒与命令通道**：维持一条轻量双向长连接（SSE + POST 回执，或 gRPC Stream）；
  - **多副本 `kubeport-cloud` 路由（零新增中间件）**：利用中心现有 PostgreSQL 的 **`LISTEN/NOTIFY` + `agent_commands` 短时任务表**：当用户请求落在副本 A 而目标集群 Agent 连在副本 B 时，副本 A 写入命令并 `NOTIFY cluster_events:<clusterId>`，持有长连接的副本 B 立即下发给 Agent 并将结果写回供副本 A 返回，原生支持中心多副本 HA。

#### 接口 1：拉取期望态 `GET /v1/agent/clusters/{clusterId}/desired-state`

> 所有字段与 `contracts/crds/workspace/workspaces.workspace.scclabs.dev.yaml` 真实 CRD 保持严格一致。

```json
{
  "revision": 42,
  "generatedAt": "2026-04-18T08:00:00Z",
  "edgePolicy": {
    "allowedCidrs": ["203.0.113.0/24"],
    "revokedSubjects": ["u-disabled-01"]
  },
  "workspaces": [
    {
      "name": "acme-train",
      "displayName": "Acme Training",
      "resourcePools": ["h800-pool-a"],
      "storagePools": ["ceph-rwx", "nvme-rwo"],
      "compute": {
        "reserved": {
          "enabled": true,
          "quotas": [
            { "gpuModel": "h800", "rdma": true, "gpus": 16, "lendingLimitGPUs": 0 }
          ]
        },
        "ondemand": {
          "enabled": true,
          "borrowLimitByFamily": { "h800-rdma": 8 }
        },
        "spot": {
          "enabled": true,
          "borrowLimitByFamily": { "h800-rdma": 16 }
        }
      },
      "quota": {
        "maxStorage": "2000Gi",
        "maxObjects": {
          "count/traintasks.training.scclabs.dev": 100,
          "count/devboxes.devbox.scclabs.dev": 20,
          "count/persistentvolumeclaims": 50,
          "count/configmaps": 200
        }
      },
      "suspend": false,
      "suspendPolicy": "Hold",
      "members": [
        { "subject": "alice@example.com", "role": "admin", "tokenGeneration": 2 },
        { "subject": "bob@example.com", "role": "runner", "tokenGeneration": 1 },
        { "subject": "carol@example.com", "role": "view", "tokenGeneration": 1 }
      ]
    }
  ]
}
```

**订单 → `reserved.quotas` 换算与防超卖规则**：
- `kubeport-cloud` 的 `pool_orders` 按 `(instanceType, nodeCount)` 记账。下发 `desired-state` 前，中心结合 `cluster_inventory` 中对应 `InstanceType` 的 `(gpu, gpuModel, rdma)` 元数据，按 **`(gpuModel, rdma)` 二元组** 聚合同一 Workspace 所有 `Active` / `Provisioning` 订单：`gpus = sum(order.nodeCount * it.gpu)`；`lendingLimitGPUs` 取自 Workspace 商业策略（默认 `0` 表示独占）。
- 下单扣款时，中心在 DB 事务内基于 `cluster_inventory` 做**乐观容量预占**，防止并发超卖；若集群最终上报容量不足（`quotaError`），自动触发退款。

**Agent 本地 Reconcile 与安全护栏规则**：
1. **纳管归属隔离**：仅对带标签 `kubeport-cloud.scclabs.dev/managed=true` 的 `Workspace` 及其下属资源执行对齐，绝不干扰集群内管理员手工创建的本地 Workspace。
2. **严格对齐真实 CRD 字段**：幂等写入 `Workspace.spec.compute.reserved.quotas[]`、`spec.compute.ondemand`、`spec.compute.spot`、`spec.resourcePools`、`spec.storagePools`、`spec.suspend`、`spec.suspendPolicy`（`Hold` / `HoldAndDrain`）。
3. **`ResourceQuota` 无冲突所有权**：优先通过扩展后的 `Workspace.spec.quota.maxObjects` 交由 `workspace` Operator 统一投影；过渡期若由 Agent 写入，必须使用独立名称 **`kp-cloud-object-caps`** 且仅写 `count/*` 键，绝不触碰 `workspace` Operator 管理的主 `ResourceQuota`。
4. **复用 `workspace/pkg/access` 契约与冻结语义**：成员 `RoleBinding` 与 Tier-2 `ServiceAccount` 严格遵循 `workspace/pkg/access` 的命名、标签、分片及 `workspace.scclabs.dev/access-frozen` 冻结约定，并受 `workspace-platform-roles.yaml` 的防越权 VAP 约束；当成员 `tokenGeneration` 递增或被移除时，原地轮换/删除 `workspace-accounts` 中的 SA，旧 Token 秒级失效。
5. **防空列表/异常回滚误杀（Blast-Radius Circuit Breaker）**：
   - **单调 `revision` 校验**：拒绝执行 `revision < lastAppliedRevision` 的旧快照；
   - **永不自动删除 `Workspace` CR**：中心取消/下线空间仅下发 `suspend: true`，真正删除需人工二次操作；
   - **批量撤销熔断**：若单次同步导致待撤销成员或冻结空间比例超过阈值（如 `> 20%` 且数量 `> 5`），Agent 拒绝执行破坏性变更、保持现状并向中心与 Prometheus 上报高优告警，待人工解除。

#### 接口 2：上报集群观测态与订单回执 `POST /v1/agent/clusters/{clusterId}/report`

```json
{
  "agentVersion": "v0.1.0",
  "reportedAt": "2026-04-18T08:00:15Z",
  "appliedRevision": 42,
  "resourcePools": [
    { "name": "h800-pool-a", "gpuModel": "h800", "rdma": true, "totalGPUs": 64, "sellableGPUs": 32, "freeGPUs": 24 }
  ],
  "instanceTypes": [
    { "name": "gpu.h800.8x", "gpuModel": "h800", "gpu": 8, "rdma": true, "startableSlots": 3 }
  ],
  "workspaces": [
    {
      "name": "acme-train",
      "phase": "Running",
      "observedGeneration": 17,
      "suspended": false,
      "synced": true,
      "appliedReservedQuotas": [
        { "gpuModel": "h800", "rdma": true, "gpus": 16 }
      ],
      "activeRequestedGPUs": { "h800-rdma": 8 },
      "quotaError": ""
    }
  ]
}
```

- `observedGeneration`、`appliedReservedQuotas` 与 `quotaError` 直接驱动中心 `ReconcileOrders` 完成 `Provisioning → Active` 收敛或在容量不足/校验失败时自动退款；
- `activeRequestedGPUs` 供中心在计量窗口未封窗前做**在途消费估算与软预算警戒**。

#### 租户即时凭据签发方案（首选模式 B，按需对接企业 OIDC）

| 模式 | 适用集群 | 工作流与安全特性 | 定位 |
| :--- | :--- | :--- | :--- |
| **模式 B：Agent `TokenRequest` + 轻量 `exec` 续期插件（默认首选）** | **所有集群**（含托管 K8s、控制面禁出公网的私有 IDC 集群） | 1. 用户配置一次极简 `kubeconfig`（`exec` 调用轻量 `kp-auth` 插件或中心短链），不落盘长效 Token；<br>2. 插件以用户中心凭据调用 `POST /v1/workspaces/{ws}/kubeconfig-token` → 中心经 Agent 通道执行本地 `TokenRequest` 签发 **1h~4h 短期绑定 SA JWT** 并缓存自动续期；<br>3. 支持按需导出 12h~24h 静态短期 `kubeconfig` 给 CI/临时环境 | **集群控制面零侵入、零出网要求、复用 `workspace` 原生 Tier-2 SA 吊销机制、无感自动续期** |
| **模式 A：对接企业已有 OIDC IdP（可选）** | 已有现成企业 IdP（Dex / Keycloak / Okta）且集群控制面可访问 IdP JWKS | 集群 `kube-apiserver` 通过 `AuthenticationConfiguration` 信任企业 IdP（要求 **RS256/ES256** 签发与集群专属 **`aud: k8s:<clusterId>`** 防跨集群重放）；`kp-cloud-agent` 仅同步 `RoleBinding`（冻结复用 `access-frozen`）；同步将 OIDC 租户组加入 `workspace-catalog-viewer` 与 APF `FlowSchema` | 零跨集群 `TokenRequest` RPC；**绝不在 `kubeport-cloud` 内手写完整 OAuth2/OIDC 授权码服务器** |

---

### 4.2 计量 Push 与预算分级熔断协议

#### 集群侧配置（对齐 `ResourceMeter` 真实 CRD）
每个商业集群的 `ResourceMeter` 必须配置**短窗口（`5m` 或 `15m`，避免默认 `1h` 封窗延迟导致大卡超额消费）**、显式维度提取（区分 `reserved` / `ondemand` / `spot` 防止双重计费）以及真实 `secretRef` 签名配置：

```yaml
spec:
  windowDuration: 5m                     # 商业集群推荐 5m 或 15m，替代默认 1h
  dimensions:
    - name: billing_mode                 # 提取队列名以区分 reserved / ondemand / spot
      source: podLabel
      key: kueue.x-k8s.io/queue-name
    - name: instance_type
      source: podAnnotation
      key: workspace.scclabs.dev/instance-type
    - name: resource_pool
      source: nodeLabel
      key: workspace.scclabs.dev/resource-pool
  export:
    sinks:
      - name: kubeport-cloud-billing
        webhook:
          url: https://cloud.example.com/v1/metering/ingest
          format: json
          headers:
            X-Cluster-ID: hz-gpu-01      # 非敏感静态头（CEL 禁止放鉴权头）
          secretRef:
            name: kp-cloud-metering-auth # 必须位于 metering controller 命名空间且带标签 metering.scclabs.dev/export-secret=true
                                         # Secret 包含 bearerToken 和/或 hmacSecret（自动附加 X-Metering-Timestamp 与 X-Metering-Signature）
```

#### 中心侧接收、防双重计费与统一分级熔断（`POST /v1/metering/ingest`）
1. **防重放验签**：校验 `X-Cluster-ID`、集群对应的 `Authorization: Bearer` 与 `X-Metering-Timestamp`（时间窗 ±5m）+ `X-Metering-Signature`（`sha256=hex(HMAC-SHA256(hmacSecret, "<ts>.<raw-body>"))`）。
2. **无损积分拆解与防双重计费**：
   - 将 `ExportRecord.usage`（`cpuMilliCoreSeconds`、`memoryByteSeconds`、`storageByteSeconds`、`extendedSeconds["nvidia.com/gpu"]` 等整型资源秒）使用 `math/big.Rat` 精确换算为计费单位（Core-Hours / GiB-Hours / GPU-Hours），按 `RecordIdentity(rec) + metric` 幂等落库 `raw_usage_records` 并匹配 `pricing.Rule`；
   - **防双重计费硬规则**：当 `dimensions.billing_mode == "reserved"` 时，GPU 算力用量**仅做统计归档、豁免按量扣费**（该部分算力已通过预付 `pool_orders` 扣款）；仅对 `ondemand`、`spot` 及存储等按量资源执行钱包扣费。
3. **统一预算分级熔断状态机（算力计量 + `AIGateway` Token 结算 + 在途预估统一收敛）**：
   - **余额 > 软阈值**：`suspend: false`（正常）。
   - **0 < 余额 <= 软阈值**（或 `余额 - 在途预估消费 <= 软阈值`）：保持运行，触发告警通知。
   - **余额 <= 0（进入宽限期，如 2 小时）**：下发 `suspend: true` + `suspendPolicy: Hold`——**立即阻断提交新任务，但保护正在保存 Checkpoint 的训练任务不中断**；同时 AI Gateway 停止该空间按量 API 调用。
   - **余额 <= 0 且超过宽限期（或低于硬欠费阈值）**：升级为 `suspend: true` + `suspendPolicy: HoldAndDrain`——**回收全部计算 Pod，保留 PVC 持久化数据**。
   - **充值后余额 > 0**：自动恢复 `suspend: false`，Agent 秒级解冻队列。

---

### 4.3 中心 → 单集群轻量 Web UI 无感跳链协议

针对单集群 `kp-apiserver` 内嵌 UI，按两种场景采用不同落地方式，并补齐现有代码中的权限与会话缺口：

1. **方案 1（有企业 OIDC IdP 时首选）**：直接复用 `kubeport` [web/src/oidc.ts](file:///Users/wutz/.t3/worktrees/kubeport/t3-8211cb02-84c8a45f68462f2f/web/src/oidc.ts) 已实现的标准 **OIDC Authorization Code + PKCE** 流程（含 `refresh_token` 续期）。中心门户只需跳转 `https://<cluster-console-url>/#/?workspace=<ws>`，单集群 UI 自动静默完成 OIDC 授权，彻底避免 URL 携带裸 Token 及短期掉线问题。
2. **方案 2（无外部 IdP 时的短效 Ed25519 JWT 跳链）**：必须同步落地以下 **4 项强制安全与体验修补**：
   - **修补 `apiserver/auth/jwt.go` 权限映射（P0 安全修补）**：`trustedClaims` 新增 `role` 字段，解析并 fail-closed 校验合法角色（`workspace-admin` / `workspace-member` / `workspace-viewer`），**禁止因 `role` 留空而退化为 `EffectiveRole()` 默认的 `workspace-member` 导致只读用户提权**；强制校验集群专属 **`aud: kp-console:<clusterId>`**（防 A 集群跳链 Token 跨集群重放至 B 集群）。
   - **对齐 `kubeport-cloud/pkg/auth/jwks.go`**：签发标准 `namespaces: ["<ws>"]`（替换旧 `workspaces`）、`role` 与 `aud`；跳链 Token TTL 设为 **`30m~1h`**（避免 60s~5m 导致看日志中途频繁 401）。
   - **前端临时会话隔离**：浏览器跳转至 `https://<cluster-console-url>/#/auth/callback?token=<jwt>&namespace=<ws>`（Token 位于 Hash Fragment，不入服务端访问日志与 Referer）；单集群 UI（`web/src/auth.ts`）将其存入独立 `sessionStorage` 临时槽（不污染用户原有的 `localStorage` 账号）、立刻 `history.replaceState` 擦除 URL Token，并在临近过期时展示“一键回中心续签”引导。
   - **修补 `apiserver/auth/workspace.go` `Hold` 状态行为**：当 `Workspace.spec.suspend == true` 且 `suspendPolicy == Hold` 时，**放行只读请求（查看运行中训练任务状态与日志）、仅阻断写操作与 `:exec`**，使轻量 UI 与直连 `kubectl` 体验保持一致。

---

## 5. `kube-apiserver` 安全暴露与防 Agent 打爆落地方案

### 5.1 三档网络接入模式（按安全等级优先选用）

1. **一档（默认推荐 · 零公网暴露）：DevBox 内置受限 `kubectl`**
   - 用户通过 `sshgw`（公钥鉴权 + CIDR ACL）SSH 进入 `DevBox`，在 DevBox 内运行 Agent 与 `kubectl`，公网不暴露 `kube-apiserver`。
   - **必配前提**：由于 `Workspace.spec.network.allowKubeAPIServer` 默认为 `false`，启用该模式时需显式放通 DevBox 所在空间的网络策略；**推荐只放通 DevBox 到集群内边缘限流代理 Service**（而非裸连 `kube-apiserver:6443`），确保 DevBox 内失控 Agent 同样经过按人 QPS 与流控保护。
   - **凭据防落盘**：严禁将个人长效 `kubeconfig` 明文留在团队共享 PVC 上；通过 `/tmp`（tmpfs）写入短效凭据或使用轻量 `exec` 插件按需刷新。
2. **二档（内部/企业客户 · 零公网暴露）：内网 / 零信任 VPN**
   - `kube-apiserver` 仅绑定私有内网 VIP，用户本机经公司专线 / WireGuard / Tailscale 连向集群内边缘限流代理。
3. **三档（外部公网客户 · 必须跨公网直连）：每集群独立边缘 L7 安全代理**
   - 封死公网 `6443` 端口；每集群独立部署无状态 **Envoy（或 APISIX）** 监听 `443` + 集群独立域名，实施第 1~3 层纵深防护。

### 5.2 第 1 层：集群边缘 L7 安全代理规范（防公开爆破 + 按人限流）

| 防护项 | 强制配置策略 | 防护目标 |
| :--- | :--- | :--- |
| **TLS 与双源 JWKS 预鉴权** | 开启 **mTLS 客户端证书校验**，或启用 Envoy `jwt_authn` 本地验签：**模式 B 必须信任目标集群自身 `kube-apiserver` 公钥（`https://kubernetes.default.svc/openid/v1/jwks`），模式 A 信任企业 OIDC JWKS**；后端 `kube-apiserver` 强制 `--anonymous-auth=false` | 避免误杀 SA Token，同时让无效/未授权流量在边缘毫秒级断开，零消耗触达 `kube-apiserver` |
| **防扫描与暴力破解** | 禁止匿名访问 `/version`、`/livez`、`/openapi/*`；单源 IP 触发 `401`/`403` 超过 `5 req/min` 限流，连续 10 次失败自动封禁 15 分钟 | 彻底阻断公网扫描器、凭据穷举与指纹探测 |
| **两级身份令牌桶限流** | 按身份 `sub`（单用户/Agent）：`10 QPS, burst 25`；按 `workspace` 汇总：`30 QPS, burst 60`；超限返回标准 `429 Too Many Requests` + `Retry-After` | 压制失控 Agent 的死循环轮询，`kubectl` 原生识别 `429` 自动退避 |
| **HTTP/2 并发流与长连接上限** | 针对 `kubectl` 默认 HTTP/2 多路复用，显式配置 **`max_concurrent_streams <= 16`** 且 L7 按 `sub` 限制同时活跃的 `watch=true` / `logs?follow=true` / `exec` 流 `<= 8`；兼容 `Upgrade: websocket` 与 `SPDY/3.1`；单请求体 `<= 2 MiB` | 防止单 TCP 连接上开上百条 `watch` 绕过 L4 限流，同时兼容 `kubectl exec` 协议升级 |
| **完整 `kubectl` 边缘路径白名单** | 放行：<br>1. 发现与 Schema：`/api`、`/api/v1`、`/apis`、`/apis/*/*`、`/openapi/v3*`；<br>2. 权限自检：`POST /apis/authorization.k8s.io/v1/selfsubject(access\|rules)reviews`；<br>3. 集群只读目录：`instancetypes`、`devboxtemplates`、`clusterdatasets`、`clustermodels`、`clusterinferenceflavors`、`priorityclasses`；<br>4. 本空间资源：`/api/v1/namespaces/{ws}/*`、`/apis/*.scclabs.dev/v1alpha1/namespaces/{ws}/*` 及排障只读组（`kueue.x-k8s.io`、`batch/v1`、`jobset.x-k8s.io`、`events.k8s.io`）。<br>**边缘硬拦截 `403`**：`/nodes`、`/secrets`、`/apis/rbac.authorization.k8s.io`、`/apis/admissionregistration.k8s.io` 及跨命名空间路径 | 既保障 `kubectl explain`、`auth can-i`、`get instancetypes` 与 `kubectl-training` 正常工作，又在边缘截断所有敏感路径 |
| **异常熔断与审计** | 按 `(workspace, sub)` 暴露 Prometheus `429`/`403` 速率指标；连续 2 分钟撞满 `429` 或高频 `403` 探测触发告警与自动临时拉黑 `sub` | 失控 Agent 可观测、可自动止血 |

### 5.3 第 2 层：集群内 K8s 原生 APF（洗牌分片硬隔离）

在 `charts/kubeport/templates/` 新增默认开启的 APF 模板（`apf.yaml`），将平台核心组件（默认 `workload-high` 优先级 4000）与租户流量（优先级 5000，高于默认 `service-accounts` 9000）硬隔离：

```yaml
apiVersion: flowcontrol.apiserver.k8s.io/v1
kind: PriorityLevelConfiguration
metadata:
  name: kubeport-tenants
spec:
  type: Limited
  limited:
    nominalConcurrencyShares: 20
    limitResponse:
      type: Queue
      queuing:
        queues: 64                # 租户隔离队列池
        handSize: 4               # Shuffle Sharding：单用户最多占 4 个队列
        queueLengthLimit: 20
---
apiVersion: flowcontrol.apiserver.k8s.io/v1
kind: FlowSchema
metadata:
  name: kubeport-tenants
spec:
  priorityLevelConfiguration:
    name: kubeport-tenants
  matchingPrecedence: 5000        # 位于平台组件(<=4000)之下、默认 service-accounts(9000)之上
  distinguisherMethod:
    type: ByUser                  # 按单用户维度隔离
  rules:
    - subjects:
        - kind: Group
          group:
            name: system:serviceaccounts:workspace-accounts
        # 开启模式 A（企业 OIDC）时通过 Helm values 追加 OIDC 租户组（需与 --oidc-groups-prefix 一致）
      resourceRules:
        - verbs: ["*"]
          apiGroups: ["*"]
          resources: ["*"]
          namespaces: ["*"]
      nonResourceRules:
        - verbs: ["*"]
          nonResourceURLs: ["*"]
```

### 5.4 第 3 层：最小权限直连 RBAC、审计归因、etcd 防膨胀与控制面分离

1. **租户直连 RBAC 铁律（落实在 `workspace` 与各算子子项目，不改 `kubeport` Impersonation RBAC）**：
   - 允许本 Namespace 全部白名单 `*.scclabs.dev` CRD 与 `persistentvolumeclaims` 读写（通过统一聚合标签 `workspace.scclabs.dev/aggregate-to-external-runner: "true"`）；
   - 允许本 Namespace `pods`、`pods/log`、`events`、`jobs`、`jobsets`、`kueue` `localqueues`/`workloads` **严格只读（`get`/`list`/`watch`）**；
   - **绝对禁止**：`create`/`patch`/`delete` 裸 `Pod`（**必须从 `workspace-external-runner` 中删除 `pods` 写动词**）、读取命名空间内系统 `Secret`（**必须收紧 `workspace-admin` 对 `secrets` 的读权限，因 VAP 无法拦截 `GET`/`LIST`**）、列举 `Nodes` 与集群级管理资源。
2. **补齐直连路径审计归因（对齐 `AGENTS.md` 红线 6）**：
   - 改为 `kubectl` 直连 `kube-apiserver` 后，原先由 `kp-apiserver` 在 `POST` 注入的 `kubeport.scclabs.dev/created-by` 注解会缺失。通过 `workspace` 现有 Mutating Webhook（或 K8s 1.32+ 原生 `MutatingAdmissionPolicy`），在 `CREATE` 时基于 `request.userInfo.username` 自动注入 `kubeport.scclabs.dev/created-by`，并在 `UPDATE` 时禁止篡改；
   - 在 `kube-apiserver` 配置精简的 `Metadata` 级别 `AuditPolicy`（记录租户所有写操作与 403/429，过滤高频 `watch`/`get` 噪音）。
3. **防 Agent 写死循环撑爆 etcd**：
   - 每个 `Workspace` 强制附带对象数配额（`count/traintasks: 100`、`count/devboxes: 20`、`count/persistentvolumeclaims: 50`、`count/configmaps: 200`）；配合 `Workspace.spec.compute.defaultJobTTLSecondsAfterFinished` 与任务 TTL 清理，防止历史对象堆积拖慢 `LIST`。
4. **大规模集群进阶（百卡/多团队共享集群）**：
   - 同一集群共享 etcd 部署两组 `kube-apiserver` 副本：`apiserver-internal`（专供 `kubelet`、Kueue、12 Operator、`kp-cloud-agent`）与 `apiserver-tenant`（边缘代理后端，专供租户 `kubectl`）。即使极端情况租户打崩 `apiserver-tenant`，集群内正在运行的训练任务与节点心跳零抖动。

---

## 6. 分仓库详细改造任务清单

### 6.1 `kubeport` 仓库改造清单

| 模块 / 路径 | 具体改造动作 | 校验要求 |
| :--- | :--- | :--- |
| **集群 APF 限流模板** | 在 `charts/kubeport/templates/` 新增 `apf.yaml`（默认开启，支持配置 `nominalConcurrencyShares`、队列参数及可选 OIDC 租户组）；保持 `tenant-rbac*.yaml` 与 `contracts/policy.go` 1:1 镜像不变 | `helm lint charts/kubeport` 与 `test/boundary` 通过 |
| **单集群 UI 安全跳链与 `Hold` 兼容** | 1. 升级 `apiserver/auth/jwt.go`：解析并 fail-closed 校验 `role` claim 与集群专属 `aud`，杜绝只读提权与跨集群重放<br>2. 优化 `apiserver/auth/workspace.go`：`Hold` 冻结态允许只读排障、仅阻断写操作与 `:exec`<br>3. `web/src/auth.ts` 支持从 `#/auth/callback` 解析短效 JWT 存入独立 `sessionStorage` 并擦除 URL（已有企业 OIDC 时优先复用 `web/src/oidc.ts`）<br>4. 保留单集群轻量 UI 的 Harbor 私有镜像浏览与推送 Robot 凭证签发入口 | 单元测试（覆盖 viewer/member/admin/aud 拒绝与 Hold 只读）+ 本地联调 |
| **官方 Agent Skill 制品与排障 Runbook** | 新增 `skills/kubeport/SKILL.md` 及模板目录，编写脚本从 `contracts/examples.go` 自动同步合法 YAML 示例；内容涵盖：`kubectl` vs `kubectl-*` 决策树、`--dry-run=server` + `kubectl explain` 规范、**8 跳标准排障 Runbook（补齐原 `kpctl diagnose`）**、Harbor 镜像推送指引、`voltrash` 防误删提示与安全禁区 | 新增 `make verify-skills` 纳入 CI，用目标 CRD OpenAPI Schema 校验全部内嵌 YAML 示例 |
| **升级版 Agent 友好度契约门禁** | 在 `test/boundary/contracts_test.go` 增加检查：核心工作负载 CRD 必须具备合理的 `additionalPrinterColumns`（含 Phase/状态列）、所有嵌套 `required` 字段必须具备非空 `description` | `go test ./test/boundary/...` 绿灯，倒逼上游子项目保持高可读性 |
| **移除 `kpctl`（本轮一并落地）** | 删除 `cmd/kpctl/`、`cli/`、`docs/cli-mcp.md`，同步清理 `Makefile`、`README.md`、`AGENTS.md`、`docs/{architecture,console,development}.md`、`test/boundary/{boundary_test.go,version_stamp_test.go}` 及 `.github/workflows/` | `make fmt && make verify && make verify-skills && make build && make test && make lint` 全绿 |

### 6.2 `kubeport-cloud` 仓库改造清单

| 模块 / 路径 | 具体改造动作 | 校验要求 |
| :--- | :--- | :--- |
| **后端大瘦身** | 1. 删除 `pkg/api/proxy.go`、`pkg/api/crd_sanitize.go` 及 `/v1/overview` `/v1/inventory` 工作负载扇出逻辑<br>2. 删除 `go.mod` 中对旧 `github.com/scclabs/kubeport/apis` 的依赖<br>3. 废弃旧版 `pkg/clusterclient/client.go` 中调用单集群 `kp-apiserver` 的逻辑 | Go 单元测试与 OpenAPI 3.1 生成全通过 |
| **前端大瘦身与重构** | 1. 删除 `web/src/resources/` 下工作负载表单文件（`definitions.ts`、`WorkloadCreatePage.tsx`、`ResourceDetailPage.tsx`、`ResourceCreatePage.tsx`、`ResourcePanels.tsx`、`InspectDrawer.tsx`、`WorkloadFormParts.tsx`）以及 `web/src/views/Resources.tsx`、`ImageCenter.tsx`、`terminal.tsx`<br>2. 保留并打磨 **6 个核心视图**：`Overview.tsx`（入口总览）、`Workspace.tsx`（钱包 + `PoolOrders.tsx` 配额订购 + **新增「终端与 Agent 接入」Tab**，含空间可见槽位/存储类查询与 Harbor 跳链）、`Metering.tsx`（账单与预算熔断策略）、`Clusters.tsx`（集群注册与可售池库存）、`Users.tsx`（IAM/组织）、**`AIGateway.tsx`（保留并统一接入预算熔断）** | `make web` 类型检查、单测、打包通过 |
| **数据模型补齐（`002_agent_decouple.sql`）** | 1. 扩展 `clusters` 表：新增 `kube_api_url`、`kube_ca_pem`、`console_url`、`grafana_url`、`agent_token_hash`、`agent_token_hash_prev`、`edge_allow_cidrs`、`applied_revision`、`last_heartbeat_at`<br>2. **新增 `workspaces` 表**（`name`、`cluster`、`display_name`、`resource_pools_json`、`storage_pools_json`、`compute_policy_json`、`quota_json`、`suspend`、`suspend_policy`、`desired_revision`）与 **`workspace_members` 表**（`workspace`、`username`、`role`、`token_generation`）<br>3. **新增 `cluster_inventory` 表**（承载 `resourcePools` 与含 `gpu`/`gpuModel`/`rdma` 的 `instanceTypes` 快照）与 **`agent_commands` 短时任务表**（配合 PG `LISTEN/NOTIFY` 支持中心多副本 HA） | PGStore / MemoryStore 单测与迁移回滚测试全通过 |
| **新增反向同步服务与 `kp-cloud-agent`** | 1. 中心端新增 `pkg/api/handlers_agent.go`：`GET /v1/agent/clusters/{id}/desired-state`（含 `pool_orders` → `reserved.quotas` 聚合换算）、唤醒通道及 `POST /v1/agent/clusters/{id}/report`（含订单回执与在途 GPU 用量）<br>2. 新增 `cmd/kp-cloud-agent/` 与 `pkg/agent/`（纯 Reconcile 对齐新版 `Workspace` CRD、独立 `kp-cloud-object-caps` 配额、遵循 `workspace/pkg/access` 的 RBAC/SA、`TokenRequest` 及防空列表误杀熔断）<br>3. 新增独立 Helm Chart `charts/kp-cloud-agent/`（遵循 `workspace` Tier-1 最小权限 RBAC，严禁 `cluster-admin` 与 `secrets` 读权限） | EnvTest 端到端验证配额聚合/退款、冻结解冻、空列表熔断与断网自愈 |
| **计量 Push、防双重计费与统一熔断** | 1. 新增 `POST /v1/metering/ingest`：校验 HMAC 签名与时间戳，无损拆解 `ExportRecord`，豁免 `reserved` 队列 GPU 二次扣费，复接幂等扣费表<br>2. 升级 `pkg/reconciler`：将算力计量扣费、在途预估与 **`ReconcileAITokenBilling`（AIGateway 结算）** 统一接入分级熔断状态机（`Hold` → `HoldAndDrain` → 充值恢复） | 扣费防重/防双扣 + 状态机单测全覆盖 |
| **凭据换发、`exec` 插件与跳链** | 1. 实现 `POST /v1/workspaces/{ws}/kubeconfig-token`（经 Agent `TokenRequest` 换发 1h~4h 短期 SA JWT）及极简 `kubeconfig` **`exec` 凭据插件**（自动刷新不落盘长效 Token）<br>2. 实现 `GET /v1/workspaces/{ws}/agent-bundle`（动态拼装空间可见槽位/存储类 + `kubeconfig` 引导 + 插件安装命令 + 官方 Skill）<br>3. 更新 `pkg/auth/jwks.go` 与 `POST /v1/workspaces/{ws}/console-link`（签发含 `namespaces`/`role`/`aud` 的短效 JWT，或跳转企业 OIDC） | 端到端实测多副本 `MintToken`、`exec` 续期与单集群无感跳链 |

### 6.3 上游 Operator 子项目与插件协同清单

1. **`workspace` 子项目（M0 核心前置）**：
   - 修复 `workspace-external-runner`：移除裸 `pods` 的 `create/update/patch/delete` 动词；
   - 收紧 `workspace-admin`：移除对命名空间内系统/全部 `secrets` 的 `get/list/watch` 权限（或仅允许按白名单前缀隔离）；
   - 更新 `integration-roles.yaml`：将旧 `infer.scclabs.dev` 替换为新版 `inference.scclabs.dev`；`workspace-catalog-viewer` 按需扩展 OIDC 租户组并移除可能泄露敏感参数的原始 `storageclasses`；
   - 扩展 `Workspace.spec.quota.maxObjects`（消除双 `ResourceQuota`），并在 Mutating Webhook（或 `MutatingAdmissionPolicy`）自动写入并锁定 `kubeport.scclabs.dev/created-by`；
   - 基于 `ResourcePool.status.freeGPUBuckets`，节流投影“当前 Workspace 可见池的实时可调度槽位 + 允许存储类”至**命名空间级**摘要（`Workspace.status` 或命名空间只读 ConfigMap `workspace-catalog`）。
2. **其余 9 个算子子项目（M0 核心前置）**：
   - 为 `datadock`、`imgbuild`、`voltrash`、`fileserver`、`modeldock`、`sshgw`、`metering`、`inference`、`observability` 的 Helm Chart 统一补齐 `workspace.scclabs.dev/aggregate-to-{external-runner,admin,view,catalog-viewer}` 聚合 ClusterRole 标签，确保租户直连不会出现 403 缺口。
3. **`fileserver` + `kubectl-ffs`（M0 核心前置）**：
   - 将 `kubectl-ffs` 全面升级为 **External Auth**（校验 Bearer / 短效 STS Token，直接读取本空间 `FileServer.status.url`），彻底移除对 operator 命名空间 `ConfigMap` 与租户命名空间 BasicAuth `Secret` 的读写代码。
4. **租户 4 核心 `kubectl-*` 插件标准化与分发（`kubectl-training`、`kubectl-devbox`、`kubectl-ffs`、`kubectl-voltrash`）**：
   - 核对 `kubectl-training` / `kubectl-devbox` 诊断命令对 Kueue `Workload` + `Events` + `previous crash logs` 的覆盖度；
   - 统一支持 `-o json` 结构化输出与规范非零退出码；
   - 建立公司私有 **Krew Index** 或 **Homebrew Tap**，实现一条命令安装全部 4 个核心插件与轻量 `exec` 续期插件。

---

## 7. 分阶段实施路线图与验收标准（DoD）

> **关键原则**：**先完成安全底座与替代能力（M0~M1），再正式下线 `kpctl`（M2）**，确保过渡期零能力断档。

### 阶段 M0：直连安全底座、RBAC 纠偏与中心瘦身（第 1~2 周）

- **目标**：卸载中心重型代理与表单包袱，修补直连 RBAC 漏洞与 `kubectl-ffs` Secret 依赖，冻结 `kpctl` 新功能。
- **关键 PR**：
  1. `kubeport`：新增 `charts/kubeport/templates/apf.yaml`；冻结 `kpctl` 新特性。
  2. `kubeport-cloud`：移除 `pkg/api/proxy.go`、`crd_sanitize.go`、`web/src/resources/` 重表单及旧 `kubeport/apis` 依赖（保留 `AIGateway`）。
  3. 上游子项目：`workspace` 修复 `workspace-external-runner` 裸 Pod 写权限与 `workspace-admin` Secret 读权限、补齐 `created-by` 审计注入；其余 9 算子补齐聚合 RBAC 标签；`kubectl-ffs` 迁移至 External Auth。
- **验收标准（DoD）**：
  - 两个仓库全量 CI 绿灯；
  - 用普通租户 `kubeconfig` 执行 `kubectl get secrets`、`kubectl get nodes`、`kubectl run test --image=busybox` 全部返回 `403 Forbidden`，同时可正常操作 `TrainTask`、`DevBox`、`Dataset`、`Model`、`TrashedVolume`、`InferenceDeployment` 及 `kubectl ffs`；
  - 模拟单租户 100 并发 `kubectl get` 压测触发 APF `429`，同时其他租户与 12 Operator 延迟无明显劣化；
  - 租户 `kubectl apply` 创建的 CR 自动带有不可篡改的 `kubeport.scclabs.dev/created-by` 注解。

### 阶段 M1：反向同步代理、新数据模型与计费闭环（第 3~4 周）

- **目标**：落地 `workspaces`/`workspace_members` 表、`kp-cloud-agent` 反向同步与 `metering` 短窗口 Webhook 计费防双扣闭环。
- **关键 PR**：
  1. `kubeport-cloud`：落地 `002_agent_decouple.sql`（含 `workspaces`、`workspace_members`、`cluster_inventory`、`agent_commands`）、`/v1/agent/*` 接口（含 `pool_orders` → `reserved.quotas` 聚合）、`cmd/kp-cloud-agent`（含防空列表误杀熔断与订单回执）及其 Helm Chart。
  2. `kubeport-cloud`：落地 `POST /v1/metering/ingest`（HMAC 验签 + `reserved` 豁免按量扣费）与统一分级熔断（覆盖算力计量、在途预估与 `AIGateway`）。
  3. 开发集群（`bz1-dev1`）联调：部署 `kp-cloud-agent` 与 `windowDuration: 5m` 的 `ResourceMeter` Webhook Sink。
- **验收标准（DoD）**：
  - 集群零入站公网端口条件下，`kp-cloud-agent` 5 分钟内接入上线，多副本 `kubeport-cloud` 下唤醒与命令路由正常；
  - 购买保底 GPU 配额后 10 秒内集群 `Workspace.spec.compute.reserved.quotas` 生效且订单自动收敛为 `Active`；容量不足时自动退款；**`reserved` 队列跑出的用量不触发二次按量扣费**；
  - 模拟中心返回空 `workspaces` 列表，Agent 触发熔断保护、零误删集群已有 `RoleBinding`；
  - 模拟余额扣减至 0，5 分钟封窗内自动进入 `Hold`（新任务被阻断、运行中任务不中断）；超宽限期进入 `HoldAndDrain`（Pod 回收、PVC 保留）；充值后自动解冻。

### 阶段 M2：Agent 直连闭环、边缘代理与正式移除 `kpctl`（第 5~6 周）

- **目标**：上线无感续期凭据、空间级容量投影、官方 Skill 与插件分发，验收通过后正式移除 `kpctl`。
- **关键 PR**：
  1. `kubeport-cloud`：上线 `TokenRequest` 换发接口 + 轻量 `exec` 续期插件、`agent-bundle` 接口与前端「终端与 Agent 接入」页。
  2. `workspace` + `kubeport`：上线命名空间级槽位/存储类投影；发布官方 `skills/kubeport/`（含排障 Runbook 与 `make verify-skills` Schema 校验）与私有 Krew Index / Homebrew Tap；**正式移除 `kpctl` 并同步清理测试与文档**。
  3. 边缘网关部署模板：提供面向公网/内网/DevBox 复用的 Envoy 模板（双源 JWKS / mTLS + `sub`/`workspace` 限流 + HTTP/2 流控 + 完整白名单）。
- **验收标准（DoD）**：
  - 未授权公网扫描、跨空间路径探测与错误 Token 压测在边缘 100% 拦截，`kube-apiserver` 日志零穿透；单连接 100 并发 HTTP/2 `watch` 被边缘流控拦截返回 `429`；
  - 租户仅能看到自身可见池的可调度槽位，看不到其他租户隔离池余量；
  - 新用户从开通到配置 `kubeconfig`（`exec` 自动续期）、安装插件、让 AI Agent 提交 8 卡 `TrainTask`、查看 rank-0 日志、按 Runbook 排障、传文件并恢复误删 PVC，全程 **无需中心代理、无需 `kpctl`、5 分钟内完成**。

### 阶段 M3：人类可视化跳链、Harbor 闭环与规模化打磨（第 7~8 周）

- **目标**：补齐管理者与算法工程师的可视化体验、安全跳链与大规模集群控制面隔离。
- **关键 PR**：
  1. `kubeport` + `kubeport-cloud`：修补 `apiserver/auth/jwt.go`（`role` + `aud` fail-closed）与 `workspace.go`（`Hold` 只读排障），打通单集群轻量 Web UI 无感跳链（企业 OIDC PKCE / 独立 `sessionStorage` 短效跳链）及 Harbor 推送凭证入口。
  2. `kubeport` + 上游子项目：上线升级版 CRD 门禁（`additionalPrinterColumns` + 嵌套必填字段 `description` + CEL），按真实 Agent 日志优化报错可读性。
  3. 大规模生产集群按需部署 `apiserver-tenant` 独立副本。
- **验收标准（DoD）**：
  - 只读角色（`workspace-viewer`）跳链进入单集群 UI 后任何写操作与 `:exec` 均返回 `403`；A 集群跳链 Token 无法重放至 B 集群；`Hold` 冻结态仍可只读查看运行中任务日志；
  - 真实 Agent 任务首次提交成功率与自动排障闭环率达到内部上线基线。

---

## 8. 风险登记与兜底策略

| 风险点 | 触发场景 | 缓解与兜底措施 |
| :--- | :--- | :--- |
| **中心误发空列表触发批量误删** | `kubeport-cloud` 数据库迁移异常或 Bug 返回空 `workspaces` | `kp-cloud-agent` 启用单调 `revision` 校验、永不自动删除 `Workspace` CR、批量撤销比例熔断（`>20%` 且 `>5` 即阻断告警）及 `managed=true` 归属隔离 |
| **预付保底配额被双重计费** | `metering` 同时上报 `reserved` 与 `ondemand` 队列 GPU 用量 | `ResourceMeter` 强制提取 `billing_mode` 维度，中心 `ingest` 硬规则豁免 `reserved` 队列 GPU 按量扣费，仅记账统计 |
| **跳链 JWT 权限提权或跨集群重放** | `jwt.go` 忽略 `role` claim 或多集群共享同一 `aud` | 强制 fail-closed 解析 `role` 与集群专属 `aud: kp-console:<clusterId>`；有外部 IdP 时优先走标准 OIDC PKCE |
| **`kubectl-ffs` 与禁读 Secret 冲突** | 收紧租户 RBAC 禁止读 `secrets` 后文件传输失败 | M0 优先将 `fileserver` + `kubectl-ffs` 升级为 External Auth（Bearer/STS Token），完全消除对 `Secret` 与系统 `ConfigMap` 的依赖，完成后再下线 `kpctl` |
| **Agent 误删关键数据卷** | Agent 清理环境时执行 `kubectl delete pvc` | 集群默认启用 `voltrash`，所有被删 PVC 自动进入回收站并保留窗口期，用户/Agent 可用 `kubectl voltrash restore` 自助找回 |
| **Agent 忘关大卡任务烧光预算** | Agent 启动开发机或训练任务后卡死/遗忘 | `Workspace` Kueue 硬配额 + `DevBox` 闲置自动回收 + `TrainTask` 默认超时 + `5m`/`15m` 短窗口计量 + 在途估算软警戒 + 分级熔断（先 `Hold` 后 `HoldAndDrain`） |
| **中心故障导致新用户无法登录** | `kubeport-cloud` 维护或短暂宕机 | 已缓存的短期凭据（1h~4h）与运行中训练任务不受影响；`kp-cloud-agent` 与 `metering` SpilloverWAL 本地缓冲重试，中心恢复后自动补齐账单与状态 |
| **集群侧 Agent 自身权限越界** | `kp-cloud-agent` 凭据泄露或逻辑 Bug | 复用 `workspace` Tier-1 RBAC 与防越权 VAP，权限锁定在 `workspaces`、白名单 `rolebindings` 与只读库存资源，零 `secrets`/`pods`/`cluster-admin` 权限 |
| **边缘代理成为单集群新瓶颈** | 高并发日志/HTTP/2 Watch 打满边缘代理 | 边缘代理纯无状态部署在各集群本地（不集中），支持按集群 HPA 水平扩容，并配齐 HTTP/2 `max_concurrent_streams` 与 L7 流控上限 |
