# 推理服务模块详细架构设计（`modules/infer`）

- **API Group / Version**：`infer.scclabs.dev/v1alpha1`
- **前身子项目与原始设计来源**：全量合入并极简重构自 `wutz/inferpilot` 原始架构规范与平台 PRD v3.0 推理服务全套能力矩阵（含“镜像 + 共享存储权重”一键上线、单机与跨节点分布式推理、三种内外网访问鉴权模式、自动滚动与手动分批控制升级、单实例/批量重建与指定实例缩容、手动/定时缩至 0/指标自动扩缩容、一键克隆，以及基于 [llm-d](https://llm-d.ai/docs/architecture) 的 KV-Cache 前缀路由与可选 Prefill/Decode 分离）
- **底层生态协同**：[LeaderWorkerSet (`leaderworkerset.x-k8s.io/v1`)](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/)、[llm-d 分布式推理架构](https://llm-d.ai/docs/architecture)、[Gateway API (`HTTPRoute`)](https://gateway-api.sigs.k8s.io/reference/api-types/httproute/)、[vLLM](https://docs.vllm.ai/) / SGLang / NVIDIA Triton
- **模块定位**：当前核心交付计算模块之一（随 `kp-operator-workload` 或 `kp-all-in-one` 运行），在砍掉 Knative / Istio 等沉重强绑定依赖的前提下，用一套确定性有序实例控制面覆盖从 0 卡轻量服务、单机多卡在线推理到跨机超大参数 MoE 分布式推理的生产全生命周期。

## 1. 第一性原理推导与三层渐进式架构

在线大模型推理与普通无状态微服务存在四个本质物理差异：(1) **冷启动长达数分钟**（加载百 GB 权重 + CUDA Graph 编译）；(2) **超大模型显存跨物理机边界**（单副本需多台 8 卡节点原子协同）；(3) **SSE 流式输出长连接**（暴力杀 Pod 会截断正在生成的回答）；(4) **KV-Cache 状态亲和与 Prefill/Decode 计算访存异构**。

`modules/infer` 采用**渐进式按需复杂度（Progressive Complexity）**设计——单机场景零第三方 CRD 依赖开箱即跑，跨机与前缀感知场景按需平滑激活：

```mermaid
graph TD
    Caller["调用方:<br/>1. 集群内网直连<br/>2. 外网 OpenAI SDK (Bearer API Key)<br/>3. 浏览器公网 Web UI (账号会话保护)"] --> GW["七层 Gateway (HTTPRoute)<br/>API Key / forwardAuth 鉴权<br/>Stable/Canary 双后端权重切分"]

    GW --> StableSvc["{svc}-stable Service"]
    GW --> CanarySvc["{svc}-canary Service"]
    GW -.L2 高阶激活.-> EPP["llm-d EndpointPicker<br/>(KV-Cache 前缀感知路由 / P-D 调度)"]

    subgraph "严格互斥的三类底层计算编排路径 (InferServiceReconciler)"
        ModeA["模式 A: 单机有序实例集 (默认零外部依赖)<br/>Pods: {svc}-0 .. {svc}-{N-1}<br/>支持手动分批升级、指定序号重建与指定序号缩容"]
        ModeB["模式 B: 跨节点张量/流水线分片 (spec.distributed)<br/>LeaderWorkerSet (1 Leader + W Workers 原子副本组)<br/>任意节点故障整副本组原子重建"]
        ModeC["模式 C: Prefill / Decode 分离池 (spec.disaggregated)<br/>独立 Prefill 算力密集池 + Decode 显存带宽池<br/>经高速 RDMA 传输 KV-Cache"]
    end

    StableSvc & CanarySvc --> ModeA & ModeB
    EPP --> ModeA & ModeB & ModeC
```

## 2. 源码目录布局与纯函数分层契约

```text
apis/infer/v1alpha1/
  types.go                        # InferService, RolloutSpec, AutoscalingSpec, DistributedSpec, DisaggregatedSpec
modules/infer/
  AGENTS.md
  pkg/inferpack/
    standalone.go                 # 纯函数: 单机有序副本 Pod 渲染 (30m StartupProbe + preStop 排空 + 50% RAM dshm)
    lws.go                        # 纯函数: LeaderWorkerSet 完整双模板渲染 (含模型卷、RDMA 与 LWS 拓扑变量)
    disaggregated.go              # 纯函数: llm-d Prefill / Decode 分离角色池与 KV-Cache 路由配置渲染
    rollout.go                    # 纯函数: 自动滚动 vs 手动分批状态机、maxSurge/maxUnavailable 预算计算、指定序号缩容排序
    autoscaler.go                 # 纯函数: 5 字段标准 Cron 时间窗求值器 (支持缩至 0) + 指标防抖冷却窗口计算
    exposure.go                   # 纯函数: Stable/Canary/Headless Services 与三模访问鉴权 HTTPRoute 渲染
  controller/
    inferservice_controller.go    # 互斥编排单机/LWS/分离模式、分批灰度推进、实例级运维指令执行与状态回写
```

## 3. 完整 CRD Schema 字典契约（`infer.scclabs.dev/v1alpha1`）

| 字段路径 | 类型 | 默认值 / 校验规则 | 语义与调谐契约 |
| :--- | :--- | :--- | :--- |
| `spec.workspace` / `resourcePool` | `string` | 必填 | 租户空间与在线推理资源池（支持专属池、Spot 池及 `gpu: 0` 纯 CPU 池） |
| `spec.instanceType` | `string` | 必填 | 单副本（或 LWS 单节点）硬件规格 |
| `spec.engine` | `string` | `vllm\|sglang\|triton\|custom` | 推理引擎预设（自动对齐健康检查端点 `/health`、Prometheus 指标路径 `/metrics` 与优雅退出信号） |
| `spec.image` / `command[]` / `args[]` | `string` / `[]string` | 必填 | 推理镜像（校验 `Scopes` 含 `inference` 且 `Inspection.Compatible == true`）与模型启动参数 |
| `spec.modelVersion` / `volumes[]` | `string` / 数组 | 7 类卷全对称支持 | 一键只读挂载 `SharedVolume` 中的训练产出目录、`ModelVersion` 或 `PublicData` 基座权重 |
| `spec.replicas` | `int32` | `1`（`Min=0, Max=256`） | 期望服务实例数（**支持显式设为 `0` 彻底释放全部 GPU**） |
| `spec.port` | `int32` | `8000` | 容器监听的 HTTP / OpenAI 兼容服务端口 |
| `spec.accessModes` | `InferAccessSpec` | 默认仅 `internal: true` | **三种访问控制开关**（支持在线升级动态启停）：`internal`（集群内网直连）、`externalAPI`（API Key 保护的公网 OpenAI 兼容端点）、`externalWebUI`（平台账号登录态保护的公网 Web UI） |
| `spec.distributed` | `*DistributedSpec` | 与 `disaggregated` 互斥 | 跨节点分布式单副本配置：`nodesPerReplica`（如 `2` 机 16 卡）、`rdma: true`，底层互斥编排 [LeaderWorkerSet](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) |
| `spec.disaggregated` | `*DisaggregatedSpec` | 可选高阶模式 | 对接 [llm-d](https://llm-d.ai/docs/architecture) Prefill/Decode 分离：`prefill{replicas, instanceType}` + `decode{replicas, instanceType}` + `kvConnector`（RDMA / NIXL） |
| `spec.prefixCacheRouting` | `bool` | `false` | 是否启用 `llm-d` KV-Cache 前缀与负载感知智能路由 |
| `spec.rollout` | `RolloutSpec` | 默认自动滚动 | **精细化升级控制**：`strategy: RollingUpdate\|Canary`、`mode: Auto\|ManualBatch`（手动分批暂停门控）、`maxSurge`（默认 `1`）、`maxUnavailable`（默认 `0` 或 `1`）、`batchSize`、`paused: bool`、`canaryReplicas`、`canaryTrafficPercent` |
| `spec.instanceOps` | `*InstanceOpsSpec` | 一次性运维指令槽 | **指定实例级精细化运维**：`scaleInInstances[]`（缩容时优先精确摘除指定的实例名/序号而非盲删末尾序号）、`recreateInstances[]`（单实例或跨页勾选批量原地重建） |
| `spec.autoscaling` | `*AutoscalingSpec` | 可选 | **三模扩缩容**：`minReplicas`（支持 `0`）、`maxReplicas`、`targetRequestsWaiting` / `targetKVCacheUsagePercent` / `targetTTFTMs`、`scaleUpWindowSeconds: 30`、`scaleDownStabilizationSeconds: 600`，以及 `cronSchedules[]`（如夜间低谷定时将目标实例数缩至 `0`，早高峰提前唤醒） |
| `status.phase` | `string` | `ScaledToZero\|Pending\|Initializing\|Running\|Updating\|PausedRollout\|Degraded\|Failed` | 八态服务生命周期状态 |
| `status.currentRevision` / `targetRevision` | `string` | Pod 模板哈希摘要 | 精确标识当前稳定版本与正在推进的新版本 |
| `status.instances[]` | `[]InferInstanceStatus` | 逐实例明细视图 | 每台实例的 `name`、`ordinal`、`revision`（直观标记**历史旧版本** vs **当前最新版本**）、`phase`、`ready`、`nodeName` |
| `status.endpoints` | `InferEndpoints` | 内外网完整调用地址 | 分别输出 `internalURL`、`externalAPIURL` 与 `externalWebUIURL` |

## 4. 核心控制面与数据面机制详解

### 4.1 可控分批升级、版本标记与指定实例缩容算法（`pkg/inferpack/rollout.go`）

彻底修复早期原型“升级瞬间全量删除旧副本引发 100% 断流”的问题，并完整落地 PRD v3.0 企业级精细化实例运维能力：

```mermaid
stateDiagram-v2
    Running --> Updating: 修改镜像 / 启动参数 / 规格 (targetRevision != currentRevision)
    state Updating {
        [*] --> SurgeOrReplace: 计算可用预算 (readyTotal >= max(1, desired - maxUnavailable))
        SurgeOrReplace --> WaitNewReady: 按 maxSurge 先扩新实例 或 在预算内逐台替换旧序号实例
        WaitNewReady --> CheckBatchGate: 新实例通过 30m StartupProbe + ReadinessProbe
        CheckBatchGate --> PausedBatch: mode == ManualBatch 且已完成当前批次 batchSize 台
        PausedBatch --> SurgeOrReplace: 用户点击「继续下一批」或「继续全量升级」
        CheckBatchGate --> SurgeOrReplace: mode == Auto 且仍有历史版本实例待升级
    }
    Updating --> Running: 全部实例 revision == targetRevision 且 Ready，更新 currentRevision
```

1. **零断流不变量守卫**：
   - 当集群有空闲槽位且 `maxSurge >= 1` 时，优先创建新版本实例等待其完整加载完百 GB 权重并通过 `ReadinessProbe` 后，才优雅摘除旧版本实例（**全程可用容量不降反升**）；
   - 当专属池满载采用原地替换（`maxSurge == 0, maxUnavailable == 1`）时，控制器严格检查当前全局 `readyCount >= max(1, desired - maxUnavailable)`，**每次仅替换 1 台旧实例并阻塞等待其完全 `Ready` 后才推进下一台**。
2. **手动分批升级与指定实例运维闭环**：
   - 在 `status.instances[]` 中对比每台 Pod 的 `kubeport.scclabs.dev/revision` 标签与 `targetRevision`，清晰标记哪些实例仍处于历史旧版本；
   - **单实例/批量勾选重建（`recreateInstances`）**：运维发现个别实例显存碎片或响应变慢时，填入目标实例名列表，控制器按并发可用性预算依次优雅排空重建目标实例并清空已消费指令；
   - **指定实例缩容（`scaleInInstances`）**：当用户将 `replicas` 从 `4` 调小为 `2` 且同时指定 `scaleInInstances: ["qwen-svc-1", "qwen-svc-2"]` 时，控制器精确摘除被点名的 `#1` 与 `#2` 号实例（保留健康的 `#0` 与 `#3` 号活跃实例，不强制要求连续序号重排引发额外冷启动！）；未指定时默认优先摘除 `Unready` 实例与历史旧版本实例。
3. **一键克隆服务配置**：`kp-apiserver` 与 `kpctl infer clone <src> <dst>` 提取源 `InferService.Spec`（剥离运行态 `instanceOps` 与状态哈希），支持修改镜像或量化参数后一键并行拉起新服务对比压测。

### 4.2 三探针冷启动保护与 SSE 流式连接零截断优雅排空

1. **三探针协同（杜绝百 GB 权重加载期被 `LivenessProbe` 误杀重启）**：
   - `StartupProbe`：`HTTPGet /health`，`periodSeconds: 10, failureThreshold: 180`（给予最长 **30 分钟**首次模型权重读取、Tensor Parallel 初始化与 CUDA Graph 捕获窗口；未完成前 Kubelet 冻结存活探针）；
   - `ReadinessProbe`：`HTTPGet /health`，`periodSeconds: 5, failureThreshold: 2`（异常 10 秒内快速从 `Endpoints` 摘流）；
   - `LivenessProbe`：`HTTPGet /health`，`periodSeconds: 15, failureThreshold: 4`（仅在引擎进程彻底死锁无响应满 60 秒后重启恢复）。
2. **120 秒流式请求优雅排空（Graceful SSE Drain）**：
   - Pod 固定设置 `terminationGracePeriodSeconds: 120`；
   - 容器 `lifecycle.preStop` 执行两步摘流：先置本地摘流标记使 `ReadinessProbe` 立即返回 `503` 并等待 `10s`（确保全集群 `kube-proxy` / [Cilium](https://docs.cilium.io/en/stable/) eBPF Service 表与七层 Gateway 完成连接表摘除，不再派发新请求），随后由 Kubelet 向推理引擎主进程发送 `SIGTERM`，等待正在生成长文本回答的在途 Decoding 流自然输出 `[DONE]` 后零报错退出。

### 4.3 跨节点 [LeaderWorkerSet](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) 互斥编排与 [llm-d](https://llm-d.ai/docs/architecture) 智能路由

1. **单机与 LWS 严格互斥且 Fail-Fast**：
   - 当 `spec.distributed != nil` 时，控制器**100% 走 `LeaderWorkerSet` 分支，绝不调用单机 Pod 创建逻辑**；若探测到集群未安装 LWS CRD，立即置 `Phase = Pending (Reason = LWSNotInstalled)` 明确告警，严禁静默降级为单机 Pod 引发必然的显存 OOM；
   - 遵循 [LWS 故障整组重建语义](https://lws.sigs.k8s.io/docs/concepts/leaderworkerset/failure-handling/)：同一逻辑副本内的 `1 Leader + W Workers` 共享同一跨节点 Tensor/Pipeline Parallel 通信环，任一节点掉卡即整副本组原子重建，后端 `Service` 仅通过 `leaderworkerset.sigs.k8s.io/worker-index: "0"` 将 HTTP 流量导入各副本组的 Leader 入口。
2. **三模弹性扩缩容（含定时缩容至 `0` 彻底省卡）**：
   - **定时扩缩容（Cron Scaling）**：内置标准 5 字段 Cron 调度器（支持时区声明 `timeZone: "Asia/Shanghai"`），允许夜间无人时段自动执行 `targetReplicas: 0` 将 `Phase` 转入 `ScaledToZero` 100% 释放显卡，并在次日上班前 15 分钟提前唤醒完成权重预加载（配合 `ClusterImage` 镜像预热实现分钟级就绪）；
   - **LLM 引擎指标防抖扩缩容**：通过 `kp-o11y-gateway` 查询归一化排队请求数 `kubeport_infer_requests_waiting`、KV-Cache 占用率 `kubeport_infer_kv_cache_usage_ratio` 与首字延迟 `TTFT` P95，采用**快扩（`30s` 触发）慢缩（`600s` 稳定冷却窗口）**非对称算法防止冷启动期间反复震荡。

## 5. 分层验证矩阵

- **L0 纯函数单测**：验证 `maxUnavailable` 门控下逐批替换预算不越界、验证 `scaleInInstances` 精确选中目标序号、验证 Cron 跨午夜时间窗缩容至 `0` 与唤醒计算、验证 LWS 模板完整包含模型卷与 `50%` RAM 共享内存。
- **L1 EnvTest 集成测试**：断言开启 `spec.distributed` 时集群内零独立单机 Pod 创建、验证 `ManualBatch` 在达到 `batchSize` 后准确停留在 `PausedRollout` 等待人工放行、验证 Canary 模式下 `{svc}-stable` / `{svc}-canary` 与 `HTTPRoute` 权重同步。
- **L2 Kind 流量无损压测**：在持续 HTTP 流式请求压测下触发镜像滚动升级与指定实例缩容，断言客户端全程 **`0` 个 HTTP 5xx / 连接重置错误**。
