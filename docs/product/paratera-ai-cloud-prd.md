# 并行智算云（`ai.paratera.com`）云原生 AI 研发平台产品需求文档（PRD）

| 文档属性 | 内容 |
| :--- | :--- |
| **产品名称** | 并行智算云 · 云原生 AI 研发平台（`https://ai.paratera.com` 能力升级模块） |
| **文档版本** | `v1.0.0`（面向产品经理、商业化运营、前后端与基础设施研发评审） |
| **产品定位** | **公司自有商业化 AI 算力与研发平台**，统一服务 **C 端个人/高校科研开发者** 与 **B 端企业研发团队** |
| **一期边界声明** | **明确不包含第三方算力二道贩卖（批发分销）与外部公司 OEM 套皮白标**（底层多集群内核预留扩展字段，二期按需开启） |
| **底层技术架构** | Layer 3 并行商业产品层（本文范围） $\rightarrow$ Layer 2 KubePort 多集群联邦内核（`kp-hub --mode=fleet`） $\rightarrow$ Layer 1 单集群自治算力底座（`charts/kp-cluster`） |
| **配套可交互演示** | [`docs/product/paratera-ai-cloud-demo.html`](./paratera-ai-cloud-demo.html)（离线单文件高保真交互原型，含 C/B 端视角切换与 L3→L2→L1 实时 API 跟踪） |

---

## 1. 产品背景与战略定位

### 1.1 依托 `ai.paratera.com` 存量优势的演进契机

并行科技（股票代码：`920493`）旗下 **并行智算云（`https://ai.paratera.com`）** 已具备成熟的算力资源与商业化基础：
- **异构算力资源池**：覆盖 RTX 3090 / 4090 / 5090、L20、A100、H800（InfiniBand / RoCE 高速互联）以及国产昇腾 Ascend 910A / 910B NPU，分布在宁夏、内蒙、北京等多个大型智算中心；
- **配套存储与 MaaS 生态**：ParaFS 高性能并行文件系统、ParaOSS 对象存储、VPC/RDMA 网络以及大模型 MaaS API 服务（`https://openapi.paratera.com/v1`，覆盖 DeepSeek / Qwen / GLM 等模型）；
- **既有用户与商业资产**：手机号验证码 + 高校统一身份认证（面向大量高校硕博与科研院所）、个人/企业实名认证、预充值/对公打款/合同月结/增值税专票体系、AccessKey 密钥体系与高校/CCF 会员优惠体系。

当前 `ai.paratera.com` 在“裸 GPU 容器 / GPU 云主机”之上，面向 AI 大模型研发全流程仍有四个核心体验升级机会：
1. **从“租机器”升级为“云原生 AI 研发闭环”**：解决开发者在环境配置、模型下载耗卡费、关机丢系统盘、从单卡调试切多机训练及在线推理发布之间的割裂；
2. **解决多机房算力视图碎片化痛点**：传统“剩余卡数”指标无法反映离散节点槽位（例如 8 台机器各剩 1 张卡却启动不了 1 个 8 卡任务），需要提供跨集群实时可启动数（`Startable`）；
3. **建立企业级团队协作与成本治理能力**：补齐面向 B 端研发团队的多成员工作空间（Workspace）、四级 RBAC、项目配额队列（Queue）与按项目/部门维度的精细化成本分摊；
4. **建立透明可信的秒级计费与故障自动赔付机制**：告别排队期误计费与硬件故障扯皮，通过底层精确计量（`PodScheduled → FinishedAt`）与标准化故障诊断码实现硬件坏卡自动免单赔付。

### 1.2 三层架构职责切分与一期产品范围（Scope In / Scope Out）

为保证底层算力基础设施长期纯洁、可复用，同时让 `ai.paratera.com` 商业功能快速迭代，平台严格划分为三层（详见 [总体架构设计](../architecture/overview.md)）：

