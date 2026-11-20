# 交互式开发机与轻量工作台模块设计文档（`modules/devbox`）

- **API Group / Version**：`devbox.scclabs.dev/v1alpha1`
- **前身子项目来源**：导入自 `wutz/devpilot`
- **底层生态协同**：Kubernetes PVC（Overlay 增量子目录）、Kubelet Static CPU Manager、Linux cgroup v2 `cpuset`、OpenSSH
- **模块定位**：当前核心交付计算模块之一（随 `kp-operator-workload` 或 `kp-all-in-one` 运行），基于**“计算槽位与根文件系统状态正交解耦”**第一性原理，提供带持久化系统盘的交互式开发环境（`DevBox`）与纯 CPU 轻量工作台（`AICoder`）。

## 1. 第一性原理推导：为什么不能直接用普通 Pod 或重型 VM 做 AI 开发机？

交互式模型研发与批处理训练存在本质的物理负载差异：**开发者的环境状态（Conda/uv 虚拟环境、编译好的算子、SSH/IDE 配置）需要持续数周至数月不丢失，而对昂贵 GPU 算力的实际占用却是高度间歇、脉冲式的**（编写代码、清洗数据、等待编译或夜间休息时 GPU 利用率接近 0%）。

- 若直接使用原生 Kubernetes `Pod` / `Deployment`：一旦销毁 Pod 释放 GPU 或跨节点调整规格，容器可写层（ephemeral upperdir）立即随之清空；
- 若使用传统全虚拟化 VM：不仅引入虚拟化损耗与庞大的整盘块镜像维护成本，还割裂了“开发机调试环境 $\rightarrow$ 分布式训练容器镜像”的 OCI 分层复用链路。

从第一性原理出发，`modules/devbox` 将交互式开发环境拆解为三个相互正交的物理层：

1. **只读基础层（Immutable OCI Base Image）**：直接复用集群标准容器镜像（CUDA / PyTorch），零格式转换启动。
2. **持久化增量状态层（Persistent Writable Upper Layer）**：每个 `DevBox` 独立绑定一块生命周期持久的块存储 PVC `{devbox}-system`，所有环境变更收敛在固定子路径 `upper/`（`wellknown.DevBoxUpperDirSubPath = "upper"`）。
3. **按需绑定的瞬态计算载体（Ephemeral Compute Pod）**：
   - **挂起（`Paused`）即彻底释放物理算力**：停止开发机时直接删除底层 Pod，100% 归还 GPU/CPU/内存槽位供集群其他任务调度，仅保留 `{devbox}-system` PVC；
   - **跨规格无缝热迁移（含 `gpu: 0` 纯 CPU 模式）**：修改 `spec.instanceType` 在纯 CPU 规格（`gpu: 0`）与单卡/多卡 GPU 规格之间任意切换时，新 Pod 重新挂载同一块 `{devbox}-system` PVC，已安装软件与本地状态完整保留；
   - **零特权 OCI 镜像固化**：`modules/image` 的 `image-helper snapshot` 直接读取该 PVC 的 `upper/` 目录构建标准 OCI 增量层追加至基础镜像之上，宿主机无需暴露容器运行时特权套接字。
4. **纯 CPU 轻量工作台（`AICoder`）**：针对仅需 Git 代码管理、数据拉取校验、命令行编排或 Web 终端交互的轻量任务，提供定向调度在纯 CPU 辅助资源池上的 `AICoder` 实例，从调度源头避免非加速任务占用 GPU 节点槽位（其 CPU、内存与存储消耗同样纳入集群统一配额与物理计量，不内置商业“免费池”耦合）。

```mermaid
stateDiagram-v2
    [*] --> Pending: 提交 DevBox CR (等待租户 Namespace / 资源池调度)
    Pending --> Starting: 绑定 {devbox}-system PVC 并创建计算 Pod + Service
    Starting --> Running: Pod Ready (注入 SSH 公钥、Registry 凭据、cgroup CPUSet 拓扑)
    Running --> Paused: 手动挂起 / startSuspended=true / 连续空闲超时自动挂起<br/>(删除计算 Pod 释放 100% 算力槽位，持久化保留系统盘 PVC)
    Paused --> Starting: 手动唤醒 或 调整 InstanceType (支持 0-GPU <-> N-GPU 无损切换)
    Running --> Failed: 容器异常退出或镜像拉取失败
    Paused --> [*]: 删除 DevBox CR (Finalizer 级联回收 Pod 与系统盘 PVC)
    Running --> [*]: 删除 DevBox CR
```

## 2. CRD API 详细规范

源码位于 `apis/devbox/v1alpha1/types.go`，包含两个命名空间级资源：

### 2.1 `DevBox`（持久化交互式开发机）

- **核心 Spec 字段**：
  - `workspace` / `resourcePool` / `instanceType`：指定租户空间、物理资源池与硬件规格向量（当指向 `gpu: 0` 的 `InstanceType` 时以纯 CPU 模式运行）。
  - `image`：基础容器镜像引用。
  - `systemDiskGiB` / `storageClassName`：持久化增量盘容量上限（默认 `100` GiB；遵循块文件系统安全约束，仅允许单向在线扩容，拒绝缩容）。
  - `startSuspended` / `idleShutdownMinutes`：创建即挂起开关，以及无活跃会话自动挂起阈值（默认 `30` 分钟，`0` 表示禁用自动挂起）。
  - `volumes[]`：统一挂载声明，支持 `sharedVolume`、`cloudDisk`、`objectMount`、`publicData` 与原生 `pvc`。
  - `cpuSet`：请求 Kubelet Static CPU Manager 独占绑核并向容器环境透传物理核拓扑。
  - `sshEnabled` / `sshPublicKeys[]` / `extraPorts[]`：默认启用容器内 `2222` 端口 `sshd` 并生成 ClusterIP `Service` 供网关路由；`extraPorts` 声明需通过七层网关暴露的调试端口（如 Jupyter、TensorBoard、Gradio）。
