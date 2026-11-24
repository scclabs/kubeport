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
    infer.go                      # 纯函数: Pod/Service/LeaderWorkerSet 渲染、PodRevisionHash、ShouldScaleDown Cron 求值器与排空参数
  controller/
    register.go                   # 注册 InferServiceReconciler
    inferservice_controller.go    # 编排单机 Pod / LeaderWorkerSet、Revision 滚动替换、定时缩零与状态汇总
```

## 3. 完整 CRD Schema 字典契约（`infer.scclabs.dev/v1alpha1`）

| 字段路径 | 类型 | 默认值 / 校验规则 | 语义与调谐契约 |
| :--- | :--- | :--- | :--- |
| `spec.workspace` / `resourcePool` / `queue` / `priority` | `string` | `workspace`/`resourcePool` 必填 | 所属工作空间、推理资源池、Kueue `LocalQueue` 及优先级类名（如 `kp-infer-high`） |
| `spec.instanceType` | `string` | 必填 | 单副本（或 LWS 单节点）硬件规格 |
| `spec.image` / `args[]` / `env` | `string` / 数组 / `map` | `image` 必填 | 推理镜像（vLLM / SGLang / Triton 等）与启动参数 |
| `spec.model` / `spec.modelVersion` / `spec.volumes[]` | `string` / `[]InferVolume` | 可选（`modelVersion\|sharedVolume\|cloudDisk\|pvc\|objectMount`） | 指定目录模型版本或持久化卷挂载 |
| `spec.replicas` | `int32` | `1`（`Min=0`） | 期望服务实例数（**支持显式设为 `0` 彻底释放全部 GPU**） |
| `spec.port` / `spec.servePath` | `int32` / `string` | `8000` / `"/health"` | 服务 HTTP 端口与健康/就绪探针路径 |
| `spec.distributed` | `*DistributedInferenceSpec` | 可选 | 跨节点分布式单副本：`workers`（每副本 Worker 数，总节点数 = `workers+1`）、`parallelism`（`tensor\|pipeline\|expert\|data`）、`tensorParallelSize`、`pipelineParallelSize`、`rdma` |
| `spec.rollout` / `spec.paused` | `*InferRolloutSpec` / `bool` | 可选 / `false` | 声明 `strategy`（`RollingUpdate\|Canary\|ManualBatch`）、`maxUnavailable`（默认 `1`）、`drainSeconds`（默认 `10`）、`canaryReplicas`/`canaryTrafficPercent`；`paused` 暂停滚动 |
| `spec.schedule` | `*InferScheduleSpec` | 可选 | `timezone`（默认 `Asia/Shanghai`）、`scaleUpCron`、`scaleDownCron`（**控制器已内置 5 段 Cron 求值并更新 `status.scaledDown`**） |
| `spec.autoscaling` | `*InferAutoscalingSpec` | 可选（**HPA/KEDA 接入为预留契约**） | `minReplicas`、`maxReplicas`、`metric`（`qps\|gpu-cache\|queue-depth\|custom`）、`target`（当 `replicas==0` 触发恢复时读取 `minReplicas`） |
| `status.phase` / `status.url` | `string` | 控制器实时回填 | `Deploying\|Running\|Degraded\|Stopped\|Failed`；`status.url` 为集群内 Service 端点 |
| `status.readyReplicas` / `totalReplicas` / `updatedReplicas` | `int32` | 控制器实时回填 | 就绪、总数与已更新至 `targetRevision` 的副本数 |
| `status.currentRevision` / `targetRevision` / `scaledDown` | `string` / `bool` | 控制器实时回填 | 版本摘要哈希追踪与定时缩零标记 |

## 4. 核心控制面与数据面机制详解

### 4.1 渐进式升级与对外访问暴露（与 `modules/gateway` 解耦）

1. **单 `Service` 修订哈希滚动更新与 `drainSeconds` 优雅排空**：
   - `InferServiceReconciler` 根据规格计算 `PodRevisionHash` 写入 `status.targetRevision`，通过变更/重建单副本 Pod 完成升级，配合 `maxUnavailable` 与 `spec.paused` 控制节流与暂停，并保留 `preStop` 等待 `drainSeconds` 避免截断活跃 SSE 流；
   - **当前边界**：控制器维护单个同名 `ClusterIP` `Service`（`status.url`），尚未分拆 `{svc}-stable` / `{svc}-canary` 双后端，亦未内置 `:clone` / `recreateInstances`。
2. **外部七层暴露通过独立 `GatewayRoute` 组合完成**：
   - 依据单仓隔离边界，`modules/infer` 不直接生成 `HTTPRoute`；对外 HTTPS 访问、`/v1/auth/verify` 鉴权与源 IP CIDR 白名单统一通过创建 `gateway.scclabs.dev/v1alpha1` `GatewayRoute`（`targetKind: infer`, `targetName: <svc>`）交由 `modules/gateway` 调谐。

### 4.2 跨节点 [LeaderWorkerSet](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) 自适应回退与 Cron 定时缩零

1. **LWS 与单机 Pod 自适应回退（`inferservice_controller.go`）**：
   - 当配置 `spec.distributed != nil` 时，若集群已安装 `leaderworkerset.x-k8s.io/v1` `LeaderWorkerSet` CRD，控制器创建对应 `LeaderWorkerSet`（`workers + 1` 节点协同）；
   - **当集群未安装 LWS CRD 时，控制器不会报错卡死在 `Pending`，而是优雅回退为按单机 Replica Pod 模式运行**（`modules/infer/AGENTS.md` 约定：仅失去跨节点分片，不会阻断服务整体部署），待 LWS 可用后再自动纳管。
2. **定时缩零（`inferpack.ShouldScaleDown`）与预留扩缩容规划**：
   - **定时缩零已实现**：控制器内置标准 5 段 Cron 求值器（解析 `spec.schedule.scaleDownCron` / `scaleUpCron` 与 `timezone`），在低谷时段自动将有效副本置 `0` 并设置 `status.scaledDown: true`，并在唤醒窗恢复副本；
   - **未来演进规划**：接入 `kp-o11y-gateway` 驱动的 HPA/KEDA `spec.autoscaling` 闭环指标扩缩容、`{svc}-stable`/`{svc}-canary` 双 Service 加权流量切分以及 `llm-d` P/D 分离调度将在后续迭代中完善。

## 5. 分层验证矩阵

- **L0 纯函数单测**：验证 `PodRevisionHash` 稳定计算、`ShouldScaleDown` 跨午夜与多时区 Cron 窗口计算、`LeaderWorkerSetWithVolumes` 完整包含模型卷与模板渲染。
- **L1 EnvTest 集成测试**：验证存在/缺失 LWS CRD 时的渲染分支与回退行为、RollingUpdate `maxUnavailable` 与 `spec.paused` 行为。
- **L2 Kind 验证**：在 Kind + Helm 环境下验证单机 `InferService` 就绪及 `status.url` 发布。
