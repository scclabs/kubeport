# 用户使用指南：交互式开发机（`DevBox`）

`DevBox` 为 AI 工程师提供支持**零配置一键拉起、持久化系统盘与代码空间、CPU/GPU 跨池无损改配、SSH 自动唤醒直连，以及增量系统盘一键固化为训练/推理镜像**的交互式开发环境。

---

## 1. 最简使用流：零配置创建与 SSH 自动唤醒连接

当管理员已为集群配置默认 `ClusterImage` 且工作空间已绑定 `ResourcePool` 时，只需指定开发机名称即可创建（`kpctl devbox create` 会自动加载本机 `~/.ssh/id_ed25519.pub` 或 `~/.ssh/id_rsa.pub` 写入 `spec.access.ssh.publicKeys`）：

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

## 2. 创建前查看工作空间配额与规格剩余可启动数量

创建开发机前，可查看当前工作空间各 `InstanceType` 与自身配额取交集后的真实可启动数量（按单节点连续空卡 + 可抢占 Spot 计算，避免碎片误导）：

```console
# 1. 查看工作空间逻辑配额余量及各规格可启动台数（state: available / queue_required / exceeds_quota）
$ kpctl --workspace team-nlp workspace capacity

# 2. 按工作空间视角列出各规格实时可启动台数、碎片/排队原因与剩余 GPU 配额
$ kpctl cluster capacity -w team-nlp
```

---

## 3. 按规格创建（逻辑池自动路由）与原生 PVC 存储卷挂载（`-v`）

日常使用只需指定 `-t <instanceType>`，无需关心底层物理资源池名称（默认自动接入工作空间的 `ondemand` 逻辑队列）；仅在使用专属独占池或自定义子队列时，才需额外指定 `-p` / `--queue`：

```console
# 推荐：仅指定规格 (-t)、基础镜像、系统盘配额及原生 PVC 挂载，由逻辑池自动路由物理资源
$ kpctl --workspace team-nlp devbox create qwen-dev \
    -t gpu-h800-1x \
    --image harbor.kubeport.internal/public/pytorch:2.5-cuda12.4 \
    --system-disk-gib 100 \
    --idle-shutdown 60 \
    -v kp-sharedvolume-shared-lustre:/workspace/shared \
    -v kp-clouddisk-scratch-disk:/mnt/scratch \
    -v kp-publicdata-imagenet-1k:/data/imagenet:ro \
    --wait

# 可选：自定义系统盘 StorageClass、禁用 /workspace 持久化，或显式传公钥文件
$ kpctl --workspace team-nlp devbox create qwen-vip \
    -p team-nlp-h800-ded \
    --queue ondemand \
    -t gpu-h800-8x \
    --system-disk-storage-class fast-nvme \
    --ssh-key-file ~/.ssh/id_ed25519.pub
```

### 卷与系统盘/SSH 参数说明

| 参数 | 语义与格式 | 说明 |
| :--- | :--- | :--- |
| `-v`, `--volume`, `--pvc` | `CLAIM_NAME[:MOUNT_PATH[:ro]]` | 挂载同工作空间下的 Kubernetes `PersistentVolumeClaim`（共享盘 `kp-sharedvolume-<name>`、云盘 `kp-clouddisk-<name>`、公共数据 `kp-publicdata-<name>` 或自建 PVC）；省略路径时按平台注解或 `/mnt/<claim>` 挂载。 |
| `--system-disk-gib` | `int32` | 系统盘初始大小（GiB，写入 `spec.systemDisk.sizeGiB`），创建后仅允许单向扩容。 |
| `--system-disk-storage-class` | `string` | 系统盘 `StorageClass`（写入 `spec.systemDisk.storageClassName`），创建后不可变更；留空使用集群默认值。 |
| `--no-persist-workspace` | `bool` | 关闭 `/workspace` 独立持久化子路径（设 `spec.systemDisk.persistWorkspace: false`）。 |
| `--retention-days` | `int32` | 停机后系统盘自动释放天数（写入 `spec.systemDisk.retentionDaysAfterStop`，默认 `0` 永久保留）。 |
| `--port` | `NAME:PORT[/HTTP\|GRPC]` | 暴露具名服务端口（可重复，写入 `spec.access.ports[]`）。 |
| `--max-runtime-hours` | `int32` | 单次连续运行小时上限，超时自动挂起（写入 `spec.lifecycle.maxRuntimeHours`，默认 `0` 不限）。 |
| `--ssh-key`, `--ssh-key-file`, `--no-default-ssh-key` | `string` / `path` / `bool` | 指定授权的 OpenSSH 公钥（写入 `spec.access.ssh.publicKeys`）；均省略时默认读取 `~/.ssh/id_ed25519.pub` 或 `~/.ssh/id_rsa.pub`。 |

### 等价 `kp-apiserver` REST API 调用

支持工作空间路径 `POST /v1/workspaces/{ws}/devboxes`（或带工作空间头的 `POST /v1/devboxes`）：

```bash
# 查询当前工作空间各规格真实剩余可启动台数（Web 控制台与 CLI 同源接口）
curl -H "Authorization: Bearer ${KP_TOKEN}" \
  "https://api.kubeport.internal/v1/inventory?workspace=team-nlp"

# 极简创建请求（其余字段全部由控制器按策略自动填充）
curl -X POST "https://api.kubeport.internal/v1/workspaces/team-nlp/devboxes" \
  -H "Authorization: Bearer ${KP_TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{ "name": "mybox" }'

# 按规格创建并配置系统盘、访问端口与生命周期策略（不传 resourcePool，走默认逻辑池与按需队列）
curl -X POST "https://api.kubeport.internal/v1/workspaces/team-nlp/devboxes" \
  -H "Authorization: Bearer ${KP_TOKEN}" \
  -H "Idempotency-Key: devbox-qwen-dev-001" \
  -H "Content-Type: application/json" \
  -d '{
    "name": "qwen-dev",
    "instanceType": "gpu-h800-1x",
    "image": "harbor.kubeport.internal/public/pytorch:2.5-cuda12.4",
    "systemDisk": {
      "sizeGiB": 100
    },
    "access": {
      "ssh": {
        "publicKeys": ["ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA... dev@laptop"]
      },
      "ports": [
        { "name": "jupyter", "port": 8888, "protocol": "HTTP" }
      ]
    },
    "lifecycle": {
      "idleShutdownMinutes": 60
    },
    "volumes": [
      { "claimName": "kp-sharedvolume-shared-lustre", "mountPath": "/workspace/shared" },
      { "claimName": "kp-clouddisk-scratch-disk", "mountPath": "/mnt/scratch" }
    ]
  }'
```

> **提示**：查询详情（`kpctl devbox get mybox` / `GET /v1/devboxes/mybox`）时，控制器已解析出的实际镜像、资源池、规格和队列会直接体现在 `status.activeImage`、`status.resourcePool`、`status.instanceType` 与 `status.queue` 中；`DevBox` 默认运行在按需 `ondemand` 队列，不允许使用可被随时抢占的 `spot` 队列。

---

## 4. CPU ↔ GPU 跨池无损改配（`resize`）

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

## 5. 增量系统盘固化为 OCI 镜像（免 Dockerfile）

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
