# 交互式开发机与轻量工作台模块设计文档（`modules/devbox`）

- **API Group / Version**：`devbox.scclabs.dev/v1alpha1`
- **前身子项目来源**：导入自 `wutz/devpilot`
- **底层生态协同**：网络全闪块存储 CSI（RWO）、Linux Overlay / 目录持久化映射、内存型共享内存卷（`dshm`）、Kubelet Static CPU Manager、OpenSSH
- **模块定位**：当前核心交付计算模块之一（随 `kp-operator-workload` 或 `kp-all-in-one` 运行），基于**计算槽位与持久化开发环境正交解耦**原语，提供交互式开发环境（`DevBox`）与纯 CPU 轻量工作台（`AICoder`）。

## 1. 第一性原理推导：交互式 AI 开发环境的三个物理诉求

1. **脉冲式算力占用与长期环境保留**：算法工程师的软件环境（Conda/uv 虚拟环境、编译算子、SSH/Git/IDE 配置）需持续数周不丢失，而 GPU 实际算力占用呈高度间歇性。通过将可变环境落入独立块存储 PVC `{devbox}-system`、将计算封装为瞬态 Pod，实现挂起（`Paused`）即 100% 释放 GPU/CPU/内存槽位。
2. **跨硬件规格无损迁移（`0-GPU` ↔ `N-GPU`）**：纯编码、阅读日志或编译扩展阶段可热切换至 `gpu: 0` 纯 CPU 规格，上卡调试时再切回多卡 GPU 规格，底层挂载同一块网络块存储系统盘。
3. **纯 CPU 辅助工作台（`AICoder`）离卡分流**：提供固定调度在纯 CPU 辅助池上的轻量终端/Web IDE 实例，专门承载 Git 操作、数据集预处理校验与命令行编排，避免非加速任务占用 GPU 节点槽位。

## 2. CRD API 详细规范

源码位于 `apis/devbox/v1alpha1/types.go`，包含 `DevBox` 与 `AICoder` 两个命名空间级资源：

- **`DevBoxSpec` 关键字段**：`workspace`、`resourcePool`、`instanceType`、`image`、`systemDiskGiB`（默认 `100` GiB，仅支持单向在线扩容）、`shmSize`（可选，默认分配实例内存的 `50%`）、`startSuspended`、`idleShutdownMinutes`（默认 `30` 分钟）、`volumes[]`、`cpuSet`、`sshEnabled`、`extraPorts[]`。
- **`DevBoxStatus` 关键字段**：`phase`（`Pending` | `Starting` | `Running` | `Stopping` | `Paused` | `Failed`）、`podName`、`nodeName`、`appliedSpecHash`、`sshHost`、`sshPort`、`accessURLs`、`systemDiskUsedGiB`（由 Kubelet Volume Stats 真实采集而非回显请求值）、`lastActiveAt`。

## 3. 不合理功能点审查与关键架构改进（Design Refinements）

对照早期原型代码（`devboxpack/devbox.go` 与 `devbox_controller.go`），识别并修正以下四项核心工程缺陷：

### 3.1 【重大改进一】消除“伪 Overlay 持久化”陷阱，落盘真实用户环境与包目录

- **原原型缺陷诊断**：早期代码仅将 `{devbox}-system` PVC 的 `upper/` 子目录挂载到了 `/var/lib/kubeport/upper`，并未与容器根文件系统或常用软件路径建立映射。用户在终端执行 `pip install`、`conda install`、修改用户主目录或 VS Code Server 插件（默认安装在用户主目录下）时实际写入容器临时层，一旦挂起或改配即全部丢失；而若在普通容器内直接执行内核 `mount -t overlay` 又需要授予高危 `CAP_SYS_ADMIN` 特权，存在多租户容器逃逸风险。
- **改进后的双档无特权持久化架构**：
  1. **默认安全模式（User-Space Environment Overlay，零特权开箱即用）**：InitContainer 在首次初始化 `{devbox}-system` PVC 时创建标准持久化目录树（`upper/root`、`upper/home`、`upper/opt-conda`、`upper/usr-local`），将镜像原始目录种子同步至空卷后，主容器直接通过 `SubPath` 挂载覆盖用户主目录（含 `.ssh`、`.vscode-server`、`.cursor-server`、`.cache/uv`）以及 `/opt/conda`、`/usr/local` 等核心工具链路径，并默认注入 `CONDA_ENVS_PATH`、`UV_PROJECT_ENVIRONMENT`、`PIP_USER` 指向持久化层；`image-helper snapshot` 同步按对应相对路径构建标准 OCI 增量层，**全程无需 `privileged` 或 `SYS_ADMIN` 特权**。
  2. **可选整根持久化模式（Containerd Remote/PVC Snapshotter 模式）**：在受控专属节点池配置定制 RuntimeClass Snapshotter，由宿主机 kubelet/containerd 在容器外部将 `{devbox}-system/upper` 原生挂载为根文件系统 OverlayFS `upperdir`，满足 `apt-get install` 级系统库持久化诉求且容器内仍保持零特权。

