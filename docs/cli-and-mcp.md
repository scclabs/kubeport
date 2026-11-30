# `kpctl` CLI 与 MCP 使用指南

## 1. 配置与机器模式

- **配置文件与环境变量**：默认读取 `~/.kubeport/config.yaml`，支持环境变量 `KP_SERVER`、`KP_API_KEY`、`KP_NAMESPACE`（兼支持 `KP_WORKSPACE`）。
- **Agent 机器模式（`KP_AGENT=1`）**：禁用交互提示与 ANSI 色彩，默认启用 `-o json`，并以 `{"code","message","hint","retryable"}` 结构化返回错误；所有子命令均支持 `--help-json`。

## 2. 常用领域工作流

```bash
# 1. 登录并检查集群已安装的算子能力与可用算力规格
kpctl auth login --server https://api.example.com --api-key kp_sk_... -n team-a
kpctl version
kpctl capabilities
kpctl types

# 2. 选择存储类型并管理数据卷（自动同步 FileServer/default、STS WebDAV 传输与回收站）
kpctl storageclass                                              # 可用存储类型、访问模式与默认类
kpctl storageclass ceph-fs -n team-a                            # 单类详情（按 Workspace storagePools 过滤）
kpctl volume create datasets --size 50Gi --storage-class ceph-fs
kpctl volume list
kpctl volume update datasets --display-name "训练数据" --expose true
kpctl volume diagnose datasets                                  # PVC Conditions 与 Warning Event
kpctl volume session
kpctl volume cp ./train.py datasets:/train.py
kpctl volume expand datasets --size 100Gi  # 需 StorageClass allowVolumeExpansion=true
kpctl volume trash datasets          # 软删进入回收站
kpctl volume restore datasets        # 从回收站恢复并重新挂载

# 说明：RWO（ReadWriteOnce）卷默认不挂载 FileServer，仅 RWX 卷可 --expose true；
# 删除仍被已停止工作负载或 ModelCache/ModelExport 引用的卷需 `kpctl volume trash --force`。

# 3. 交互式 DevBox 开发机（支持 GPU->CPU 无残留降配与 SSH）
#    默认读取本机 ~/.ssh/id_{ed25519,ecdsa,rsa}.pub，也可通过 --ssh-key 指定
kpctl devbox create pt-dev --image pytorch:25.08 --instance-type gpu-5090-rdma-1x --volume datasets:/data
kpctl devbox ssh pt-dev
kpctl devbox resize pt-dev --instance-type cpu-16c61g
kpctl devbox commit pt-dev --repository harbor.local/team-a/devbox --tag v1

# 4. 镜像构建、模型列表与导出
kpctl image build my-img --base-image alpine:3.20 --script "echo ok" --output harbor.local/team-a/app:v1
kpctl model list
kpctl model export --volume datasets --target harbor.local/team-a/ckpt:v1

# 5. 分布式训练、五合一推理部署与用量汇总
kpctl train submit run-1 --image pytorch:25.08 --instance-type gpu-5090-rdma-1x --workers 1 -- python train.py
kpctl infer deploy qwen --image vllm/vllm-openai:v0.6.0 --instance-type gpu-5090-rdma-1x --route --model-name qwen-2.5 --rate-limit-rpm 60
kpctl infer scale qwen --replicas 2
kpctl usage --group-by workload
```

## 3. 排障、日志与容器执行

`kpctl` 为全部领域工作负载（`devbox`、`traintask`、`traintaskgroup`、`benchmark`、`inferenceservice`、`imagebuild`）提供统一排障入口：

- **4 维一键诊断（`kpctl diagnose <kind>/<name>`）**：聚合工作负载自身 `status`/`conditions`、Kueue `Workload` 排队与接纳状态、关联 Pod 状态与崩溃前最近 50 行容器日志（`previous`），以及同命名空间 Warning `Event` 并推导根因建议。
- **日志流与非交互命令执行**：支持 `--tail`、`--follow`、`--previous`、`--rank`、`--replica`、`--pod` 定位多级衍生 Pod（如 `TrainTask -> TrainJob -> JobSet -> Job -> Pod`）。

```bash
kpctl diagnose devbox/pt-dev -n team-a
kpctl devbox logs pt-dev -n team-a --tail 200 --previous
kpctl devbox exec pt-dev -n team-a -- nvidia-smi
kpctl train logs run-1 -n team-a --rank 0 --follow
kpctl infer exec qwen -n team-a -- ps aux
```

## 4. 能力自适应 MCP 服务（`cli/mcp`）

`KP_AGENT=1 kpctl mcp serve` 启动时探测 `/v1/capabilities` 与 `/v1/whoami`，按权限与集群能力动态暴露最多 **11** 个 STDIO MCP 工具：

- `kp_capabilities`、`kp_instancetypes_list`、`kp_volume_manage`、`kp_volume_transfer`
  - `kp_volume_manage` 的 `action` 覆盖 `classes`（存储目录）、`create`、`list`、`get`、`update`、`trash`、`restore`、`expand`、`diagnose`，`force=true` 可越过已停止工作负载的引用保护。
- `kp_devbox_manage`、`kp_imagebuild_manage`、`kp_model_manage`、`kp_traintask_manage`、`kp_infer_manage`
- `kp_workload_diagnose`、`kp_workload_logs_exec`
