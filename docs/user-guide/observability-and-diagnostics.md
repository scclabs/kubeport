# 用户使用指南（七）：计算负载日志检索、GPU/LLM 监控与故障归因诊断

本指南介绍如何通过 `kp-hub` 统一接口、Web 控制台、`kpctl` CLI 以及持 15 分钟 Ed25519 STS JWT 直连边缘可观测网关（含第三方 Grafana 数据源），实时或回溯查看开发机（`DevBox`）、分布式训练（`TrainingJob`）、推理服务（`InferenceService`）与强化学习（`RLJob`）的日志、硬件/引擎监控指标与故障归因报告（架构细节见 [可观测性子模块设计](../design/observability.md)）。

> **接口边界提示**：KubePort **仅通过中心 `kp-hub` 对外提供控制面与 STS 签发接口**，底层子集群 K8s Operator 与 CRD 不对外开放。下文告警规则声明通过 `kpctl` 或 `kp-hub` `/v1` API 提交并由控制面同步至子集群。

## 1. 实时流与历史归档多维日志检索

不同于原生 `kubectl logs` 在 Pod 销毁或开发机挂起后即丢失日志，KubePort 自动融合实时容器流与 [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/) 持久化归档库：

### 1.1 命令行多 Rank、多角色与崩溃前轮次查询

```console
# 1. 实时跟踪训练任务默认主节点 (Rank 0) 日志
$ kpctl --workspace team-nlp train logs llama3-70b-pretrain -f

# 2. 精准拉取多机训练第 7 号节点在“上一次容错重启前”崩溃轮次的日志
$ kpctl --workspace team-nlp train logs llama3-70b-pretrain --rank 7 --attempt prev --tail 500

# 3. 跨全部 32 个训练节点在服务端流式过滤集合通信告警或 Python 异常栈
$ kpctl --workspace team-nlp train logs llama3-70b-pretrain --rank all --grep "NCCL WARN|Traceback"

# 4. 按异构角色查看强化学习作业的推理采样池或策略更新池日志
$ kpctl --workspace team-nlp rl logs grpo-run1 --role rollout
```

### 1.2 第三方平台直连边缘日志接口（15 分钟 Ed25519 STS JWT）

先向中心 `kp-hub` 调用 `POST /v1/iam:mintScopedToken` 获取单资源 15 分钟短效 STS JWT，随后直接访问工作负载响应返回的 `endpoints.logStreamUrl`（零 Hub 带宽瓶颈，边缘网关离线验签）：

```http
GET https://logs.ulcb02.ai-platform.com/v1/streams/trj-ulcb02-9f8e7d6c5b?rank=all&attempt=latest&grep=Error
Authorization: Bearer <ed25519_sts_jwt>
Accept: application/x-ndjson
```

返回按行分割的结构化 JSON 流 `{"ts":"...","pod":"...","rank":7,"attempt":2,"stream":"stderr","msg":"..."}`，可直接驱动自研前端多节点分色日志查看器。

## 2. 硬件资源监控与 LLM 推理专项业务指标

### 2.1 四类计算负载核心观测指标速查

