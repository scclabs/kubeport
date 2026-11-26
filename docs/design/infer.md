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
    Caller["调用方:<br/>1. 集群内网 Service 直连<br/>2. 外部客户端经 GatewayRoute (HTTPGateway)"] --> Svc["单一 ClusterIP Service: {svc}"]

    subgraph "计算编排路径 (InferServiceReconciler)"
        ModeA["模式 A: 单机 Replica Pod 集合 (默认零外部依赖)<br/>按 revision 哈希驱动滚动更新，可选 Cron 定时缩零"]
        ModeB["模式 B: 跨节点分布式 (spec.distributed)<br/>安装 LWS CRD 时渲染 LeaderWorkerSet；缺失 LWS CRD 时自动回退单机 Pod"]
    end

    Svc --> ModeA & ModeB
```

## 2. 源码目录布局与纯函数分层契约

```text
apis/infer/v1alpha1/
  types.go                        # InferService, DistributedInferenceSpec, InferAutoscalingSpec, InferScheduleSpec, InferRolloutSpec
modules/infer/
  AGENTS.md
  pkg/inferpack/
    infer.go                      # 纯函数: Pod/Service/Dual-Canary Service/LeaderWorkerSet/P&D Sidecar 渲染与 PodRevisionHash
    objectmount.go                # GeeseFS Native Sidecar 对象存储挂载校验与编排
    rollout.go                    # ControllerRevision 快照、历史裁剪与 Canary/ManualBatch 辅助
    autoscaling.go                # KEDA ScaledObject (含 Cron 融合触发器) 与 HPA 回退构建
    llmd.go                       # GAIE InferencePool (v1/v1alpha2) 与 EPP Deployment/Service 构建
  controller/
    register.go                   # 注册 InferServiceReconciler
    inferservice_controller.go    # 统一编排 Pod/LWS/Canary/ManualBatch/P&D、Revision/Rollback、KEDA/HPA、GAIE/EPP 与声明式隔离