```mermaid
graph TB
    subgraph L3["Layer 3：并行智算云商业产品层（ai.paratera.com · 本 PRD 范围）"]
        Portal["统一门户与控制台<br/>C 端个人工作台 + B 端企业管理台"]
        Account["账号实名 · 高校认证 · 企业组织架构"]
        Billing["复式账本 · 实时计价 · 算力券/活动 · 开票 · 故障自动赔付"]
        Risk["欠费宽限期状态机 · 防挖矿与实名风控"]
    end

    subgraph L2["Layer 2：KubePort 多集群联邦内核（kp-hub --mode=fleet · 单 PG）"]
        Fed["全局 Workspace · 集群锚定 RoutingQueue · 跨区 Startable 库存<br/>15m Ed25519 STS 签发 · 纯物理 Metering Outbox · :suspend/:resume 原语"]
    end

    subgraph L1["Layer 1：单集群自治算力底座（charts/kp-cluster · 宁夏/内蒙/北京/昇腾）"]
        Ops["DevBox · TrainJob · InferService · Storage · Image · Catalog · Metering<br/>物理槽位精准计量 · 硬件故障隔离 · Workspace 冻结 (pods=0 保存储)"]
    end

    Portal & Account & Billing & Risk -->|"REST /v1/* + externalLabels"| Fed
    Fed -->|"Direct / mTLS Tunnel"| Ops
    Billing <-->|"游标拉取纯物理计量切片"| Fed
    Risk -->|"欠费止损 :suspend / 充值 :resume"| Fed
```

#### 一期范围界定表

| 维度 | ✅ 一期纳入范围（Scope In） | 🚫 一期明确排除（Scope Out） |
| :--- | :--- | :--- |
| **品牌与域名** | 统一承载于并行自有域名 `https://ai.paratera.com`，复用并行品牌、备案、实名与支付通道 | 外部公司套皮 OEM、自定义白标域名（`customDomain`）、独立品牌主题配置中心 |
| **客户形态** | **C 端个人/高校师生开发者** + **B 端直签企业研发团队**（在 Layer 2 均映射为 `DIRECT` 租户） | 第三方算力二道贩卖（`WHOLESALE` 批发商、`SUB_TENANT` 二级代理开通、渠道返佣分润） |
| **算力形态** | 交互式开发机（DevBox）、分布式训练（TrainJob / 批量超参组）、在线推理（InferService）、公共/私有模型与数据集目录、四模镜像构建 | 实验性 RLHF 强化学习集群编排（`RLJob`）、高密度 Agent 沙箱（`Sandbox`）留待 V1.2 灰测 |
| **计费与运营** | 复式记账账本（现金/赠金/企业授信）、按量秒级计费、包月资源包、高校/闲时活动券、对公打款/开票、硬件故障自动免单、欠费分级冻结 | 多币种国际结算（USD/EUR）、第三方渠道商分级差价批发表 |

---

## 2. 目标用户画像与核心用户旅程

### 2.1 核心用户画像

| 用户类型 | 代表角色 | 核心诉求 | 典型痛点 |
| :--- | :--- | :--- | :--- |
| **C 端个人 / 高校科研用户** | 硕博研究生、独立 AI 开发者、比赛选手 | 低成本快速拉起单卡/4卡/8卡环境；关机省钱不丢数据；直接用公共大模型权重省去数小时下载 | 1. 装环境/拉数据也得占着贵卡计费；<br/>2. 关机后容器被回收、环境重装；<br/>3. 看到有闲卡却因碎片拉不起来；<br/>4. 半夜训练因硬件坏卡中断却照常扣费 |
| **B 端企业算法负责人** | AI 创业公司 CTO、企业算法团队 Leader | 统一管理跨机房（宁夏 H800 + 北京 4090）算力；团队共享模型与数据集；多机训练自动容错续训；一键发布高可用推理 API | 1. 成员互相抢卡无优先级隔离；<br/>2. 私有代码/模型资产权限混乱；<br/>3. 训练卡死（NCCL Hang）难排查；<br/>4. 推理发版升级容易断流 |
| **B 端企业 IT / 财务管理员** | 企业管理员、财务专员 | 账号与项目空间权限可控；实时掌握各部门/项目算力花费；预算预警与止损；对公月结与合规开票 | 1. 成员离职后 SSH 公钥未回收；<br/>2. 月底对账不知道哪笔消费属于哪个研发项目；<br/>3. 缺乏项目预算硬拦截与对公授信流程 |

### 2.2 端到端核心旅程（C 端 & B 端）

