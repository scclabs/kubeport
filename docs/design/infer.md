# 推理服务模块设计文档（`modules/infer`）

- **API Group / Version**：`infer.scclabs.dev/v1alpha1`
- **前身子项目来源**：导入并重构简化自 `https://github.com/wutz/inferpilot`
- **产品参考模型**：[算力牛 AIStudio 推理服务](https://docs.neogpu.com/ai-studio/inference/)、[使用包年包月资源部署推理服务](https://docs.neogpu.com/ai-studio/inference/deploy-standard.html)
- **底层生态协同**：[LeaderWorkerSet (LWS)](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/)、[llm-d 分布式推理架构](https://llm-d.ai/docs/architecture)、[vLLM](https://docs.vllm.ai/)、[NVIDIA Triton](https://docs.nvidia.com/deeplearning/triton-inference-server/user-guide/docs/index.html)
- **模块定位**：当前核心交付计算模块之一（随 `kp-operator-workload` 或 `kp-all-in-one` 运行），提供极简低依赖的单机推理、跨节点分布式大模型推理、精细化分批/金丝雀升级与定时缩容至 0 能力。

## 1. 架构重构核心：为什么以及如何简化原 `inferpilot` 依赖

在合仓前规划清单中，原 `wutz/inferpilot` 明确标注为**“初步设计，待完善设计简化依赖”**。早期社区推理平台（如原生 KServe 全家桶）普遍强依赖 Istio 服务网格、Knative Serving、Cert-Manager 等多套庞大底座，给希望单独引入推理 Operator 的其他基础设施团队带来了极高的安装运维负担，且无状态 `Deployment` 无法满足大模型推理的两大核心运维诉求：
1. **高代价冷启动保护与指定实例运维**：单个 70B/671B 模型副本加载权重耗时长达数十秒至数分钟，修改无关元数据绝不能触发全量重建；手动分批升级或缩容时，必须支持精确控制每个独立序号实例的保留与替换（对标[算力牛管理推理服务实例规范](https://docs.neogpu.com/ai-studio/inference/)）。
2. **跨节点张量/流水线并行（Multi-Node Sharding）**：超大参数模型（如 DeepSeek-V3/R1 满血版）单台 8 卡机器显存无法容纳，单个逻辑服务副本需要由跨多节点的 `1 Leader + N Workers` 协同组成。

为此，`modules/infer` 采用**“零强制第三方依赖核心 + 按需探测渐进增强”**的极简架构：

| 部署层级 | 外部 CRD 依赖 | 实现机制 | 适用场景 |
| :--- | :--- | :--- | :--- |
| **L0 基础模式（默认开箱即用）** | **零第三方依赖**（仅原生 K8s `Pod` + `Service`） | `InferServiceReconciler` 直接按稳定序号 `{svc}-0 .. {svc}-{N-1}` 管理独立 Pod 与 `ClusterIP Service`，仅在 `revision` 变更时替换副本，缩容严格从高序号向低序号回收 | 单卡/单机 8 卡以内的 [vLLM](https://docs.vllm.ai/)、SGLang、[Triton](https://docs.nvidia.com/deeplearning/triton-inference-server/user-guide/docs/index.html) 或 0 卡 CPU 轻量服务 |
| **L1 跨节点分片模式（可选启用）** | [LeaderWorkerSet (`leaderworkerset.x-k8s.io/v1`)](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) | 当设置 `spec.distributed` 且 `RESTMapper` 探测到集群已安装 LWS CRD 时，自动渲染 `LeaderWorkerSet`（`size = workers + 1`，`RecreateGroupOnPodRestart`），实现单逻辑副本跨多机 TP/PP/EP 协同 | 跨机 16 卡 / 32 卡超大规模 MoE 与长上下文推理 |
| **L2 智能路由与弹性增强（可选集成）** | [llm-d](https://llm-d.ai/docs/architecture) / Gateway API / KEDA | 对接上层 KV-Cache 前缀感知路由池（避免重复计算长 System Prompt 的 Prefill）与基于队列深度/TTFT 的弹性伸缩器 | 高并发多轮对话与 Agent 工具调用生产网关 |

```mermaid
graph TD
    IS["InferService CR"] --> Mode{"是否配置 spec.distributed<br/>且集群已安装 LWS?"}
    Mode -->|否: 单机多副本极简路径| Pods["有序独立副本 Pod: {svc}-0, {svc}-1 ...<br/>(带 revision 标签与 HTTP ReadinessProbe)"]
    Mode -->|是: 跨节点分布式推理路径| LWS["LeaderWorkerSet (size = 1 + workers)<br/>Leader Pod + Worker Pods (可选 RDMA)"]
    Pods --> Svc["ClusterIP Service: {svc}.{ns}.svc:{port}"]
    LWS --> Svc
    Svc --> Access1["1. 集群内网直连 (status.url)"]
    Svc --> Access2["2. 外网 API Key 鉴权路由 (OpenAI 兼容)"]
    Svc --> Access3["3. 平台登录态保护 Web UI 路由"]
```

## 2. CRD API 详细规范

源码位于 `apis/infer/v1alpha1/types.go`，核心资源为命名空间级 `InferService`（短名称 `isvc`）：

- **基础与模型挂载配置**：
  - `workspace` / `resourcePool` / `instanceType`：支持 GPU 规格及 `gpu: 0` 的无卡推理服务。
  - `image` / `args` / `env` / `port`（默认 `8000`）/ `servePath`（默认 `/health`，同时驱动 HTTP `ReadinessProbe` 与 `LivenessProbe`）。
  - `model` / `modelVersion`：可直接绑定 `catalog.scclabs.dev` 中的模型版本（自动只读挂载对应的 `kp-modelversion-{name}` PVC 至 `/mnt/models` 并注入 `KP_MODEL_VERSION`），也可通过 `volumes[]` 直接挂载共享高性能存储（`sharedVolume`）中的训练产出权重路径，实现**训练落盘即上线、零格式封装转换**。
- **跨节点分布式配置（`spec.distributed`）**：
  - `workers`：每个逻辑推理副本除 Leader 外的额外节点 Worker 数；
  - `parallelism`：`tensor` | `pipeline` | `expert` | `data`；
  - `tensorParallelSize` / `pipelineParallelSize` / `rdma`（开启跨机 KV-Cache 传输与集合通信 RDMA 设备请求）。
- **三模扩缩容配置**：
  1. **手动扩缩容（`spec.replicas`）**：支持随时设为 `0` 立即释放全部 GPU 停止计费；
  2. **定时扩缩容（`spec.schedule`）**：配置 `timezone`（默认 `Asia/Shanghai`）、`scaleUpCron` 与 `scaleDownCron`，在夜间或周末低谷自动缩容至 `0` 并在业务高峰前提前唤醒（状态暴露于 `status.scaledDown`）；
  3. **指标自动扩缩容（`spec.autoscaling`）**：声明 `minReplicas`（允许为 `0`）、`maxReplicas`、`metric`（`qps` | `gpu-cache` | `queue-depth` | `custom`）与 `target` 阈值。
- **精细化发布控制（`spec.rollout`）**：
  - 支持 `RollingUpdate`（受 `maxUnavailable` 约束）与 `Canary`（配置 `canaryReplicas` 与 `canaryTrafficPercent` 灰度流量比例），并在 `status.currentRevision` / `status.targetRevision` 追踪升级进度。

## 3. 核心调谐机制与访问安全模型

### 3.1 无 ReplicaSet 的确定性序号扩缩容（`InferServiceReconciler.scale`）

不同于原生 `Deployment` 随机命名并在任意 Pod Template 微调时触发滚动替换，`InferServiceReconciler` 对副本执行精细控制：
- **扩容**：按序号 `0 .. desired-1` 检查 `{svc}-{i}` 是否存在，缺失则按当前 `revision`（`strconv.FormatInt(svc.Generation, 10)`）补齐创建；
- **缩容**：严格清理 `replica >= desired` 的高序号实例，确保低序号健康服务实例连接不断开；支持上层控制台通过打标或指定实例驱逐完成“缩容指定异常实例”；
- **健康态投影（`inferpack.Phase`）**：
  - `desired == 0` $\rightarrow$ `Stopped`；
  - `ready == desired` $\rightarrow$ `Running`；
  - `0 < ready < desired` $\rightarrow$ `Degraded`（部分实例仍在加载权重或重建中，已就绪实例继续承载线上流量）；
  - `ready == 0 && desired > 0` $\rightarrow$ `Deploying`。

### 3.2 三种访问控制模式

对齐[算力牛推理服务调用规范](https://docs.neogpu.com/ai-studio/inference/)，服务就绪后在 `status.url` 输出标准集群内端点 `http://{svc}.{workspace}.svc:{port}`，并配合网关层提供三种访问方式：

1. **内网直连访问**：同租户下的开发机、`AICoder`、评测流水线或业务微服务直接访问 `status.url`，零网关跳转损耗。
2. **API Key 保护的外网 API 访问**：由边缘 HTTP 网关校验 `Authorization: Bearer {api_key}` 后转发至后端推理端口（兼容 OpenAI `/v1/chat/completions`、`/v1/embeddings` 协议），可通过升级配置随时开启或关闭外网暴露。
3. **平台账号保护的公网 Web UI 访问**：针对自带 Gradio / OpenWebUI 交互界面的推理容器，由网关层验证平台会话 Cookie / OIDC 登录态后安全代理访问。