| 指标 Profile | 标准化指标键名 | 底层物理/引擎来源 | 排障与调优判读指南 |
| :--- | :--- | :--- | :--- |
| **`gpu`** | `gpu.sm_active_ratio`<br>`gpu.tensor_active_ratio`<br>`gpu.hbm_used_bytes` | [NVIDIA DCGM Exporter](https://docs.nvidia.com/datacenter/dcgm/latest/reference/dcgm-exporter-metrics.html) | 若 `GPU_UTIL` 高但 `tensor_active_ratio` 极低，通常表示陷入通信等待或访存瓶颈而非有效矩阵计算 |
| **`rdma`** | `rdma.tx_bytes_per_sec`<br>`rdma.rx_bytes_per_sec`<br>`nvlink.tx_bytes_per_sec` | DCGM + RDMA HCA 计数器 | 多机 AllReduce 阶段检查各节点收发吞吐是否均衡，识别慢网卡或降速链路 |
| **`llm`** | `llm.ttft_p95_seconds`<br>`llm.itl_p95_seconds`<br>`llm.requests_waiting`<br>`llm.kv_cache_used_ratio`<br>`llm.prefix_cache_hit_ratio` | [vLLM `/metrics`](https://docs.vllm.ai/en/latest/design/metrics/) / SGLang / [llm-d](https://llm-d.ai/docs/operations/observability/model-server-metrics) | • `requests_waiting > 0` 且 `TTFT` 升高：实例饱和，需触发扩容<br>• `requests_waiting == 0` 但 `TTFT` 高：长 Prompt Prefill 算力受限<br>• `kv_cache_used_ratio > 0.9`：显存块逼近上限，随时可能触发请求抢占重算 |
| **`storage`** | `fs.read_bytes_per_sec`<br>`fs.write_bytes_per_sec`<br>`system_disk.used_ratio` | cAdvisor + Kubelet Volume Stats | 检查 DataLoader 是否受限于存储读取吞吐，或开发机系统盘 `upper/` 是否接近容量上限 |

### 2.2 终端即时快照与租户级 Grafana 数据源接入

- **终端实时观测**：执行 `kpctl --workspace team-nlp top train llama3-70b-pretrain --by-rank` 可直接在命令行查看各节点的实时 Tensor Core 利用率、显存水位与跨节点偏斜度。
- **挂载自有 Grafana**：在 Grafana 中新建标准 Prometheus Data Source，将 URL 指向目标集群边缘观测网关：
  ```text
  https://metrics.ulcb02.ai-platform.com/v1/workspaces/team-nlp/prometheus
  ```
  配置鉴权 Header `Authorization: Bearer <ed25519_sts_jwt>` 后即可使用原生 PromQL 自由绘制团队专属监控面板（`kp-o11y-gateway` 离线验签并在语法树层自动锁死 `namespace="ws-{id}"` 租户边界）。

## 3. 配置租户级告警规则（`AlertRule`）

通过声明式 `AlertRule` 为关键训练作业或线上推理服务配置异常检测与 Webhook 通知（如接入飞书、钉钉、Slack 或自研告警中心）：

```yaml
apiVersion: o11y.scclabs.dev/v1alpha1
kind: AlertRule
metadata:
  name: prod-llm-and-train-alerts
  namespace: team-nlp
spec:
  workspace: team-nlp
  webhookURL: https://hooks.kubeport.internal/alert-receiver
  rules:
    - name: TrainJobGPUHang
      targetKind: TrainJob
      exprPreset: gpu_tensor_idle
      threshold: "0.05"
      for: 30m
      severity: critical
      summary: "训练作业 Tensor Core 活跃度连续 30 分钟低于 5%，疑似集合通信死锁"
    - name: InferHighTTFTAndQueue
      targetKind: InferService
      exprPreset: llm_ttft_p95_seconds
      threshold: "2.0"
      for: 5m
      severity: warning
      summary: "在线推理服务 P95 首字延迟超过 2 秒"
```

## 4. 一键故障归因诊断（区分用户代码异常与节点硬件故障）

当多机训练意外中断或推理副本频繁重启时，运行 `kpctl diagnose`（或在 AI Agent 中调用 MCP 工具 `kp_workload_diagnose`）获取整合了生命周期事件、退出码、慢节点分析与底层节点硬件异常的定性报告：

```console
$ kpctl --workspace team-nlp diagnose trainjob/llama3-70b-pretrain -o json
```

系统会自动比对容器运行时间窗与所在物理节点的健康遥测：若期间宿主机上报了 GPU Xid 致命错误、双比特 ECC 显存故障或 RDMA 网卡断链，诊断结果会直接标记 `NODE_GPU_HARDWARE_FAULT`（已自动隔离故障节点并触发重调度），避免研发人员在业务代码上浪费排障时间。
