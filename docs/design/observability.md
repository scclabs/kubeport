# 可观测性子模块架构与接口设计规划（`modules/observability` & `kp-o11y-gateway`）

- **规划 API Group / Version**：`o11y.scclabs.dev/v1alpha1`
- **协同数据面组件**：[NVIDIA DCGM Exporter](https://docs.nvidia.com/datacenter/cloud-native/gpu-telemetry/latest/dcgm-exporter.html)、[VictoriaMetrics](https://docs.victoriametrics.com/victoriametrics/cluster-victoriametrics/)（兼容 Prometheus）、[VictoriaLogs](https://docs.victoriametrics.com/victorialogs/) + [vlagent](https://docs.victoriametrics.com/victorialogs/vlagent/)（兼容 Loki）、`kp-o11y-gateway`（基于 [prom-label-proxy `injectproxy`](https://pkg.go.dev/github.com/prometheus-community/prom-label-proxy/injectproxy) 思想的租户语法树重写网关）
- **参考与设计原则**：提炼 [算力牛 AIStudio](https://docs.neogpu.com/ai-studio/) 在[开发机](https://docs.neogpu.com/ai-studio/dev-instance/)、训练任务与[推理服务](https://docs.neogpu.com/ai-studio/inference/)中的伴随式观测体验，严格遵循第一性原理：**高频遥测绝不进 etcd、查询流量旁路 `kube-apiserver`、统一经由 `kp-hub` 对第三方平台与终端提供租户级强隔离接口**。

## 1. 背景痛点与第一性原理边界

### 1.1 现有实现（`hub/stream.go`）的三大能力盲区

当前代码库仅通过 Kubernetes Kubelet `Pods().GetLogs` 流式拉取单个活跃 Pod 的标准输出，在大规模训推生产场景中存在三项结构性缺失：
1. **实例销毁即失明（无历史归档与重试代数）**：一旦 `DevBox` 挂起释放算力、`InferService` 缩容/崩溃重启，或 `TrainJob` 运行结束回收 Pod，Kubelet 本地容器日志立即消失，无法回溯崩溃前的 `OOM` 或 `NCCL` 报错栈。
2. **多节点与异构角色寻址缺失**：64 节点 `TrainJob`、跨节点分片 `InferService` 以及包含 `Rollout + Env + Trainer` 三角色池的 `RLJob`，无法按 `rank`、角色或故障恢复轮次（`attempt`）精准检索或跨节点 `grep` 聚合。
3. **缺少加速卡硬件与推理引擎专项指标**：既无租户隔离的 GPU SM/Tensor Core/HBM/RDMA 时序曲线，也未打通大模型推理引擎核心队列与延迟指标，导致 `InferService.spec.autoscaling` 声明的 `gpu-cache`、`queue-depth` 缺乏底层指标源支撑。

### 1.2 两条核心系统铁律

1. **高频遥测绝不触碰 Kubernetes etcd 与 `kube-apiserver`**：监控面板每次刷新并发触发十余条时间序列范围查询与流式日志连接。若通过 CRD 存储或经由 `kube-apiserver` Service Proxy 转发，高并发查询会挤占 APIServer 的优先级与公平性（APF）队列配额，干扰核心 Operator 选主与状态调谐。因此，**采集配置走低频 CRD，而查询数据流必须由 `kp-hub` 旁路 `kube-apiserver` 直连集群侧 `kp-o11y-gateway`**。
2. **以工作负载为中心（Workload-Centric）的四维信号收敛**：算法工程师与第三方业务平台关心的不是底层节点 IP 或裸容器 ID，而是绑定在具体 `(workspace, workloadKind, workloadName)` 上的四类正交信号。

```mermaid
graph TB
    subgraph "调用方 (推荐统一对接 kp-hub)"
        ThirdParty["第三方业务平台 / 自研控制台"]
        Grafana["租户 Grafana / 自定义大盘"]
        CLI["kpctl top / logs / diagnose + MCP Agent"]
    end

    Hub["kp-hub 统一 API 与读聚合网关<br/>身份认证 · Workspace 授权校验 · 跨集群路由"]
    ThirdParty & Grafana & CLI --> Hub

    subgraph "算力集群可观测数据面 (旁路 kube-apiserver)"
        O11yGW["kp-o11y-gateway (无状态查询网关)<br/>强制注入 namespace={ws} AST 约束 + 指标语义归一化"]
        VM["VictoriaMetrics / Prometheus<br/>硬件与引擎时序指标库"]
        VL["VictoriaLogs / Loki<br/>全生命周期容器归档日志库"]
        Kubelet["Kubelet 容器流 (0ms 实时 tail 可选直连)"]
        O11yGW --> VM & VL & Kubelet
    end

    subgraph "算力集群采集与控制面 (modules/observability)"
        Op["Observability Reconciler<br/>(o11y.scclabs.dev/v1alpha1)"]
        Agents["DCGM Exporter + cAdvisor + vlagent + vLLM /metrics<br/>(自动注入 workspace / workload-kind / rank 标签)"]
        Op -.渲染 Scrape 与告警规则.-> Agents & VM
        Agents -->|高频批量写入| VM & VL
    end

    Hub == "专线 Direct 或 mTLS Tunnel 数据流通道" ==> O11yGW
```

## 2. 面向计算负载的四维可观测信号设计

| 信号维度 | 数据采集源与标签关联机制 | 面向计算负载暴露的核心能力与指标语义 |
| :--- | :--- | :--- |
| **1. 双态结构化日志（实时流 + 历史归档）** | [vlagent](https://docs.victoriametrics.com/victorialogs/vlagent/) 采集节点容器日志写入 [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/)，自动提取 Pod 标签 `workspace.scclabs.dev/name`、`kubeport.scclabs.dev/workload-kind`、节点序号 `rank` 与容器重启计数 `attempt` | • 运行态 `follow=true` 低延迟实时跟踪<br>• 已终止（Terminated）、已挂起或容错重跑历史轮次（`attempt=1..N`）日志持久化回溯<br>• 多机 `TrainJob` / `RLJob` 按 `rank`、`role` 过滤及跨节点服务端流式 `grep` |
| **2. 物理硬件与通信网络指标（Silicon & Fabric）** | cAdvisor + [NVIDIA DCGM Exporter](https://docs.nvidia.com/datacenter/cloud-native/gpu-telemetry/latest/dcgm-exporter.html)（通过 Kubelet `pod-resources` 绑定至业务 Pod）+ RDMA 网卡计数器 | • 容器基础：CPU 利用率、CFS 节流率、内存 WorkingSet、系统盘与并行存储读写吞吐<br>• [DCGM 核心指标](https://docs.nvidia.com/datacenter/dcgm/latest/reference/dcgm-exporter-metrics.html)：GPU SM 活跃度、Tensor Core 活跃比例（`PROF_PIPE_TENSOR_ACTIVE`，精准区分真计算与空转）、HBM 已用/总显存、功耗与温度降频、NVLink 与 RoCE RDMA 收发带宽<br>• **多机偏斜度（Straggler Skew）**：计算同一 `TrainJob` 各 Rank 间 Tensor 活跃度极差，快速定位拖慢全局集合通信的慢节点 |
| **3. 推理与训练引擎专项指标（Engine Semantics）** | `ObservabilityReconciler` 为运行态 `InferService` / `RLJob` 自动渲染抓取规则，采集 [vLLM `/metrics`](https://docs.vllm.ai/en/latest/design/metrics/) / SGLang 端点（参考 [llm-d 模型服务指标规范](https://llm-d.ai/docs/operations/observability/model-server-metrics)） | • **LLM 推理业务监控**：首字延迟 `TTFT`（p50/p95/p99）、逐输出延迟 `ITL` / `TPOT`、正在运行请求数 `num_requests_running`、排队等待深度 `num_requests_waiting`、KV-Cache 占用率 `kv_cache_usage_perc`、Prefix Cache 命中率与显存不足抢占重算计数 `num_preemptions_total`<br>• **训练可视化协同**：支持为指定了共享卷日志目录的 `TrainJob` / `DevBox` 按需挂载只读 TensorBoard 视图 |
| **4. 生命周期事件与节点硬件故障脱敏归因** | Kubernetes `Event` Informer + 节点健康监控（GPU Xid / ECC / NVLink / RDMA Link 状态指标）按时间窗口与 `nodeName` 关联 | • 完整串联“入队等待 → 分配节点 → 拉取镜像 → 健康探针就绪 → 抢占/退出”生命周期事件流<br>• **基础设施 vs. 用户代码定责**：若 Pod 运行区间内宿主机发生致命硬件异常（如 Xid 79 掉卡、双比特 ECC 错误、RoCE 断链），自动生成**脱敏硬件故障归因记录**（隐藏宿主机内网敏感信息与邻租户信息），明确告知用户崩溃源于底层硬件而非业务代码 Bug |

## 3. 三层混合接口形态设计规范

### 3.1 第一层：集群控制面声明式 CRD（`o11y.scclabs.dev/v1alpha1` — 仅承载低频配置）

1. **`ObservabilityConfig`（Cluster-Scoped，运维配置）**：
   - 声明集群本地 `metricsEndpoint`（VictoriaMetrics / Prometheus 地址）、`logsEndpoint`（VictoriaLogs / Loki 地址）、默认查询超时时间、历史日志保留天数，以及是否自动为工作负载派生抓取对象（`VMServiceScrape` / `PodMonitor`）。
2. **`AlertRule`（Namespaced，租户级告警与 Webhook 订阅）**：
   - 允许租户或上层平台在工作空间内声明针对计算负载的阈值规则（例如：`TrainJob` GPU Tensor 活跃度连续 `30m` 低于 `5%` 疑似通信卡死、`InferService` `TTFT p95` 超过 `2s` 或 `KV-Cache` 超过 `90%`、工作负载发生 `OOMKilled` 或硬件故障重调度）及通知回调 Webhook；
   - **安全编译铁律**：`AlertRuleReconciler` 将其编译为底层 `VMRule` / `PrometheusRule` 时，强制在每条表达式上硬编码覆盖 `namespace="{workspace}"`，从根源阻断构造恶意规则探测其他租户指标。
3. **工作负载内联可选字段（`spec.telemetry`）**：
   - 在 `InferService`、`TrainJob`、`RLJob` 上提供可选的 `metricsPort` / `metricsPath` 覆盖与 `tensorboardLogDir` 声明；同时由控制器配合 `NetworkPolicy` 限制引擎 `/metrics` 端口仅允许 `kubeport-system` 与监控命名空间抓取，防止未鉴权指标端点对横向网络暴露。

### 3.2 第二层：`kp-hub` 与 `kp-o11y-gateway` 双模查询接口（面向第三方平台与控制台的主力契约）

`kp-hub` 对第三方平台暴露统一前缀 `/api/v1/clusters/{cluster}/o11y/v1/...`（当请求头携带 `X-Kubeport-Cluster` 或单集群环境时简写为 `/api/v1/o11y/v1/...`），转发至目标集群 `kp-o11y-gateway` 执行双模式服务：

#### 模式 A：语义化工作负载观测接口（覆盖 90% 平台研发与 UI 集成，彻底屏蔽底层引擎指标名变动）

| HTTP 端点 / ConnectRPC 方法 | 核心查询参数 | 返回格式与设计考量 |
| :--- | :--- | :--- |
| `GET /o11y/v1/workspaces/{ws}/workloads/{kind}/{name}/logs` | `follow`、`rank`（`0` \| `all`）、`role`（`trainer` \| `rollout` \| `env`）、`attempt`（`latest` \| 历史轮次号）、`grep`、`since`、`until`、`limit` | • `Accept: text/plain`：纯文本流，向后兼容 CLI 管道<br>• `Accept: application/x-ndjson` 或 `text/event-stream`：输出 `{"ts","pod","rank","attempt","stream","msg"}` 结构化行，支持前端多节点着色与无限滚动加载 |
| `GET /o11y/v1/workspaces/{ws}/workloads/{kind}/{name}/metrics` | `profile`（`overview` \| `gpu` \| `rdma` \| `llm` \| `storage`）、`start`、`end`、`step`、`groupBy`（`pod` \| `gpu` \| `rank`） | 返回统一标准化的指标键名序列（如 `gpu.sm_active_ratio`、`gpu.tensor_active_ratio`、`gpu.hbm_used_bytes`、`llm.ttft_p95_seconds`、`llm.itl_p95_seconds`、`llm.kv_cache_used_ratio`、`llm.requests_waiting`），业务方无需随 vLLM / SGLang 版本升级修改查询代码；同时直接驱动集群内 `InferService` 自动扩缩容 |
| `GET /o11y/v1/workspaces/{ws}/workloads/{kind}/{name}/diagnostics` | `includeLogTail=true`、`window=30m` | 聚合返回：生命周期 `events[]`、容器退出状态与 `oomKilled` 标记、跨节点算力偏斜度 `stragglerRanks[]`、脱敏节点硬件故障 `hardwareAnomalies[]` 及最近异常日志摘要 |

#### 模式 B：租户沙箱化原生查询透传接口（覆盖 10% 自定义 Grafana 大盘与深度根因分析）

- **Prometheus HTTP API 兼容只读接口**：
  - 路径：`GET|POST /o11y/v1/workspaces/{ws}/prometheus/api/v1/{query,query_range,series,labels}`
  - 隔离机制：网关解析 PromQL 抽象语法树（参考 [prom-label-proxy](https://github.com/prometheus-community/prom-label-proxy) 机制），对所有选择器强制注入精确匹配 `namespace="{ws}"`，剥离宿主机敏感内部标签后返回标准 Prometheus JSON，可直接作为租户级 Grafana Prometheus Data Source 接入。
- **LogsQL / LogQL 受限查询接口**：
  - 路径：`POST /o11y/v1/workspaces/{ws}/logs/query`
  - 隔离机制：服务端强制前置拼接命名空间流过滤器，确保任何管道统计与关键字检索严格限制在当前已授权工作空间内。

### 3.3 第三层：`kpctl` 终端与 AI Agent MCP 高信噪比诊断契约

为避免 AI Agent 在自动排障时拉取数万个原始时序点撑爆上下文窗口，客户端侧专门提供预聚合诊断原语：
- **CLI 命令规划**：
  - `kpctl <kind> logs <name> [--rank N] [--attempt prev] [--grep PATTERN] [-f]`
  - `kpctl top <kind> [name] [--by-gpu | --by-rank]`
  - `kpctl diagnose <kind>/<name> [-o json]`
- **MCP 工具扩展（`kpctl mcp serve`）**：
  - `kp_workload_metrics_summary`：输入负载坐标与时间窗，仅返回各核心指标的 `min / avg / p95 / max` 分位数及异常节点列表；
  - `kp_workload_diagnose`：单次调用输出结构化根因分类（如 `USER_CODE_OOM`、`NCCL_STRAGGLER_HANG`、`NODE_GPU_HARDWARE_FAULT`、`IMAGE_PULL_ERROR`）与下一步修复建议。