1. **C 端“零浪费”科研闭环**：
   手机号/高校统一认证登录 `ai.paratera.com` $\rightarrow$ 完成个人实名 + 高校学生认证领 ¥200 算力券 $\rightarrow$ **0-GPU 纯 CPU 规格**创建 DevBox（低价装依赖、通过 ParaOSS/公共目录免下载挂载 Qwen2.5 权重） $\rightarrow$ 无损改配为 `1×RTX 4090` 调试代码 $\rightarrow$ 一键 CSI 快照固化为私有镜像 $\rightarrow$ 关机停算力费（仅留系统盘） $\rightarrow$ 提交 `8×H800` 分布式微调任务（遇到硬件故障自动换机续训并自动退还故障时段费用） $\rightarrow$ 产物直接上架推理服务并接入 MaaS 网关。
2. **B 端企业多空间协同闭环**：
   企业管理员完成企业实名与对公充值/授信 $\rightarrow$ 按业务线创建多个 **工作空间（Workspace）**（如 `llm-pretrain`、`cv-infer`） $\rightarrow$ 为各空间分配不同集群的算力队列（如宁夏 H800 保障 16 卡 + 弹性借用 16 卡、北京 4090 保障 8 卡） $\rightarrow$ 邀请成员并分配四级角色 $\rightarrow$ 成员提交任务自动携带部门/项目标签（`externalLabels`） $\rightarrow$ 财务月底一键导出按项目维度聚合的对账单并开具增值税专票。

---

## 3. 信息架构（IA）与 `ai.paratera.com` 存量产品融合

为降低存量用户学习成本，新平台不另起割裂站点，而是以**“云原生 AI 研发工作台”**形态平滑集成进 `ai.paratera.com` 现有导航与账号体系：

```text
https://ai.paratera.com（并行智算云统一控制台）
├── 顶部全局导航栏
│   ├── 组织/工作空间切换器（C 端默认“个人空间”，企业用户可切换所属企业及各项目 Workspace）
│   ├── 区域/集群视图切换（全部算力区 / 宁夏 H800 区 / 内蒙 A100 区 / 北京 4090 区 / 昇腾 910B 区）
│   └── 账户入口（实名状态、余额/算力券、消息中心、AccessKey 密钥、SSH 公钥管理）
├── 左侧主导航菜单
│   ├── 1. 工作台总览（跨集群离散可启动库存 Startable · 我的活跃算力 · 余额与预算水位）
│   ├── 2. 算力研发（核心新增 · 驱动 Layer 2/1）
│   │   ├── 交互式开发机（DevBox：CPU/GPU 统一创建、跨池改配、快照转镜像）
│   │   ├── 分布式训练（TrainJob / 批量超参组 · 容错续训 · 一键栈追踪诊断）
│   │   └── 在线推理服务（InferService：vLLM/SGLang · 金丝雀切流 · 缩容至 0）
│   ├── 3. 资产与数据（打通存量存储与镜像）
│   │   ├── 模型与数据集目录（公共免下载资产 + 私有版本管理）
│   │   ├── 镜像船坞（公共预置镜像 + 私有仓库 + 四模无特权构建）
│   │   └── 存储卷管理（ParaFS 并行存储 · ParaOSS 对象挂载 · 个人云盘 · 免开机文件浏览器）
│   ├── 4. 存量基础设施入口（平滑兼容保留）
│   │   ├── GPU 容器云（经典版） / GPU 裸金属主机
│   │   └── 大模型 MaaS 服务（openapi.paratera.com/v1）
│   ├── 5. 企业团队与配额（仅 B 端企业账号可见）
│   │   ├── 工作空间与队列配额（各集群保障/借用卡数、项目预算阈值）
│   │   └── 成员与权限管理（四级 RBAC、操作审计日志）
│   └── 6. 费用与活动中心（Layer 3 商业核心）
│       ├── 资金总览与充值（现金/算力券/企业授信、对公汇款）
│       ├── 消费明细与项目分摊报表（关联底层精确计量切片 + 故障自动赔付单）
│       ├── 发票与合同管理（增值税专票/普票、月结账单）
│       └── 活动与优惠中心（高校认证、算力券领取、闲时阶梯包、价格计算器）
```

---

## 4. 功能需求详细规格（P0 / P1）

### 4.1 模块一：账号体系、实名认证、工作空间与企业组织（P0）