```

## 3. 完整 CRD Schema 字典契约（`infer.scclabs.dev/v1alpha1`）

| 字段路径 | 类型 | 默认值 / 校验规则 | 语义与调谐契约 |
| :--- | :--- | :--- | :--- |
| `spec.command` / `args[]` / `env` | 数组 / 数组 / `map` | `image` 必填 | 容器入口 `command`、服务器参数与环境变量 |
| `spec.port` / `ports[]` / `servePath` / `probes` | `int32` / `[]InferPort` / `string` / `*InferProbesSpec` | `8000` / `"/health"` | 主端口、多端口（`metrics=true` 自动注入 Prometheus 抓取注解）与自定义 `Startup`/`Readiness`/`Liveness` 探针 |
| `spec.allowPreemptible` / `isolatedPods[]` | `bool` / `[]string` | `false` / 可选 | 允许调度到 Spot 资源池；声明式摘流隔离（`serving=false`）且不触发 Pod 重启 |
| `spec.model` / `spec.modelVersion` / `spec.volumes[]` | `string` / `[]InferVolume` | 可选（`modelVersion\|sharedVolume\|cloudDisk\|pvc\|objectMount`） | `spec.model` 自动解析 `Model.status.latestVersion`；`objectMount` 通过 GeeseFS Native Sidecar 挂载 |
| `spec.replicas` | `int32` | `1`（`Min=0`） | 期望服务实例数（支持 `/scale` 子资源与显式设为 `0` 释放全部 GPU） |
| `spec.distributed` | `*DistributedInferenceSpec` | 可选 | `mode`（`standard\|disaggregated\|wide-ep`）、`workers`、`parallelism`、P/D 分离角色（`prefill`/`decode` + NIXL/Mooncake/LMCache `routing-sidecar`）、`expertParallelSize`/`dataParallelSize` |
| `spec.llmRouting` | `*InferLLMRoutingSpec` | 可选 | 启用基于 GAIE `InferencePool` + per-service `EPP` 的前缀缓存与 KV-Cache 感知路由（缺失 CRD 时平滑降级） |
| `spec.rollout` / `spec.paused` | `*InferRolloutSpec` / `bool` | 可选 / `false` | `RollingUpdate\|Canary\|ManualBatch`、`maxUnavailable`、`drainSeconds`、`canaryReplicas`/`canaryTrafficPercent`、`revisionHistoryLimit`、`batchSize` |
| `spec.schedule` | `*InferScheduleSpec` | 可选 | `timezone`（默认 `Asia/Shanghai`）、`scaleUpCron`、`scaleDownCron`（无 KEDA 时控制器内置求值；启用 KEDA 时自动融合为 KEDA `cron` 触发器） |
| `spec.autoscaling` | `*InferAutoscalingSpec` | 可选 | `minReplicas`、`maxReplicas`、`metric`（`qps\|gpu-cache\|queue-depth\|cpu\|memory\|custom`）、`backend`（`auto\|keda\|hpa`）及稳定窗配置 |
| `status.phase` / `url` / `selector` | `string` | 控制器实时回填 | `Deploying\|Running\|Degraded\|Stopped\|Paused\|Failed`、Service 端点及 `/scale` 选择器 |
| `status.rolloutState` / `revisions[]` / `stableService` / `canaryService` | 结构体 / 数组 | 控制器实时回填 | `Idle\|Canary\|Rolling\|Paused`、`ControllerRevision` 历史列表及双 `Service` 切分端点 |
| `status.autoscalerBackend` / `inferencePoolName` / `eppServiceName` | `string` | 控制器实时回填 | 当前激活弹性后端（`keda\|hpa\|unavailable`）与可选 GAIE/EPP 对象引用 |

## 4. 核心控制面与数据面机制详解（统一控制面 + 标准 / llm-d 双轨数据面）

1. **双 Service Canary、ManualBatch 与 ControllerRevision 回滚**：
   - 活跃 `Canary` 阶段同时维护 `{svc}-stable` 与 `{svc}-canary` 双 `ClusterIP` Service，保持存量副本稳定并通过 `:promote` 全量晋级或 `:rollback`（回退 `ControllerRevision` 快照）恢复；
   - `ManualBatch` 按 `batchSize` 推进每批升级后自动将 `spec.paused` 置 `true`，由运维调用 `:unpause` 或 `:promote` 放行下一批；
   - `GatewayRouteReconciler` 监听 `InferService`（仅通过 `apis/infer`，零跨模块代码耦合），自动将 `GatewayRoute` 投影为按权重切分的 `HTTPRoute`、`InferencePool` backendRef、流量镜像及 Envoy `BackendTrafficPolicy`。
2. **可选 `llm-d` / GAIE 语义路由与 P/D 分离双轨**：
   - 未启用 `llmRouting` 且 `distributed.mode=standard` 时，运行标准 Kubernetes `Pod` / `LeaderWorkerSet` + `Service`，**零第三方强依赖**；
   - 启用 `spec.llmRouting` 且集群存在 GAIE CRD 时，自动创建每服务独立 `EPP Deployment/Service` 与 `InferencePool`；在 `distributed.mode=disaggregated` 下，为 `prefill` 与 `decode` 独立编排副本与异构硬件规格，并为 Decode Pod 自动注入 `llm-d-routing-sidecar`；缺失对应 CRD 时在 Status Condition 诚实上报降级原因并保持标准 `Service` 持续可用。
3. **KEDA / HPA 指标弹性与 Scheduled Scale-to-Zero 协同**：
   - `qps`/`gpu-cache`/`queue-depth`/`custom` 优先编排 `keda.sh/v1alpha1 ScaledObject`，并将 `spec.schedule` 编译为同对象内的 KEDA `cron` 触发器以消除调度冲突；`cpu`/`memory` 在缺失 KEDA 时自动回退原生 `autoscaling/v2 HorizontalPodAutoscaler`。

## 5. 分层验证矩阵

- **L0 纯函数单测**：验证 `PodRevisionHash` 稳定计算、`ShouldScaleDown` 跨午夜与多时区 Cron 窗口计算、`LeaderWorkerSetWithVolumes` 完整包含模型卷与模板渲染。
- **L1 EnvTest 集成测试**：验证存在/缺失 LWS CRD 时的渲染分支与回退行为、RollingUpdate `maxUnavailable` 与 `spec.paused` 行为。
- **L2 Kind 验证**：在 Kind + Helm 环境下验证单机 `InferService` 就绪及 `status.url` 发布。
