# 用户使用指南（七）：计算负载日志检索、链路诊断与外部可观测对接

本指南介绍如何通过 `kp-apiserver` 统一接口、`kpctl` CLI、内置 MCP 工具与 Web 控制台，查看开发机（`DevBox`）、分布式训练（`TrainJob`）、推理服务（`InferService`）、镜像构建（`ImageBuild`）与强化学习（`RLJob`）的实时日志、诊断训练 Hang 调用栈、排查状态/事件异常，以及对接第三方 Prometheus / VictoriaMetrics / VictoriaLogs 可观测采集栈。

> **接口边界说明**：
> - KubePort 统一通过集群内置的无状态 `kp-apiserver` 对外提供控制面与 STS 签发接口，底层 Kubernetes Operator 与 CRD 不对外裸露；
> - `kp-apiserver` 聚焦控制面与实时容器流接口（`:logs`、`TrainJob` `:exec` & `:dumpStacks`），单集群底座保持无外部数据库极简形态，长期历史日志与 GPU/LLM 时序指标持久化建议复用集群外部的 VictoriaMetrics / VictoriaLogs / Prometheus。

---

## 1. 实时流式日志查看（`:logs`）

可通过 `kpctl` CLI、REST 端点 `GET /v1/workspaces/{ws}/{collection}/{name}:logs`（支持 `DevBox` / `TrainJob` / `InferService` / `RLJob` / `Sandbox` / `ImageBuild`）或 MCP 工具 `kp_logs` 实时查看当前存活 Pod 日志：

```console
# 1. 实时跟踪训练任务、开发机、推理服务或 RL 作业日志
$ kpctl --workspace team-nlp train logs llama3-70b-pretrain -f
$ kpctl --workspace team-nlp train logs llama3-70b-pretrain --tail 500
$ kpctl --workspace team-nlp infer logs qwen25-coder-32b --tail 200
$ kpctl --workspace team-nlp devbox logs qwen-dev --tail 100
$ kpctl --workspace team-nlp rl logs grpo-run1 -f

# 2. 查看工作负载状态与阶段诊断信息
$ kpctl --workspace team-nlp get trainjobs llama3-70b-pretrain -o json
$ kpctl --workspace team-nlp rl status grpo-run1
```

> 提示：`:logs` 直接读取集群内当前存活 Pod 的实时容器输出流；若历史训练因重试（`attempt`）已重建旧 Pod，建议将长周期容器日志统一通过节点采集器（如 `vlagent` / Fluent Bit）归档到集群外部的 VictoriaLogs / Loki。

---

## 2. 分布式训练 Hang 原地排障（`:exec` 与 `:dumpStacks`）

当多机 `TrainJob` 发生集合通信卡死（NCCL Hang）且所有 Rank 日志均静默时，可通过 `kpctl train exec` 在指定 Rank 容器执行诊断命令，或使用 `kpctl train dumpstacks` 一次性抓取全组所有 Rank 的调用栈并由服务端按归一化调用栈自动聚类折叠：

```console
# 1. 在指定 rank 容器执行一条即时诊断命令（JSON 返回 stdout/stderr/exitCode，默认 rank 0）
$ kpctl --workspace team-nlp train exec llama3-70b-pretrain --rank 7 -- nvidia-smi -q -d TEMPERATURE

# 2. 一键采集全组全部 rank 的 Python/进程调用栈并自动聚类（默认使用镜像内置 py-spy）
$ kpctl --workspace team-nlp train dumpstacks llama3-70b-pretrain --timeout 20s

# 3. 镜像未预装 py-spy 时传入自定义采样命令
$ kpctl --workspace team-nlp train dumpstacks llama3-70b-pretrain -- \
    sh -c 'gdb -p 1 -batch -ex "thread apply all bt"'
```

---

## 3. 对接集群外部监控与日志栈的契约标签

若集群部署了 [NVIDIA DCGM Exporter](https://docs.nvidia.com/datacenter/cloud-native/gpu-telemetry/latest/dcgm-exporter.html)、[vLLM `/metrics`](https://docs.vllm.ai/en/latest/design/metrics/)、Prometheus / [VictoriaMetrics](https://docs.victoriametrics.com/) 与 [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/)，所有工作负载 Pod 均携带以下 KubePort 标准化契约标签，方便在外部监控规则（如 `vmalert` / PrometheusRule）与 Grafana 面板中按工作空间与作业维度精确筛选：

| 标签 / 注解键名 | 说明 |
| :--- | :--- |
| `workspace.scclabs.dev/name` | 所属工作空间名称（与运行期 Namespace 一致） |
| `kubeport.scclabs.dev/workload-kind` | 负载类型（`devbox` \| `train` \| `infer` \| `rl` \| `sandbox` \| `imagebuild`） |
| `kubeport.scclabs.dev/job` / `kubeport.scclabs.dev/rank` | `TrainJob` 作业名与 0 基 Rank 序号 |
| `kubeport.scclabs.dev/service` / `track` / `role` | `InferService` 服务名、`stable`/`canary` 轨道与 `prefill`/`decode` 角色 |

> 说明：如运维团队独立部署了接受 `kp-apiserver` 15 分钟 Ed25519 STS JWT 的边缘监控/日志代理，可通过 `POST /v1/sts/token`（别名 `/v1/iam:mintScopedToken`）换取短效令牌，由边缘代理定期拉取 `GET /.well-known/jwks.json` 完成离线验签。

---

## 4. 状态与故障码排障顺序

当计算负载排队不前、发生抢占或频繁重启时，可按以下顺序快速定位：
1. 查看对象状态详情：`kpctl --workspace team-nlp get <kind> <name> -o json` 查看 `status.phase`、`status.conditions`（如 `GangAdmitted`、`QuotaReady`、`InvalidVolume`）以及诊断注解 `metadata.annotations["kubeport.scclabs.dev/diagnosis-code"]`（常见如 `QUOTA_PREEMPTED` 被高优任务抢占、`TIDAL_RECLAIMED` 潮汐池预警回收、`OOM_KILLED`）；
2. 拉取实时日志与栈归因：执行 `kpctl --workspace team-nlp train logs <name> --tail 500` 或 `kpctl train dumpstacks <name>`（或调用 MCP 工具 `kp_logs` / `kp_train_dump_stacks`）；
3. 排查硬件与节点池约束：检查 `TrainJob.status.suspectedBadNodes` 与 `kpctl cluster capacity` 中 `ResourcePool` 的可用卡槽与健康节点数。