| 需求编号 | 功能点 | 面向客群 | 详细规则与验收标准（AC） |
| :--- | :--- | :--- | :--- |
| **ACC-01** | 统一登录与身份打通 | C 端 & B 端 | 复用 `ai.paratera.com` 手机号验证码、账号密码及高校统一身份认证（CARSI/校园邮箱）；登录成功后为终端生成会话态，后台映射至 Layer 2 唯一 `Tenant`（类型恒为 `DIRECT`）。 |
| **ACC-02** | 个人/企业实名与反滥用准入 | C 端 & B 端 | 1. 未完成实名认证的用户仅允许浏览控制台与价格，**禁止启动任何计算实例**；<br/>2. C 端支持人脸/支付宝实名，B 端支持营业执照 + 对公打款验证；<br/>3. 强制签署《算力合规使用协议》（严禁加密货币挖矿、非法渗透与违规转租）。 |
| **ACC-03** | 个人默认空间 vs 企业多 Workspace | C 端 & B 端 | 1. C 端用户自动拥有 1 个默认空间（`personal-{uid}`），无感使用无需配置；<br/>2. B 端企业可按项目创建多个全局 `Workspace`（调用 Layer 2 `POST /v1/workspaces`），并在空间下绑定跨机房路由队列（`POST /v1/workspaces/{ws}/routingQueues`）。 |
| **ACC-04** | 企业四级 RBAC 与 SSH 密钥治理 | B 端 | 1. 空间内支持 `Owner / Admin / Member / Viewer` 四级角色；<br/>2. 成员在个人中心维护 SSH 公钥，自动热同步至其有权访问的 DevBox；<br/>3. **安全 AC**：当成员被移出企业或空间时，30 秒内吊销其访问权并同步撤销该空间全部开发机上的 SSH 公钥。 |

### 4.2 模块二：跨集群离散库存（Startable）与算力调度视图（P0）

| 需求编号 | 功能点 | 详细规则与验收标准（AC） |
| :--- | :--- | :--- |
| **INV-01** | 离散可启动槽位展示 | 对接 Layer 2 `GET /v1/inventory`，按“算力区 × 规格（如 1×4090 / 4×A100 / 8×H800 IB）”实时展示**真实可立即启动实例数（`startable`）**，区分充足（绿）、紧张（橙，≤3 台）、售罄/需排队（灰），彻底杜绝碎片卡导致的“显示有卡却拉不起来”。 |
| **INV-02** | 智能选区与亲和校验提示 | 若用户挂载了集群本地存储（如宁夏 ParaFS 并行卷），创建表单自动锁定宁夏算力区并提示原因；若仅挂载全局 ParaOSS 对象存储，则允许跨宁夏/内蒙/北京自由选择性价比最高的算力区。 |

### 4.3 模块三：交互式开发机（DevBox）（P0）

| 需求编号 | 功能点 | 详细规则与验收标准（AC） |
| :--- | :--- | :--- |
| **DEV-01** | CPU / GPU 统一创建与免下载模型挂载 | 支持从 `0-GPU 纯 CPU` 到 `8×H800` 全规格统一创建；支持挂载 ParaFS 并行卷、ParaOSS 对象存储、云盘（最多 5 块）及公共模型目录（只读零拷贝秒级挂载，无需耗时下载）。 |
| **DEV-02** | 关机停算力费与无损跨池改配（`resize`） | 1. 点击【关机】调用 `:stop`，秒级释放 GPU/CPU 算力并终止算力计费，系统盘（默认 50GiB 起，可单向扩容）与用户环境完整保留，仅收取极低存储费；<br/>2. 点击【改配】调用 `:resize`，支持在纯 CPU 池与 GPU 池间无损切换规格，底层自动解绑旧 Pod 再拉起新规格，**验收标准**：系统盘内代码、Conda 环境与数据 100% 保留。 |
| **DEV-03** | 免特权快照固化镜像（`commitImage`） | 用户在 DevBox 配好环境后，无需写 Dockerfile，一键点击【保存为镜像】，触发底层 CSI 一致性快照导出至租户私有 Harbor 仓库，可直接用于后续分布式训练与推理部署。 |
| **DEV-04** | 安全直连与闲置防忘关机 | 1. 提供 Web Terminal、VS Code Remote SSH 命令与自定义端口预览（最多 8 个端口），底层通过 `POST /v1/sts/token` 签发 15 分钟 Ed25519 STS JWT 直连边缘网关；<br/>2. 支持配置闲置自动关机（默认 60 分钟，支持关机前 15 分钟弹窗/站内信/短信提醒并一键【延后关机】）。 |

