# 推理服务模块设计文档（`modules/infer`）

- **API Group / Version**：`infer.scclabs.dev/v1alpha1`
- **前身子项目来源**：导入并重构简化自 `wutz/inferpilot`
- **底层生态协同**：[LeaderWorkerSet (LWS)](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/)、[llm-d 分布式推理架构](https://llm-d.ai/docs/architecture)、[Gateway API (`HTTPRoute`)](https://gateway-api.sigs.k8s.io/reference/api-types/httproute/)、[vLLM](https://docs.vllm.ai/en/latest/design/metrics/)
- **模块定位**：当前核心交付计算模块之一（随 `kp-operator-workload` 或 `kp-all-in-one` 运行），围绕大模型显存冷启动高昂代价、跨节点显存分片与流式长连接特征，提供极简低依赖的生产级在线推理编排。

## 1. 第一性原理架构：三层渐进部署模型

| 部署层级 | 外部 CRD 依赖 | 核心编排机制（严格互斥分支） | 适用物理负载边界 |
| :--- | :--- | :--- | :--- |
| **L0 单机有序副本模式（默认）** | **零第三方依赖**（仅原生 K8s `Pod` + `Service`） | 直接管理稳定序号副本 `{svc}-0 .. {svc}-{N-1}`，挂载大容量内存卷（`/dev/shm`）与只读模型卷 | 单卡至单机 8 卡内的 vLLM、SGLang、Triton 或 `gpu: 0` 纯 CPU 推理 |
| **L1 跨节点显存分片模式** | [LeaderWorkerSet (`leaderworkerset.x-k8s.io/v1`)](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) | 当设置 `spec.distributed` 时，**互斥切换至 LWS 路径**，将每个逻辑副本编排为 `1 Leader + W Workers` 原子协同单元 | 超过单机 8 卡 HBM 上限的跨机 16 卡 / 32 卡超大规模模型（如 671B MoE） |
| **L2 智能前缀路由增强** | [llm-d](https://llm-d.ai/docs/architecture) / [Gateway API](https://gateway-api.sigs.k8s.io/) | 对接 KV-Cache 前缀感知负载均衡器与 Prefill/Decode 分离路由 | 高并发长 System Prompt 多轮对话与 Agent 推理网关 |

## 2. 不合理功能点审查与关键架构改进（Design Refinements）

经深入审查现有代码（`inferpack/infer.go` 与 `inferservice_controller.go`），识别出四项在生产流量下会引发线上事故的严重设计缺陷，并给出完整改进规范：

### 2.1 【重大改进一】修复“滚动升级瞬间全量删 Pod 导致线上 100% 断流”缺陷

- **原代码缺陷诊断**：早期 `InferServiceReconciler.scale` 在遍历 `0 .. desired-1` 时，只要发现现有 Pod 的 `revision` 标签落后于新版本，便在**单次 `for` 循环中将所有旧版本副本一次性全部删除**！由于大模型新副本冷启动加载权重需要 1～5 分钟，期间线上可用副本直接归零，造成严重的生产断流事故。
- **改进后的 `maxSurge / maxUnavailable` 门控逐批滚动状态机**：
  1. 统计当前已通过 `ReadinessProbe` 的健康实例数 `readyTotal = readyOld + readyNew`；
  2. **先扩后缩（Surge-First）或受控滚动**：当集群剩余槽位允许时，优先拉起 1 个新版本实例等待其加载完模型权重进入 `Ready` 后，再摘除 1 个旧版本实例；当资源池满载采用原地替换时，严格遵守不变量：
     $$\text{readyTotal} \ge \max\big(1,\ \text{desired} - \text{maxUnavailable}\big)$$
     每次最多仅允许替换 `maxUnavailable`（默认 `1`）个序号实例，只有当上一台新版本实例完全 `Ready` 接管流量后，下一轮调谐才推进替换下一个序号！

### 2.2 【重大改进二】修复 `LWS` 与单机 Pod 双重创建抢卡 Bug 及 LWS 模板残缺问题

- **原代码缺陷诊断**：
  1. 早期 `Reconcile` 在配置了 `spec.distributed` 时，调用 `ensureLWS` 创建 `LeaderWorkerSet` 后**并未提前返回，而是继续执行 `r.scale()` 又创建了一套单机 Pod**，导致双倍扣占 GPU 卡数！且若集群未安装 LWS CRD 时静默回退去建单机 Pod，671B 模型塞进单机必然立即显存溢出（OOM）崩溃；
  2. `inferpack.LeaderWorkerSet` 构造的模板遗漏了模型卷挂载（`ModelVersion`/`Volumes`）、GPU/RDMA 资源请求、`ImagePullSecrets` 与探针。
- **改进后的严格互斥与 Fail-Fast 契约**：
  - **严格二选一分支**：一旦 `spec.distributed != nil`，控制器**仅走 LWS 调谐与 LWS 状态聚合路径，绝不创建单机序号 Pod**；若此时 `RESTMapper` 探测到集群未安装 LWS CRD，立即将 `InferService` 置为 `Phase = Pending`（`Reason = LWSNotInstalled`）明确提示运维安装组件，绝不执行必定 OOM 的错误降级；
  - **完整复刻容器契约**：`LeaderWorkerSet` 的 `leaderTemplate` 与 `workerTemplate` 完整继承 `InstanceType` 资源请求、RDMA 网卡、大容量共享内存卷、`ModelVersion` / `SharedVolume` 只读挂载及分布式启动环境变量（`LWS_LEADER_ADDRESS`、`LWS_GROUP_SIZE`、`LWS_WORKER_INDEX`），且 `Service` 选择器仅指向接收外部 HTTP 请求的 Leader Pod（`leaderworkerset.sigs.k8s.io/worker-index: "0"`）。

### 2.3 【重大改进三】引入 `StartupProbe` 防冷启动误杀 + SSE 流式优雅排空（Graceful Drain）

- **原代码缺陷诊断**：早期 Pod 仅配置了 `LivenessProbe`（`PeriodSeconds: 30`，默认失败阈值 `3`，即 90 秒超时杀容器）。当从并行存储或对象缓存首次加载数百 GB 权重并编译 CUDA Graph 超过 90 秒时，Kubelet 会误判进程卡死反复强杀重启，形成永远无法就绪的死循环！同时缩容时默认立即终止容器，会直接掐断用户正在生成的长文本 SSE 流。
- **改进后的三探针与优雅停机标准**：
  1. **`StartupProbe` 保护冷启动窗口**：默认配置 `periodSeconds: 10, failureThreshold: 180`（最长容忍 **30 分钟**首次权重加载与图编译）；在 `StartupProbe` 成功通过前，Kubelet 不会启动 `LivenessProbe`。
  2. **高频 `ReadinessProbe` + 保守 `LivenessProbe`**：启动完成后，`ReadinessProbe` 每 `5s` 检测健康态，而 `LivenessProbe` 仅在连续多次无响应时介入恢复。
  3. **长连接流式优雅排空**：设置 `terminationGracePeriodSeconds: 120` 并注入 `preStop` 等待钩子（先使就绪探针失败并等待 `10s` 让 kube-proxy / Gateway 摘除 Endpoint，再向推理引擎发送 `SIGTERM` 等待在途 Decoding 请求自然输出完毕后退出）。

### 2.4 【重大改进四】真实双子服务 Canary 金丝雀切流与防抖弹性扩缩容

1. **真实物理流量灰度切分**：当 `spec.rollout.strategy == "Canary"` 时，主 `InferService` 除总入口外自动维护 `{svc}-stable`（匹配 `revision == currentRevision`）与 `{svc}-canary`（匹配 `revision == targetRevision`，独立拉起 `canaryReplicas` 个灰度实例）两个后端 `Service`，与 `modules/gateway` 派生的 [`HTTPRoute`](https://gateway-api.sigs.k8s.io/reference/api-types/httproute/) 双 `backendRefs` 权重（`100 - canaryTrafficPercent` vs. `canaryTrafficPercent`）精确联动。
2. **标准 Cron 定时缩容与指标防抖（Stabilization Window）**：
   - 在控制器内集成无外部重依赖的标准 5 字段 Cron 时间窗求值器，原生闭环 `scaleUpCron` / `scaleDownCron`；
   - 自动扩缩容消费 `kp-o11y-gateway` 归一化的引擎瓶颈指标（如 [vLLM](https://docs.vllm.ai/en/latest/design/metrics/) `requests_waiting` 与 `kv_cache_used_ratio`），实施**扩容快响应（`30s` 窗口）、缩容慢冷却（`10m` 冷却窗口防抖动）**策略，避免因大模型冷启动慢引发容量震荡。