### 3.2 【重大改进二】修复运行态 `resize` 改配静默失效与 RWO `Multi-Attach` 跨节点死锁

- **原原型缺陷诊断**：
  1. 早期 `ensurePod` 只要检测到同名 Pod 存在便直接 `return nil`，导致用户修改 `spec.instanceType` 或 `spec.image` 执行在线改配时，控制器静默忽略变更，旧规格 Pod 一直运行；
  2. `{devbox}-system` 为 `ReadWriteOnce`（RWO）块存储卷：其一，若底层误用节点本地盘（Local PV），从 CPU 节点改配至 GPU 节点时因卷钉死在旧节点而永久 `Pending`；其二，若删除旧 Pod 后未等旧节点 Kubelet 完成卸载（Detach）就立即在新节点创建新 Pod，CSI 会抛出 `Multi-Attach error for volume` 长时间阻塞启动。
- **改进后的确定性改配与卷迁移状态机**：

```mermaid
stateDiagram-v2
    Running --> Stopping: 检测到 pod-spec-hash 变更 (修改 InstanceType / Image / Volumes)
    Stopping --> Detaching: 删除旧 Pod，等待 Pod 对象从 APIServer 彻底消失
    Detaching --> Starting: 确认 VolumeAttachment 已从旧节点解绑，创建带新 Hash 的 Pod
    Starting --> Running: 新节点挂载同一块网络块盘并就绪
```

  - **网络块存储硬约束**：`DevBox` 系统盘 `StorageClass` 必须采用支持跨节点重挂的网络全闪块存储（如 Ceph RBD All-Flash、NVMe-oF），准入层拦截绑定 `WaitForFirstConsumer` 本地盘类型；
  - **Spec 摘要比对**：纯函数计算影响 Pod 拓扑的关键字段摘要写入 Pod 注解 `kubeport.scclabs.dev/pod-spec-hash`；一旦不一致，状态转入 `Stopping` 先优雅终止旧 Pod（给予 `15s` 刷盘宽限期），确认旧 Pod 完全退出释放 RWO 锁后再拉起新规格 Pod。

### 3.3 【重大改进三】默认注入大容量内存共享卷（POSIX Shared Memory）

- **原原型缺陷诊断**：容器默认共享内存仅 `64MiB`，用户在开发机内调试多进程 PyTorch `DataLoader` 或单机多卡 `torchrun` 时会立即触发 `Bus error`。
- **改进设计**：`kubeutil.Pod` 为所有 `DevBox` 自动挂载 `EmptyDir{Medium: Memory, SizeLimit: shmSize}`（默认取 `InstanceType.Memory` 的 `50%`），其内存占用受容器自身 cgroup `memory.max` 硬上限约束，既彻底解决调试崩溃，又严防写爆宿主机物理内存。

### 3.4 【重大改进四】真实活跃度探测与外部网关坐标闭环

- **真实闲置判定**：早期 `lastActiveAt` 仅在 Pod 创建时写一次，若不更新会导致正在敲代码的开发机到 30 分钟被强行关机！改进后由 `SSHGateway`（活跃 TCP 连接计数）与七层 Web 终端/Jupyter 代理每 `5m` 将活跃会话心跳回写至 `DevBox` 的 `devbox.scclabs.dev/last-active-at` 注解，只有真正无连接且无 GPU 活跃计算（GPU SM 活跃度低于阈值）持续满 `idleShutdownMinutes` 才自动转入 `Paused`。
- **外部 SSH 路由自动联动**：当 `spec.sshEnabled: true` 时，`DevBoxReconciler` 自动确保同名 `SSHRoute` 存在，并将网关就绪后的外部可达 `host` 与 `port` 回填至 `DevBox.status.sshHost / sshPort`（取代原先不可从集群外直连的 `{pod}.{ns}:2222` 内部地址）。

### 3.5 `CPUSet` 独占绑核与 Guaranteed QoS 对齐

Kubelet `static` CPU Manager 策略仅对 **Guaranteed QoS**（即所有容器 `requests.cpu == limits.cpu` 为整数且 `requests.memory == limits.memory`）的 Pod 分配独占物理核。`kubeutil.Pod` 已严格设置 `Requests == Limits`；当 `spec.cpuSet: true` 时，准入层额外校验所选 `InstanceType.CPU` 为正整数，并在启动钩子中解析容器 cgroup v2 有效核集注入 `KP_CPUSET` 与 `KP_CPUSET_NUMA` 环境变量。
