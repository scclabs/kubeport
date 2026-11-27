# 用户使用指南：交互式开发机（`DevBox`）

`DevBox` 为 AI 工程师提供支持**零配置一键拉起、持久化系统盘与代码空间、CPU/GPU 跨池无损改配、SSH 自动唤醒直连，以及增量系统盘一键固化为训练/推理镜像**的交互式开发环境。

---

## 1. 最简使用流：零配置创建与 SSH 自动唤醒连接

当管理员已为集群配置默认 `ClusterImage`、工作空间已绑定 `ResourcePool` 与 SSH 公钥时，只需指定开发机名称即可创建：

```console
# 1. 仅传名称即可创建并等待就绪（自动选择推荐基础镜像、最小兼容规格与资源池）
$ kpctl --workspace team-nlp devbox create mybox --wait

# 2. 直接建立 SSH 连接（若开发机处于休眠 Paused 状态，将自动调用开机并等待端口就绪后直连）
$ kpctl --workspace team-nlp devbox ssh mybox

# 3. 暂不希望自动开机时可加上 --no-wake（仅在 Running 时连接）
$ kpctl --workspace team-nlp devbox ssh mybox --no-wake

# 4. 手动休眠释放 GPU/CPU 算力（系统盘与 /workspace 代码完整保留）
$ kpctl --workspace team-nlp devbox stop mybox
```

- 默认未主动使用（无活跃 SSH 会话）超过 **30 分钟** 时，平台会自动将开发机置为 `Paused` 并释放显卡配额；下次执行 `kpctl devbox ssh mybox` 会自动唤醒。可通过 `--idle-shutdown 0` 关闭自动休眠。

---

## 2. 显式指定镜像、规格与统一挂载存储卷（`-v`）

需要明确指定 GPU 规格、目标资源池或挂载并行存储 / 云盘 / 公共数据时，可组合短参数：

```console
# 指定资源池 (-p)、规格 (-t)、基础镜像、系统盘容量及多类存储卷挂载
$ kpctl --workspace team-nlp devbox create qwen-dev \
    -p h800-rdma \
    -t gpu-h800-1x \
    --image harbor.kubeport.internal/public/pytorch:2.5-cuda12.4 \
    --system-disk-gib 100 \
    --idle-shutdown 60 \
    -v shared-lustre:/workspace/shared \
    -v scratch-disk:/mnt/scratch \
    -v imagenet-1k:/data/imagenet:ro \
    --wait
```

### 卷参数说明

| 参数 | 语义与格式 | 说明 |
| :--- | :--- | :--- |
| `-v`, `--volume` | `NAME[:MOUNT_PATH[:ro]]` | **自动识别卷类型**：控制器按 `SharedVolume → CloudDisk → PublicData → PVC` 顺序自动匹配；省略挂载路径时默认挂在 `/mnt/<NAME>`。 |
| `--shared-volume` | `NAME[:MOUNT_PATH[:ro]]` | 显式声明挂载工作空间授权的共享并行存储（RWX）。 |
| `--cloud-disk` | `NAME[:MOUNT_PATH[:ro]]` | 显式声明挂载独占块云盘 `CloudDisk`（RWO）。 |
| `--pvc` | `NAME[:MOUNT_PATH[:ro]]` | 显式声明挂载工作空间内标准 `PersistentVolumeClaim`。 |

### 等价 `kp-apiserver` REST API 调用

支持工作空间路径 `POST /v1/workspaces/{ws}/devboxes`（或带工作空间头的 `POST /v1/devboxes`）：

```bash
# 极简创建请求（其余字段全部由控制器按策略自动填充）
curl -X POST "https://api.kubeport.internal/v1/workspaces/team-nlp/devboxes" \
  -H "Authorization: Bearer ${KP_TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{ "name": "mybox" }'

# 显式指定规格、队列与挂载卷（省略 volume.kind 时自动识别卷类型）
curl -X POST "https://api.kubeport.internal/v1/workspaces/team-nlp/devboxes" \
  -H "Authorization: Bearer ${KP_TOKEN}" \
  -H "Idempotency-Key: devbox-qwen-dev-001" \
  -H "Content-Type: application/json" \
  -d '{
    "name": "qwen-dev",
    "resourcePool": "h800-rdma",
    "instanceType": "gpu-h800-1x",
    "image": "harbor.kubeport.internal/public/pytorch:2.5-cuda12.4",
    "systemDiskGiB": 100,
    "idleShutdownMinutes": 60,
    "volumes": [
      { "name": "shared-lustre", "mountPath": "/workspace/shared" },
      { "kind": "cloudDisk", "name": "scratch-disk", "mountPath": "/mnt/scratch" }
    ]
  }'
```

> **提示**：查询详情（`kpctl devbox get mybox` / `GET /v1/devboxes/mybox`）时，控制器已解析出的实际镜像、资源池、规格和队列会直接体现在 `status.activeImage`、`status.resourcePool`、`status.instanceType` 与 `status.queue` 中；`DevBox` 默认运行在按需 `ondemand` 队列，不允许使用可被随时抢占的 `spot` 队列。

---

## 3. CPU ↔ GPU 跨池无损改配（`resize`）

平时使用轻量 CPU 规格编写、Lint 或预处理代码；需要跑单卡/多卡调测时原地切换至 GPU 规格，再切回 CPU 释放显卡：

```console
# 仅传目标规格 -t：未传 -p 时自动匹配支持该 GPU 规格的兼容资源池
$ kpctl --workspace team-nlp devbox resize mybox -t gpu-h800-1x

# 或显式指定目标资源池与规格
$ kpctl --workspace team-nlp devbox resize mybox -p elastic-cpu -t cpu-0gpu-8c32g
```

等价 REST API：

```bash
curl -X POST "https://api.kubeport.internal/v1/workspaces/team-nlp/devboxes/mybox:resize" \
  -H "Authorization: Bearer ${KP_TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{ "instanceType": "gpu-h800-1x" }'
```

改配会平滑重建 Pod 并等待旧节点 RWO 块盘卸载完成后再挂载新节点，`upper/` 中的系统软件包与 `/workspace` 代码目录完整保留。

---

## 4. 增量系统盘固化为 OCI 镜像（免 Dockerfile）

调试环境配置完毕后，无需手写 `Dockerfile` 或重传基础镜像，直接将系统盘 `upper/` 增量层追加至当前运行镜像并推送至仓库：

```console
$ kpctl --workspace team-nlp image commit mybox \
    --target harbor.kubeport.internal/team-nlp/qwen-train:v1 \
    --wait
```

等价 REST API：

```bash
curl -X POST "https://api.kubeport.internal/v1/workspaces/team-nlp/devboxes/mybox:commitImage" \
  -H "Authorization: Bearer ${KP_TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{ "targetImage": "harbor.kubeport.internal/team-nlp/qwen-train:v1" }'
```

固化完成后即可将 `harbor.kubeport.internal/team-nlp/qwen-train:v1` 直接用于 `TrainJob` 分布式训练或 `InferService` 在线推理。