### 4.4 模块四：分布式训练（TrainJob）与故障诊断赔付（P0）

| 需求编号 | 功能点 | 详细规则与验收标准（AC） |
| :--- | :--- | :--- |
| **TRN-01** | 单机/多机训练提交与队列排队免计费 | 支持 PyTorch DDP / Torchrun / MPI / Ray 框架及自定义启动命令，勾选 RDMA/IB 高速互联与 Checkpoint 目录；**核心承诺**：在队列等待调度（`Queued/Pending`）期间严格 0 计费，仅从 `PodScheduled` 锁定物理卡起开始计量。 |
| **TRN-02** | 标准化故障归因与自动续训 | 控制台不向用户抛出晦涩的 K8s Raw Event，直接展示底层归一化的中文诊断结论与修复建议：如显存溢出（`OOM_KILLED`）、镜像拉取鉴权失败（`IMAGE_AUTH_FAILED`）、多机通信超时（`NCCL_TIMEOUT`）、节点 GPU 硬件故障（`NODE_GPU_HARDWARE_FAULT`）；配置 `maxRetries > 0` 时，硬件故障自动拉黑坏节点并从最近 Checkpoint 自动续训。 |
| **TRN-03** | 一键进程栈追踪与历史日志回溯 | 针对多机训练“卡死不报错（Hang）”痛点，提供【一键诊断栈】按钮（调用 `:dumpStacks`）聚合同类卡死堆栈；任务进入终态后日志与历史记录永久可查（由 Layer 2 PG 归档 + 边缘 VictoriaLogs 提供）。 |

### 4.5 模块五：在线推理服务（InferService）（P1）

| 需求编号 | 功能点 | 详细规则与验收标准（AC） |
| :--- | :--- | :--- |
| **INF-01** | 模型一键部署与 OpenAI 兼容端点 | 从模型目录一键部署 vLLM / SGLang 推理服务，自动支持单机多卡与跨机 LWS 大参数分片，生成独立 HTTPS 推理端点与 API Token，支持无缝注册进个人/企业 MaaS 调用列表。 |
| **INF-02** | 金丝雀灰度切流与缩容至 0 | 升级镜像或模型版本时，支持通过滑块配置灰度流量比例（如 `10% → 50% → 100%`），异常一键回滚零断流；低频业务支持开启无请求自动缩容至 0 副本省钱。 |

### 4.6 模块六：商业化计费中心、复式账本与欠费止损闭环（P0 · Layer 3 独有）

> **架构铁律**：计价、钱包余额、活动券与开票**全部驻留在 Layer 3 并行商业计费中心**，绝不污染 Layer 1/2 基础设施代码。

#### （1）账本模型与精确计价规则
- **复式记账账本（Double-Entry Ledger）**：每个账户维护独立子账本——`现金账户（可开票）`、`算力代金券/赠金账户（不可开票、按到期时间优先抵扣）`、`企业授信额度（仅合同认证 B 端企业）`。所有金额采用定点数（分/毫，PostgreSQL `NUMERIC(20, 6)`）运算，严禁浮点。
- **实时计价公式**：
  $$\text{实付金额} = \text{物理用量（Quantity）} \times \text{刊例单价（SKU）} \times \text{会员/高校/闲时折扣} - \text{资源包/代金券抵扣}$$
  其中 `Quantity` 严格来自 Layer 2 `GET /v1/tenants/{tenant}/meteringRecords` 游标拉取的不可变物理切片（主键幂等防重）。
- **成本分摊标签透传**：C 端/企业端每次创建计算或存储资源时，Layer 3 门户后端自动注入 `externalLabels`（例如 `{"paratera_uid":"u-10293","dept":"nlp-lab","project":"qwen-finetune","order_id":"ord-20260701"}`），底层计量切片原样回传，财务按项目/部门一键分摊零误差。
- **硬件故障自动免单赔付（核心差异化体验）**：当 Layer 2 上报任务/切片关联的 `diagnosisCode == NODE_GPU_HARDWARE_FAULT` 或 `RDMA_DEVICE_ERROR` 时，Layer 3 计费引擎自动将该故障周期（含重启前最后未保存 Checkpoint 损耗窗口，上限 30 分钟）标记为**平台责任免单**，自动退回原扣款账户并推送站内信赔付通知。

