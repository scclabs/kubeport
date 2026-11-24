# 用户使用指南（七）：计算负载日志检索、GPU/LLM 监控与故障归因诊断

本指南介绍如何通过 `kp-apiserver` 统一接口、Web 控制台、`kpctl` CLI 以及持 15 分钟 Ed25519 STS JWT 直连边缘可观测网关（含第三方 Grafana 数据源），实时或回溯查看开发机（`DevBox`）、分布式训练（`TrainJob`）、推理服务（`InferService`）与强化学习（`RLJob`）的日志、硬件/引擎监控指标与故障归因报告（架构细节见 [可观测性子模块设计](../design/observability.md)）。

> **接口边界与实现状态提示**：
> - KubePort 统一通过集群内置的无状态 `kp-apiserver` 对外提供控制面与 STS 签发接口，底层 Kubernetes Operator 与 CRD 不对外裸露。
> - **当前已实现**：`kpctl devbox|train|infer|rl logs NAME [-f] [--tail N]`、`kpctl get` / `kpctl train get` / `kpctl rl status`、MCP 工具 `kp_logs`、`POST /v1/sts/token`（别名 `/v1/iam:mintScopedToken`）及 `GET /.well-known/jwks.json`。
> - **规划中的可观测扩展**：下文的边缘 `kp-o11y-gateway` 多维过滤参数（`--rank` / `--attempt` / `--grep` / `--role`）、`kpctl top`、`kpctl diagnose`、`AlertRule`（`o11y.scclabs.dev`）属于可观测性架构设计规范（详见 [可观测性子模块设计](../design/observability.md)）。

## 1. 实时流与历史归档日志检索

### 1.1 命令行实时日志与状态排查（当前可用）

```console
# 1. 实时跟踪训练任务、开发机、推理服务或 RL 作业日志
$ kpctl --workspace team-nlp train logs llama3-70b-pretrain -f
$ kpctl --workspace team-nlp train logs llama3-70b-pretrain --tail 500
$ kpctl --workspace team-nlp infer logs qwen25-coder-32b --tail 200
$ kpctl --workspace team-nlp rl logs grpo-run1 -f

# 2. 查看工作负载状态与阶段诊断信息
$ kpctl --workspace team-nlp train get llama3-70b-pretrain
$ kpctl --workspace team-nlp rl status grpo-run1
```

### 1.2 边缘可观测网关直连规范（15 分钟 Ed25519 STS JWT，目标架构）

接入集群部署的 [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/) / 边缘可观测网关时，先向 `kp-apiserver` 调用 `POST /v1/sts/token`（兼容别名 `POST /v1/iam:mintScopedToken`）获取单资源 15 分钟短效 STS JWT，随后携带令牌直连边缘网关（由边缘网关缓存 `GET /.well-known/jwks.json` 离线验签）：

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

### 2.2 租户级 Grafana 数据源接入（规划中的边缘网关能力）

- **挂载自有 Grafana**：在对接实现 `kp-o11y-gateway` 规范的边缘观测网关后，可在 Grafana 中新建标准 Prometheus Data Source 指向：
  ```text
  https://metrics.ulcb02.ai-platform.com/v1/workspaces/team-nlp/prometheus
  ```
  配置鉴权 Header `Authorization: Bearer <ed25519_sts_jwt>` 后即可使用原生 PromQL 绘制团队专属监控面板（边缘网关离线验签并在语法树层锁死 `namespace` 租户边界）。
- **规划中的 CLI 扩展**：`kpctl top` 实时终端指标快照与 `kpctl diagnose` / `kp_workload_diagnose` 一键故障归因将在后续版本与 `kp-o11y-gateway` 一并交付。

## 3. 租户级告警规则设计参考（规划中）

> 说明：独立 `o11y.scclabs.dev` / `AlertRule` CRD 尚未内置于当前核心 Operator；当前生产环境建议直接基于集群已部署的 Prometheus / VictoriaMetrics `vmalert` 并按 `workspace.scclabs.dev/name` 标签配置告警规则与 Webhook 通知。以下为规划中的声明式配置规范参考：

```yaml
# 目标设计示例（规划中）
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

## 4. 故障归因排障建议

当多机训练意外中断或推理副本频繁重启时，可按以下顺序快速定位：
1. 运行 `kpctl --workspace team-nlp train get <name>`（或 `kpctl get <kind> <name> -o json`）查看最新 `status.phase`、`status.conditions`、`status.diagnosis` 以及注解 `metadata.annotations["kubeport.scclabs.dev/diagnosis-code"]`（如 `QUOTA_PREEMPTED` / `OOM_KILLED`）；
2. 运行 `kpctl --workspace team-nlp train logs <name> --tail 500`（或经由 AI Agent 调用 MCP 工具 `kp_logs`）检查业务异常栈与集合通信告警；
3. 结合集群节点 DCGM / 硬件健康监控区分用户代码问题与宿主机 GPU/RDMA 故障。
