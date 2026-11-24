# 用户使用指南（三）：交互式开发机（`DevBox`）与纯 CPU 实例规格

本指南介绍如何基于 KubePort 的**算存状态解耦机制**使用统一的交互式开发机（`DevBox`）：在数据准备、代码同步与环境编译阶段选择**纯 CPU 资源池 + CPU 实例规格**，需要上卡调试时通过**跨池无损改配（`resize`）**一键切换至 GPU 资源池，在完整保留软件环境的前提下最大化集群加速卡周转效率。

> **接口边界提示**：KubePort 统一通过集群内置的无状态 `kp-apiserver`（REST API、`kpctl` CLI 与 Web 控制台）对外提供对接，底层 Kubernetes Operator 与 CRD 不对外裸露。下文命令均通过 `kpctl` 或 `kp-apiserver` `/v1` API 提交并由控制面自动编排。

## 1. 使用纯 CPU 规格 `DevBox` 处理非 GPU 前置工作

在进行 Git 仓库整理、小规模数据清洗脚本验证、外部权重同步（`huggingface-cli` / `modelscope` / `rsync`）或镜像检查（`crane`）时，无需申请宝贵的 GPU 节点槽位，直接在集群纯 CPU 辅助资源池（如 `cpu-aux`）上选择 CPU `InstanceType`（`gpu` 为 `0` 或省略，如 `cpu-2c4g`）启动 `DevBox` 即可：

```console
# 在纯 CPU 辅助池创建轻量工作台开发机（0 GPU，挂载共享存储与工具箱镜像）
$ kpctl --workspace team-nlp devbox create alice-workbench \
    --pool cpu-aux \
    --instance-type cpu-2c4g \
    --image harbor.kubeport.internal/public/devbox-cpu-toolbox:latest \
    --system-disk-gib 50 \
    --idle-shutdown 15 \
    --wait
```

- **物理隔离与防挤占**：通过选择纯 CPU 资源池（而非停留在 GPU 池内开 `0` 卡容器），Pod 直接调度至通用 CPU 节点，彻底避免挤占 GPU 节点的 CPU/内存配额导致多卡训练作业产生碎片。
- **GPU 不可见兜底**：对于所有 CPU 实例规格（`gpu: 0` 或未设置 `gpu`），控制面会自动向容器注入 `NVIDIA_VISIBLE_DEVICES=void`（除非用户显式覆盖），即使个别集群允许在共享 GPU 节点池上运行无卡开发机，也不会暴露宿主机 GPU 设备。
- **随时原地升配上卡**：由于采用统一的 `DevBox` 资源模型与持久化系统盘，当数据与代码准备就绪后，既可以新开 GPU `DevBox`，也可以直接对当前实例执行跨池 `resize` 切到 GPU 池，零重建软件环境。

## 2. 开发机全生命周期管理（创建、挂起唤醒、跨池/跨规格无损迁移）

### 2.1 创建与远程接入开发机

```console
# 创建 GPU 开发机并同步等待 Pod 与 SSH 路由就绪
$ kpctl --workspace team-nlp devbox create llm-lab \
    --pool h800-rdma \
    --instance-type gpu-h800-1x \
    --image harbor.kubeport.internal/public/pytorch:2.5-cuda12.4 \
    --system-disk-gib 100 \
    --idle-shutdown 30 \
    --wait

# 查看开发机运行阶段、调度节点与 SSH 网关入口坐标
$ kpctl --workspace team-nlp devbox list

# 通过集群 SSH 网关一键进入终端或远程执行单条诊断命令
$ kpctl --workspace team-nlp devbox ssh llm-lab
$ kpctl --workspace team-nlp devbox ssh llm-lab -- nvidia-smi
```

使用 **VS Code / Cursor Remote-SSH** 时，只需将 `kpctl devbox list` 返回的 `SSHHost` 与 `SSHPort` 配置进本地 SSH Host 条目即可直接远程挂载项目目录断点调试。

### 2.2 三层存储职责分工规范

根据底层存储介质的随机 IOPS 与多机并发读写特征，请按数据属性分层存放：

