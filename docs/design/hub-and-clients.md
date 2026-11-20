# 统一 API 网关、高速数据读平面与客户端架构设计（`hub/` & `cli/` & `web/`）

- **集群注册 API Group**：`cluster.scclabs.dev/v1alpha1`（`ManagedCluster`）
- **核心组件**：`cmd/kp-hub`（统一控制/数据 API 网关与内嵌控制台宿主）、`cmd/kp-cluster-agent`（算力集群反向隧道代理）、`web/`（React 控制台）、`cli/`（`cmd/kpctl` 命令行与内置 MCP Server）
- **核心架构定位（标准第三方推荐集成入口）**：
  - **推荐 90% 的第三方业务与平台研发团队直接对接 `kp-hub` 接口**，以单一认证体系、一套标准 REST / ConnectRPC / OpenAPI 契约同时获得**多集群算力编排、旁路 `kube-apiserver` 的高频可观测性查询，以及基于数据库的毫秒级计量聚合**；
  - `kp-hub` 自身兼顾开箱即用的独立全栈部署与演示，同时严守**“零算力编排状态机、零商业产品计费策略”**的纯净边界。

## 1. CQRS 架构定位：为什么推荐第三方对接 `kp-hub` 而非裸调 K8s CRD？

在云原生 AI 基础设施中，“写控制命令”与“读高频遥测/海量账单”具有截然相反的物理负载特征：
- **控制面编排（Command / Control）**是低频、强一致的状态机调谐，天然适合下沉在各算力集群的 Kubernetes APIServer（etcd）与自治 Operator 中执行；
- **可观测性查询（Logs & Metrics）与历史计量聚合（Metering OLAP）**则是高并发、大吞吐、跨时间窗与跨集群的范围扫描负载。若让第三方业务系统直接调 K8s APIServer，不仅需要自行维护多集群 KubeConfig 与跨机房网络穿透，还会打满 `kube-apiserver` 并发队列并撑爆 etcd 存储容量。

因此，`kp-hub` 按 **CQRS（命令查询职责分离）** 原则承担**统一 API 入口与高速读聚合平面**，而将底层容器编排完全委托给算力集群侧的 Kubernetes Operator：