- **核心 Status 字段**：
  - `phase`：`Pending` | `Starting` | `Running` | `Paused` | `Failed`。
  - `podName` / `nodeName` / `sshHost` / `sshPort` / `accessURLs` / `systemDiskUsedGiB` / `lastActiveAt`。

### 2.2 `AICoder`（纯 CPU 轻量工作台）

- 面向轻量编码与数据准备场景，声明 `workspace`、`image`、`resourcePool`（指向集群纯 CPU 辅助资源池）、`instanceType`（如 `2c4g`）、`idleShutdownMinutes`（默认 `15` 分钟）与 `repositories[]`，在 `status.webURL` 输出在线终端/IDE 访问地址。

## 3. 关键工程实现机制

### 3.1 命名空间并发创建自愈（`awaitNamespace`）

外部平台或 GitOps 流水线常在同一事务批次中同时下发集群级 `Workspace` 与命名空间级 `DevBox`。`DevBoxReconciler` 在下发 PVC 前先探测目标命名空间是否已由 `WorkspaceReconciler` 创建完毕；若尚未就绪则置 `Phase = Pending`（`Reason = WorkspacePending`）并以 `2s` 周期重入队列，消除跨控制器启动竞态导致的伪失败。

### 3.2 免密凭证注入与跨模块零导入卷推导（`pkg/devboxpack`）

1. **SSH 公钥严格权限收敛**：只读挂载租户 `kubeport-ssh-authorized-keys` Secret，容器入口脚本在拉起 `sshd` 前自动将其同步至用户 SSH 授权密钥路径并收敛权限为 `0700` / `0600`，满足 OpenSSH 强制安全检查。
2. **租户镜像仓库免交互鉴权**：自动挂载 `kubeport-docker-config` Secret 并注入 `ImagePullSecrets: [kubeport-registry-pull]`，使容器内构建或镜像同步工具直接具备当前租户仓库读写凭据。
3. **确定性存储卷推导**：严格按 `apis/wellknown` 命名契约将 `sharedVolume`、`cloudDisk`、`objectMount`、`publicData` 映射为 `kp-{kind}-{sanitizedName}` PVC 引用，完全不依赖 `modules/storage` 代码包。

### 3.3 Linux 容器 cgroup v2 `CPUSet` 物理核透传与空闲回收

1. **消除宿主机总核数视图误导**：在 Linux 容器命名空间中，默认内核处理器信息接口仍展示宿主机整机全部逻辑核（如 128 核），若 PyTorch DataLoader 或编译任务直接按整机核数派生工作线程，会在容器 cgroup CPU 配额内引发剧烈上下文切换抖动。开发机启动钩子直接解析容器 cgroup v2 `cpuset.cpus.effective` 与对应 GPU PCIe 亲和的 NUMA 节点，注入标准环境变量 `KP_CPUSET` 与 `KP_CPUSET_NUMA`，供工作负载精准设置线程数与 `taskset` 亲和性。
2. **确定性空闲截止时间计算（`devboxpack.IdleDeadline`）**：
   - 纯函数以 `max(creationTimestamp, status.lastActiveAt) + idleShutdownMinutes` 计算精确挂起时刻 `deadline`；
   - 调谐器动态按 `min(5m, time.Until(deadline))` 设定精确唤醒定时器，到期即刻删除计算 Pod 转入 `Paused` 释放算力；活跃 SSH 连接或显式续期操作通过刷新 `lastActiveAt` 顺延窗口。

## 4. 深度测试验证矩阵（针对“待深度测试验证”补齐）

| 测试层级 | 验证场景 | 核心断言指标 |
| :--- | :--- | :--- |
| **纯函数单测 (`make test MOD=devbox`)** | `Pod()` 五类存储卷挂载映射、`SystemDiskClaim` 默认容量与单向扩容保护、`IdleDeadline` 零值保护与超时边界判定 | 零集群 I/O 毫秒级执行，核心分支覆盖率 $\ge 85\%$ |
| **控制面集成测试 (`make test-integration`)** | `Workspace` 与 `DevBox` 并发提交自愈、`StartSuspended` 零 Pod 创建直达 `Paused`、系统盘扩容下发与缩容拦截、空闲超时自动删 Pod 保 PVC | 基于 `envtest` 真实 APIServer 校验状态机收敛 |
| **真实集群 E2E (`make e2e`)** | 启动 `DevBox` $\rightarrow$ 在持久化 `upper/` 写入文件 $\rightarrow$ 挂起再唤醒校验文件完好 $\rightarrow$ 切换 `0-GPU` 规格校验重调度 $\rightarrow$ 触发 `ImageBuild(mode=Snapshot)` 导出新镜像拉起 `TrainJob` | `hack/e2e/run.sh` 端到端闭环通过 |