#### （2）欠费分级风控与止损状态机

```mermaid
stateDiagram-v2
    [*] --> Normal: 余额/可用授信 > 预警阈值
    Normal --> LowBalance: 余额低于阈值 (如可用 < 4小时消耗)
    LowBalance --> Normal: 充值恢复
    LowBalance --> GracePeriod: 余额 <= 0 (触发 24h 宽限期)
    GracePeriod --> Normal: 24h 内充值平账
    GracePeriod --> Frozen: 宽限期满仍欠费<br/>调用 Layer 2 :suspend / :freeze
    Frozen --> Normal: 补足欠款后调用 :resume / :unfreeze
    Frozen --> ReclaimWarning: 冻结满 15 天发送最终释放通知
    ReclaimWarning --> Reclaimed: 满 30 天按协议释放存储盘
```

- **宽限期保护**：余额触底不立即粗暴杀任务，先发短信/站内信/企业微信告警并进入 24 小时宽限期（禁止新购与开机，保障正在跑的训练任务有机会保存 Checkpoint）；
- **冻结止损机制**：宽限期满仍未充值时，Layer 3 风控服务调用 Layer 2 `POST /v1/tenants/{tenant}:suspend`（并下发 `Workspace.Spec.Suspend=true`，底层强制 `pods=0` 停止所有计算耗卡，**100% 保留系统盘、云盘与 ParaFS 存储数据**）；
- **充值秒级恢复**：用户线上支付或企业对公核销入账后，Layer 3 自动调用 `POST /v1/tenants/{tenant}:resume`，30 秒内恢复正常开机与提交权限。

### 4.7 模块七：运营活动、高校权益与防滥用风控（P1 · Layer 3 独有）

| 活动类型 | 规则设计 | 面向群体 | 防薅羊毛风控约束 |
| :--- | :--- | :--- | :--- |
| **新手实名体验券** | 首次个人实名认证即赠 ¥50 无门槛算力券（有效期 30 天） | C 端新客 | 同一身份证号/手机号/实名主体限领 1 次 |
| **高校科研 / CCF 认证计划** | 通过高校统一认证（CARSI/edu.cn 邮箱）或 CCF 会员核验，赠送 ¥200 算力券 + RTX 4090/A100 学术 8.5 折 | 高校师生 / 科研院所 | 年度复验学籍；学术折扣仅限非商用科研空间，禁止共享账号转售 |
| **闲时阶梯特惠（00:00–08:00）** | 夜间闲时提交训练任务或使用弹性池享受 6 折计价，自动按切片时间窗分段计费 | C 端 & B 端 | 仅对标注 `pool=elastic` 或 `idle_discount=true` 的计量切片生效 |
| **企业首充返赠 / 包月资源包** | 预存 ¥10,000 起阶梯返赠算力券，支持按卡时包月锁定单价并支持对公合同开票 | B 端企业 | 赠金不可提现、不可开具发票；退款按原价重算已用资源 |

---

## 5. 层间协同接口契约（Layer 3 $\rightarrow$ Layer 2 $\rightarrow$ Layer 1）

研发团队实现 `ai.paratera.com` 新平台后端时，**严格遵守只调用 Layer 2 `kp-hub` REST API（不直连 K8s APIServer）**的原则，核心交互如下：