| 存储层级 | 底层物理介质与生命周期 | 推荐存放内容 | 工程边界约束 |
| :--- | :--- | :--- | :--- |
| **持久化系统盘** | 独立块存储 PVC `{devbox}-system`（`upper/` 增量层，默认 `100GiB`），**挂起、唤醒、跨池/跨规格迁移均完整保留**，随 `DevBox` 删除而回收 | Conda / uv 虚拟环境、编译算子库、Shell/IDE 配置、轻量调试源码 | **切勿向系统盘写入数十 GB 权重或大型语料**，保持增量层精简以便秒级快照导出为训练镜像 |
| **共享并行存储 (`SharedVolume`)** | Lustre / GPFS 全闪并行文件系统，同租户跨开发机、训练、推理多节点并发互通 | 基础与微调权重、训练语料、Checkpoint 归档、多机共享工程目录 | 手动挂起开发机前请确认无未刷盘的后台写操作 |
| **对象存储直挂 (`ObjectMount`, GeeseFS)** | 基于 [GeeseFS](https://github.com/yandex-cloud/geesefs) Native Sidecar 直挂同租户 `ObjectMount` 声明的 S3/TOS/OSS/MinIO Bucket；支持可选本地磁盘缓存（`cacheSizeGiB`）、内存缓存上限（`memoryLimitMB`）与自定义 GeeseFS 参数（`extraArgs`），主容器保持无特权且不暴露 AK/SK | 海量原始数据集、远程模型权重、跨集群/跨可用区共享归档文件 | 适合高吞吐顺序读与中大文件读写；高随机小文件写入场景建议使用系统盘或共享并行存储 |

> **说明**：`DevBox` 不再支持挂载个人云盘 `CloudDisk`；如需长期保存或跨实例共享实验数据，请先在租户空间创建 `ObjectMount` 并通过 `kind: objectMount` 直接挂载，或使用 `SharedVolume`。

#### 通过 `ObjectMount` 直接挂载对象存储

```yaml
# 1. 在租户空间声明 ObjectMount（凭据 Secret 需包含 access-key 和 secret-key；公开匿名桶可省略 credentialSecretRef）
apiVersion: storage.scclabs.dev/v1alpha1
kind: ObjectMount
metadata:
  name: training-bucket
  namespace: team-nlp
spec:
  workspace: team-nlp
  type: S3
  endpoint: https://s3.amazonaws.com
  bucket: my-datasets
  prefix: nlp/v1
  region: us-east-1
  credentialSecretRef: s3-creds
  mountPath: /mnt/datasets
  readOnly: true
  cacheSizeGiB: 20
  memoryLimitMB: 2048
```

```console
# 2. 创建开发机时通过 --object-mount 挂载（格式：NAME[:MOUNT_PATH[:ro]]）
$ kpctl --workspace team-nlp devbox create llm-lab \
    --pool h800-rdma \
    --instance-type gpu-h800-1x \
    --image harbor.kubeport.internal/public/pytorch:2.5-cuda12.4 \
    --object-mount training-bucket:/mnt/s3-data:ro
```

### 2.3 挂起释放算力与 CPU ↔ GPU 跨池无损热切换

- **挂起（`stop`）与唤醒（`start`）**：暂停工作时运行 `kpctl --workspace team-nlp devbox stop llm-lab`，控制器立即销毁计算 Pod 将 100% 的 GPU/CPU/内存归还资源池，仅保留 `{devbox}-system` 系统盘；执行 `kpctl --workspace team-nlp devbox start llm-lab` 即可基于同一系统盘原样拉起。
- **跨资源池与硬件规格无损热迁移（`resize`）**：在阅读代码、编译 C++/CUDA 扩展或分析实验日志阶段，可将实例直接切换至纯 CPU 资源池与 CPU 规格（释放整台 GPU 节点的显卡、CPU 与内存槽位）；待需要上卡验证时再一键切回 GPU 资源池与单卡/多卡规格（要求系统盘网络块存储在同可用区跨 CPU/GPU 节点互通）：
  ```console
  # 切换至纯 CPU 资源池与 CPU 规格，彻底释放 GPU 节点算力，保留全部已安装环境
  $ kpctl --workspace team-nlp devbox resize llm-lab \
      --pool cpu-aux \
      --instance-type cpu-8c32g

  # 进入模型显存验证阶段，无损切回 GPU 资源池双卡规格
  $ kpctl --workspace team-nlp devbox resize llm-lab \
      --pool h800-rdma \
      --instance-type gpu-h800-2x
  ```
  > 若在同一资源池内升降规格（如 `gpu-h800-1x` ↔ `gpu-h800-2x`），可省略 `--pool` 参数。
- **空闲自动挂起保护**：`idleShutdownMinutes`（默认 `30` 分钟）在检测到连续无活跃连接超时后自动将实例置为 `Paused`；如需执行无人值守长任务可显式设为 `0`。

## 3. 网关路由暴露（SSHRoute / GatewayRoute）、`CPUSet` 物理核亲和与仓库免密推送

1. **SSH 路由与 L7 调试端口（Jupyter / TensorBoard / Gradio）暴露**：
   - 如需绑定特定共享/专属 `SSHGateway` 或限制客户端来源网段（`allowedCIDRs`/`deniedCIDRs`），可声明 `SSHRoute`（`targetKind: devbox`、`spec.gatewayRef`、`authMode: public-key`）；
   - 在 `DevBox.spec.extraPorts` 中声明目标端口（如 `[6006, 7860, 8888]`），容器内服务绑定监听 `0.0.0.0` 后，通过 `GatewayRoute`（引用 `HTTPGateway`，可选开启 `authMode: workspace-member` 经 `/v1/auth/verify` 鉴权）对外暴露 HTTPS 预览入口。
2. **容器内有效物理核绑定（`KP_CPUSET`）**：开启 `spec.cpuSet: true` 后，请依据容器内注入的 `KP_CPUSET` 环境变量（解析自 cgroup v2 有效分配核集与 NUMA 亲和拓扑）设置 `OMP_NUM_THREADS` 与 DataLoader `num_workers`，避免误按宿主机总核数创建过多线程引发调度争用。
3. **按需开启容器内安全构建（`--enable-container-build`）**：当需要在开发机终端内手工运行 Rootless BuildKit / `nerdctl` / `crane` 构建并免登录推送镜像至本租户 Harbor 仓库时，创建开发机时传入 `--enable-container-build`（对应 `spec.enableContainerBuild: true`，默认 `false`）。控制面会自动注入 `kubeport-docker-config` 推送凭据（挂载至 `/root/.docker/config.json`）、只读 Rootless BuildKit/`nerdctl` 配置及独立临时构建缓存卷（避免污染持久化系统盘）。
4. **开发机一键固化镜像（`kpctl image commit` / `:commitImage`）**：将开发机系统盘 `upper/` 增量层直接导出为新镜像由独立无特权 `image-helper` Pod 完成，**与 `enableContainerBuild` 正交且互不依赖**——即使未开启 `--enable-container-build` 或开发机已挂起（`Paused`），仍可直接执行 `kpctl image commit <devbox> --target <image>` 或调用 `POST /v1/workspaces/{ws}/devboxes/{box}:commitImage`。