1. **编排控制面无状态透传（编译期 `depguard` 静态隔离）**：`hub/` 严禁 `import modules/*`，不在中心数据库复制任何工作负载期望态；所有资源增删改请求通过 `pkg/kinds` 注册表与 Kubernetes User Impersonation 请求头（`Impersonate-User` / `Impersonate-Group`）直达目标集群 APIServer，由集群本地 RBAC 裁决权限。
2. **可观测性高频读平面旁路加速**：`kp-hub` 校验调用者租户身份后，绕过 `kube-apiserver`，经由专线或 mTLS 反向隧道直连目标集群的 `kp-o11y-gateway`（对接 [VictoriaMetrics](https://docs.victoriametrics.com/victoriametrics/cluster-victoriametrics/) 与 [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/)），以高吞吐流式返回多 Rank 日志与 GPU/LLM 监控曲线。
3. **计量数据持久化归档与亚秒级聚合**：内置 `Metering Ingestor` 将各算力集群已封存的 `UsageRecord` Outbox CR 幂等归档至 PostgreSQL / ClickHouse 数据库，对外暴露毫秒级多维分组统计与对账分页接口（且数据库仅存储客观物理用量事实，绝不耦合免费额度、套餐或余额扣费等产品侧逻辑）。

```mermaid
graph TB
    subgraph "第三方集成方与自有客户端 (统一对接 kp-hub)"
        ThirdParty["第三方业务平台 / 商业云后端<br/>(推荐主集成入口: REST / ConnectRPC)"]
        WebUI["Web 控制台 (React, 内嵌于 kp-hub)"]
        KPCTL["kpctl CLI + 内置 MCP Server (AI Agent)"]
    end

    subgraph "中心统一网关与高速读平面 (kp-hub)"
        Auth["统一认证层 (Fail-Closed)<br/>API Key (kp_sk_*) / bcrypt 账密 / OIDC"]
        InvCache["跨集群实时可启动槽位缓存<br/>(InstanceType + ResourcePool Informers)"]
        CtrlRelay["1. 编排控制转发层<br/>(无状态 CRD 映射 + K8s Impersonation)"]
        O11yRelay["2. 可观测流式转发层<br/>(旁路 APIServer 高并发日志/指标)"]
        MeterSvc["3. 计量归档与聚合引擎<br/>(Outbox 增量同步 + SQL 多维聚合)"]
        MeterDB[("PostgreSQL / ClickHouse<br/>客观物理计量归档库")]
        MeterSvc --> MeterDB
    end

    subgraph "算力集群 AZ-1..N (Direct 专线 或 mTLS Tunnel 反向接入)"
        K8sAPI["K8s APIServer + KubePort Operators<br/>(*.scclabs.dev 自治编排与 72h 计量 Outbox)"]
        O11yGW["kp-o11y-gateway<br/>(VictoriaMetrics + VictoriaLogs 租户沙箱查询)"]
    end

    ThirdParty & WebUI & KPCTL --> Auth
    Auth --> InvCache & CtrlRelay & O11yRelay & MeterSvc
    CtrlRelay -->|低频声明式读写 + Impersonate| K8sAPI
    K8sAPI -.增量同步 Sealed UsageRecord.-> MeterSvc
    O11yRelay == "高吞吐流式/范围查询 (零 etcd 压力)" ==> O11yGW
```

## 2. 面向第三方团队的三大标准接口矩阵

`kp-hub` 同时提供语义化 **RESTful JSON/Stream API**（自动导出 `/api/v1/openapi.json` OpenAPI 3.1 规范）与强类型 **ConnectRPC（兼容 gRPC / Protobuf）** 接口：

| 接口平面 | 标准路径前缀 | 核心能力与协议特性 |
| :--- | :--- | :--- |
| **1. 多集群库存与算力编排接口** | `/api/v1/clusters/*`<br>`/api/v1/{kind}/*`<br>`/api/v1/rpc/*` | • 跨可用区查询物理节点离散可启动槽位数（`/clusters/{c}/inventory`、`/fleet/inventory`）<br>• 统一管理 `Workspace`、`DevBox`、`TrainJob`、`InferService`、`ImageBuild`、`ModelVersion`、`DatasetVersion` 及实验性 `RLJob` / `SandboxClaim`<br>• 在线流式传输共享并行卷文件（`/volumes/{v}/fs/{ls,cat,put}`） |
| **2. 高频可观测性查询接口** | `/api/v1/o11y/v1/workspaces/{ws}/*`<br>`/api/v1/clusters/{c}/o11y/v1/...` | • 实时与已终止历史轮次日志流（支持按 `rank`、`role`、`attempt`、`grep` 过滤，输出纯文本或 NDJSON/SSE）<br>• 标准化硬件与推理引擎指标序列（GPU SM/Tensor/HBM、RDMA、LLM `TTFT`/`ITL`/`KV-Cache`/排队深度）<br>• 节点硬件故障脱敏归因诊断（`/diagnostics`）及强制注入租户标签的原生 PromQL / LogsQL 兼容接口（可直接挂载第三方 Grafana） |
| **3. 数据库级计量聚合接口** | `/api/v1/metering/summary`<br>`/api/v1/metering/records`<br>`/api/v1/metering/realtime` | • 基于 PostgreSQL / ClickHouse 索引实现跨集群、跨月度、按租户/资源池/规格/负载类型的亚秒级精确汇总与游标分页对账导出 |

> **底层内核直连通道保留**：对于约 10% 已拥有自研多集群 K8s 管控底座、全局监控联邦与独立计费数仓的基础设施团队，仍可选择不部署 `kp-hub`（或通过 `/k8s/clusters/{c}/*` 原生代理），仅在算力集群部署 `charts/kp-cluster` 直接消费 CRD。

## 3. 多集群双模连接拓扑（`Direct` 与 `Tunnel`）

1. **`Direct` 专线直连模式**：适用于中心网关与算力集群内网路由可达场景，通过最小权限 Impersonation KubeConfig 与内部观测网关地址直接通信（强制禁止回退使用 `kp-hub` 自身 Pod ServiceAccount）。
2. **`Tunnel` mTLS 反向隧道模式（零入站防火墙端口暴露）**：
   - 算力集群内 `kp-cluster-agent` 凭一次性 Bootstrap Token 在本地生成私钥，仅发送 CSR 换取绑定集群名 SAN 的客户端证书，在 `:9443` 端口经 ALPN 建立 HTTP/2（`h2`）或 `yamux` 多路复用长连接；
   - 同一条反向隧道同时安全承载低频 APIServer 控制请求与高频 `kp-o11y-gateway` 可观测查询流，算力机房防火墙无需开放任何入站端口。

## 4. `kpctl` 客户端（Human + AI Agent 双原生）与内嵌控制台

1. **机器友好的确定性 CLI**：在管道或 `KP_AGENT=1` 下自动关闭交互与 ANSI 色彩，统一返回 `{"code","message","hint","retryable"}` 自愈错误（可重试错误退出码 `75`），支持 `kpctl schema {kind}`、`--help-json`、`--wait` 与 `--idempotency-key`。
2. **内置标准 MCP Server（`kpctl mcp serve`）**：一键向 Claude Code、Cursor、Codex 暴露容量探测、开发机/训练/推理编排、日志检索与高信噪比指标/故障诊断快照工具。
3. **内嵌式 Web 控制台（`web/`）**：编译期内嵌至 `kp-hub` 单一二进制，开箱展示跨可用区资源拓扑、工作负载实时日志与 GPU/LLM 监控面板。