```mermaid
sequenceDiagram
    participant U as 用户 (ai.paratera.com)
    participant L3 as Layer 3 并行商业后端<br/>(账号/计费/活动/门户)
    participant L2 as Layer 2 KubePort Hub<br/>(kp-hub --mode=fleet)
    participant L1 as Layer 1 算力集群<br/>(charts/kp-cluster)

    U->>L3: 1. 创建 DevBox (选宁夏 H800 + 项目标签)
    L3->>L3: 校验实名状态 + 余额/授信 > 0 + 生成 order_id
    L3->>L2: POST /v1/workspaces/{ws}/devboxes<br/>(Idempotency-Key + externalLabels:{order_id,project,uid})
    L2->>L1: 路由至宁夏集群创建 DevBox CR (透传 annotations)
    L1-->>L2: PodScheduled 就绪 & 返回 SSH 坐标
    L2-->>L3: 201 Created + 实例状态
    L3-->>U: 展示运行中 + 签发 15m STS 终端直连

    loop 每 5 分钟增量计费对账
        L3->>L2: GET /v1/tenants/{tenant}/meteringRecords?page_token={cursor}
        L2-->>L3: 返回纯物理用量切片 (Quantity, UsageSeconds, externalLabels)
        L3->>L3: 乘以刊例价/折扣/算力券 -> 复式记账扣款<br/>(若 diagnosisCode=NODE_GPU_HARDWARE_FAULT 则自动免单)
    end

    Note over L3,L1: 当用户余额 <= 0 且 24h 宽限期满
    L3->>L2: POST /v1/tenants/{tenant}:suspend {"reason":"arrearage"}
    L2->>L1: Workspace.Spec.Suspend=true (ResourceQuota pods=0, 保留存储)
    L1-->>L2: 存量计算停机，存储盘 100% 完好
```

---

## 6. 非功能需求与产品核心指标（KPI）

### 6.1 非功能需求（SLA & 安全合规）

- **计费准确性**：`100%` 零漏单、零重算（依托底层 Pod `Finalizer` 结清钩子 + 幂等主键 + T+1 日终平账任务，任何差额超过 ¥0.01 自动触发告警）；
- **控制面可用性**：`ai.paratera.com` 门户与 Layer 2 Hub 控制面 SLA $\ge 99.95\%$；大带宽数据面（SSH、推理、文件传输、日志流）走边缘 STS 直连，单集群故障不影响其他算力区；
- **安全与合规**：满足等保三级要求；所有用户密码/AK/SK 密文存储；操作审计日志留存 $\ge 180$ 天；挖矿行为检测（异常显存/功耗特征与矿池外联阻断）触发自动冻结。

### 6.2 北极星指标与分阶段考核目标

| 指标维度 | 核心指标 | V1.0 上线后 90 天目标 |
| :--- | :--- | :--- |
| **C 端增长与转化** | 注册实名 $\rightarrow$ 首次成功拉起 DevBox 转化率 | $\ge 45\%$（纯 CPU 低门槛 + 高校券驱动） |
| **C 端留存** | 7 日次周活跃复开率（关机后二次开机或提交训练） | $\ge 38\%$ |
| **B 端企业落地** | 签约企业空间数 & 活跃企业平均月消耗 | $\ge 50$ 家活跃企业团队 |
| **资源与计费健康度** | 全网 GPU 有效利用率 / 欠费坏账率 | 利用率提升 $+15\%$ / 坏账率 $< 0.1\%$ |
| **口碑与可靠性** | 硬件故障自动赔付覆盖率 / 计费客诉率 | 自动赔付 $\ge 95\%$ / 计费客诉 $< 0.05\%$ |

---

## 7. 迭代路线图（Roadmap）

| 阶段 | 时间窗口 | 核心交付内容 |
| :--- | :--- | :--- |
| **Phase 1（MVP · V1.0）** | `M1 – M2` | 接入 `ai.paratera.com` 统一登录/实名/充值开票；上线 C 端 + 企业多 Workspace、跨区 Startable 库存、DevBox（含跨池改配与快照转镜像）、TrainJob（含故障归因与自动赔付）、复式账本与欠费冻结闭环、高校认证与新人算力券。 |
| **Phase 2（V1.1 商业增强）** | `M3 – M4` | 上线 InferService（金丝雀切流 + 缩容至 0 + 对接 MaaS）、闲时阶梯计费包、企业子部门预算硬上限与企微/钉钉告警、免开机流式文件传输与公共大模型热更新目录。 |
| **Phase 3（V2.0 生态扩展 · 按需决策）** | `M5+` | 基于 Layer 2 已就绪的 `WHOLESALE`/`SUB_TENANT`/`customDomain` 能力，视公司渠道战略决定是否开启**生态渠道分销、外部合作伙伴 OEM 白标**，以及实验性 `RLJob` / Agent `Sandbox` 商业化。 |
