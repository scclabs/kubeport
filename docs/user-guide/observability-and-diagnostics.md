# 日志、容器执行与诊断

`kpctl` 与 `kp-apiserver` 为全部高层领域工作负载（`DevBox`、`TrainTask`、`TrainTaskGroup`、`BenchmarkSuite`、`InferenceService`、`ImageBuild`）提供统一日志流、非交互命令执行与 4 维诊断汇总：

- **4 维一键诊断（`:diagnose` / `kpctl diagnose`）**：
  ```bash
  kpctl diagnose devbox/pt-dev -n team-a
  kpctl diagnose traintask/run-1 -n team-a
  kpctl diagnose inferenceservice/qwen -n team-a
  ```
  `POST|GET /v1/namespaces/{namespace}/{collection}/{name}:diagnose` 聚合以下 4 维排障信号并推导根因建议：
  1. 工作负载自身 `status` / `phase` / `conditions`。
  2. Kueue `Workload` 排队与接纳状态（是否处于 Quota 不足或等待 Admission）。
  3. 关联 Pod 运行阶段、容器 Waiting/Terminated 原因及最近崩溃前容器日志（`previous` 50 行）。
  4. 同命名空间关联 Kubernetes Warning `Event` 时间线。

- **日志流（`:logs`）与非交互式命令执行（`:exec`）**：
  ```bash
  kpctl devbox logs pt-dev -n team-a --tail 200 --previous
  kpctl devbox exec pt-dev -n team-a -- nvidia-smi
  kpctl train logs run-1 -n team-a --rank 0 --follow
  kpctl infer exec qwen -n team-a -- ps aux
  ```
  顶层 `kpctl logs` 与 `kpctl exec` 接受同一组领域 Kind（`devbox/`、`traintask/`、`traintaskgroup/`、`benchmark/`、`inferenceservice/`、`imagebuild/`），不提供裸 `Pod` 入口。

- **通用 N 跳工作负载图解析（`apiserver/cache/ownergraph.go`）**：
  `kp-apiserver` 沿 Kubernetes `ownerReferences` 从目标工作负载向下遍历 UID 归属图（最多 8 跳），覆盖诸如 `TrainTask -> TrainJob (Kubeflow Trainer) -> JobSet -> batch/v1 Job -> Pod` 与 `InferenceService -> LeaderWorkerSet / Deployment -> StatefulSet / ReplicaSet -> Pod` 等多级链路，并结合 `rank`、`replica`、`role`、`pod` 查询条件与通用工作负载标签精确选定目标 Pod。
