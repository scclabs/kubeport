# 推理服务模块设计文档（`modules/infer`）

- **API Group / Version**：`infer.scclabs.dev/v1alpha1`
- **前身子项目来源**：导入并重构简化自 `wutz/inferpilot`
- **底层生态协同**：[LeaderWorkerSet (LWS)](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/)、[llm-d 分布式推理架构](https://llm-d.ai/docs/architecture)、[Gateway API (`HTTPRoute`)](https://gateway-api.sigs.k8s.io/reference/api-types/httproute/)
- **模块定位**：当前核心交付计算模块之一（随 `kp-operator-workload` 或 `kp-all-in-one` 运行），基于大模型在线推理的显存物理边界与冷启动特征，提供极简低依赖的单机推理、跨节点分布式分片推理、渐进灰度升级与零副本弹性伸缩能力。

## 1. 第一性原理推导：大模型推理与传统微服务的核心差异及依赖简化

在合仓前规划清单中，原 `wutz/inferpilot` 明确要求**“完善设计、简化依赖”**。从第一性原理审视，大模型推理服务与传统无状态 Web 微服务存在三个根本物理差异，直接决定了编排器既不能简单套用原生 `Deployment`，也不应强绑定笨重的服务网格全家桶（如 Istio + Knative）：

1. **高昂的显存冷启动代价（High HBM Warmup Cost）**：加载数十至数百 GB 权重并初始化 CUDA Graph / KV-Cache 池耗时长达数十秒至数分钟。任何无关元数据更新绝不能像 `Deployment` 那样隐式触发滚动重建；缩容时必须按确定性高序号优先摘除副本，保留低序号热实例稳定承载长连接流式输出（SSE）。
2. **单机显存墙与跨节点原子分片（Multi-Node HBM Sharding）**：当模型权重与上下文 KV-Cache 总量超过单台 8 卡服务器 HBM 容量上限（如 671B MoE 模型）时，**单个逻辑服务副本**在物理上由跨多台节点的 `1 Leader + N Workers` 紧密耦合组成——组内任一节点故障，整组必须原子协同重建，但不能波及其他健康逻辑副本。
3. **潮汐负载下的显存容量回收（Scale-to-Zero Elasticity）**：内部评测模型、垂直领域小流量模型在夜间或非业务窗口无请求到达时，若常驻占用 GPU 将造成高昂的显存空置。编排器需原生支持定时或按队列指标缩容至 `0` 副本归还物理算力，并在流量到来或窗口开启时按原拓扑恢复。

为此，`modules/infer` 采用**“零强制第三方依赖内核 + 按需动态探测增强”**的三层渐进架构：

| 部署层级 | 外部 CRD 依赖 | 核心实现机制 | 覆盖的物理负载边界 |
| :--- | :--- | :--- | :--- |
| **L0 基础核心层（默认开箱即用）** | **零第三方依赖**（仅原生 K8s `Pod` + `Service`） | `InferServiceReconciler` 直接管理稳定序号副本 `{svc}-0 .. {svc}-{N-1}` 与 `ClusterIP Service`，仅当显式 `revision` 演进时按策略替换，缩容严格从高序号向低序号回收 | 单卡至单机 8 卡以内的 vLLM、SGLang、Triton 或 `gpu: 0` 纯 CPU 推理服务 |
| **L1 跨节点分片层（可选启用）** | [LeaderWorkerSet (`leaderworkerset.x-k8s.io/v1`)](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) | 当声明 `spec.distributed` 且 `RESTMapper` 探测到集群已安装 LWS CRD 时，自动渲染 `LeaderWorkerSet`（`size = 1 + workers`，`RecreateGroupOnPodRestart`），实现单副本跨多节点 TP/PP/EP 协同 | 超过单机 8 卡 HBM 上限的跨机 16 卡 / 32 卡超大规模模型推理 |
| **L2 智能路由与感知调度层（可选集成）** | [llm-d](https://llm-d.ai/docs/architecture) / [Gateway API](https://gateway-api.sigs.k8s.io/) | 对接 KV-Cache 前缀亲和路由（最大化 Prefix Cache 命中率、减少重复 Prefill 计算）与 Prefill/Decode 分离拓扑 | 高并发长上下文多轮对话与 Agent 推理网关 |

```mermaid
graph TD
    IS["InferService CR"] --> Mode{"是否配置 spec.distributed<br/>且集群存在 LWS CRD?"}
    Mode -->|否: 单机多副本极简路径| Pods["确定性有序副本 Pod: {svc}-0, {svc}-1 ...<br/>(带 revision 标签与 HTTP ReadinessProbe)"]
    Mode -->|是: 跨机显存分片路径| LWS["LeaderWorkerSet (size = 1 + workers)<br/>Leader Pod + Worker Pods (支持 RDMA)"]
    Pods --> Svc["ClusterIP Service: {svc}.{ns}.svc:{port}"]
    LWS --> Svc
    Svc --> Route1["同租户集群内网直连 (status.url)"]
    Svc --> Route2["南北向 Gateway API / Ingress 暴露<br/>(Token/API Key 鉴权与权重灰度分流)"]
```

## 2. CRD API 详细规范

源码位于 `apis/infer/v1alpha1/types.go`，核心资源为命名空间级 `InferService`（短名称 `isvc`）：

- **运行时与零拷贝权重挂载**：
  - `workspace` / `resourcePool` / `instanceType`：支持 GPU 加速规格及 `gpu: 0` 纯 CPU 推理规格。
  - `image` / `args` / `env` / `port`（默认 `8000`）/ `servePath`（默认健康检查路径，驱动 HTTP `ReadinessProbe` 与 `LivenessProbe`）。
  - `model` / `modelVersion`：支持直接引用 `catalog.scclabs.dev` 版本快照（自动只读挂载 `kp-modelversion-{name}` PVC 并注入 `KP_MODEL_VERSION`），或通过 `volumes[]` 直接只读挂载 `sharedVolume` 中的训练产出目录，实现**训练落盘与在线服务共享同一份物理文件、零格式重打包**。
- **跨节点分布式拓扑（`spec.distributed`）**：
  - `workers`：每个逻辑副本除 Leader 节点外的 Worker 节点数；
  - `parallelism`：`tensor` | `pipeline` | `expert` | `data`；
  - `tensorParallelSize` / `pipelineParallelSize` / `rdma`（开启跨节点张量通信与 KV-Cache 传输的 `rdma/hca` 请求）。
- **三态容量伸缩模型**：
  1. **声明式静态副本（`spec.replicas`）**：支持设为 `0` 立即销毁全部计算 Pod 归还 GPU 槽位，保留 Service 与路由元数据；
  2. **周期性时间窗伸缩（`spec.schedule`）**：通过 `timezone`、`scaleUpCron`、`scaleDownCron` 按可预测潮汐规律在非活跃窗口自动缩容至 `0`（状态反映于 `status.scaledDown`）；
  3. **负载指标驱动伸缩（`spec.autoscaling`）**：基于推理引擎真实瓶颈指标 `queue-depth`（等待队列深度）、`gpu-cache`（KV-Cache 水位）或 `qps` 在 `[minReplicas, maxReplicas]` 区间闭环调节。
- **渐进发布控制（`spec.rollout`）**：
  - 支持 `RollingUpdate`（受 `maxUnavailable` 约束）与 `Canary`（配置 `canaryReplicas` 与 `canaryTrafficPercent` 灰度流量比例），在 `status.currentRevision` / `status.targetRevision` 精确观测版本演进。

## 3. 核心调谐状态机与流量暴露契约

1. **确定性序号扩缩容（`InferServiceReconciler.scale`）**：
   - **扩容**：遍历序号 `0 .. desired-1`，仅对缺失序号按当前 `revision` 创建对应 Pod，绝不触碰已健康运行的现存实例；
   - **缩容**：严格删除序号 `replica >= desired` 的实例，保持低序号连接稳定性；
   - **四态可观测健康度（`inferpack.Phase`）**：
     - `desired == 0` $\rightarrow$ `Stopped`；
     - `ready == desired` $\rightarrow$ `Running`；
     - `0 < ready < desired` $\rightarrow$ `Degraded`（部分实例加载权重或重建中，已就绪实例正常对外服务）；
     - `ready == 0 && desired > 0` $\rightarrow$ `Deploying`。
2. **分层访问控制契约**：
   - **东西向零损耗直连**：在 `status.url` 输出标准集群内域名 `http://{svc}.{workspace}.svc:{port}`，同租户工作负载受命名空间 `NetworkPolicy` 放行直接高速调用；
   - **南北向受控网关转发**：通过 `modules/gateway` 对接 [Gateway API](https://gateway-api.sigs.k8s.io/) `HTTPRoute` 或 `Ingress`，在边缘层统一执行 Bearer Token / OIDC 会话认证与 Canary 权重分流，推理容器本身无需耦合任何用户鉴权代码。
