# 日志、容器执行与诊断

`kpctl` 与 `kp-apiserver` 支持直接对裸 `Pod` 以及更高层级 CRD（如 `DevBox`、`TrainTask`、`InferenceService` 等）执行日志跟踪与容器内命令执行：

- **日志流（`:logs`）**：
  ```bash
  kpctl logs pod/worker-0 -n team-a --tail 200 --previous
  kpctl logs devbox/my-box -n team-a --follow
  ```
- **非交互式命令执行（`:exec`）**：
  ```bash
  kpctl exec pod/worker-0 -n team-a -- nvidia-smi
  kpctl exec traintask/run-1 -n team-a --rank 0 -- ps aux
  ```
- **服务端解析机制**：`kp-apiserver` 自动沿 Kubernetes `ownerReferences` 最多向下溯源 2 层，并结合标准 Rank/Workload 标签精确匹配目标 Pod。
