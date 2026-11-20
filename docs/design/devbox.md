# 开发机与 AICoder 模块设计文档（`modules/devbox`）

- **API Group / Version**：`devbox.scclabs.dev/v1alpha1`
- **前身子项目来源**：导入自 `https://github.com/wutz/devpilot`，并融合免费辅助实例 `AICoder`
- **产品参考模型**：[算力牛 AIStudio 开发机管理](https://docs.neogpu.com/ai-studio/dev-instance/)、[创建开发机](https://docs.neogpu.com/ai-studio/dev-instance/create.html)、[AICoder 存储空间与使用指南](https://docs.neogpu.com/ai-coder/storage.html)
- **模块定位**：当前核心交付计算模块之一（随 `kp-operator-workload` 或 `kp-all-in-one` 运行），提供带持久化系统盘的交互式 GPU / 0 卡无卡 Linux 开发环境与常驻免费 2C4G 数据准备实例。

## 1. 设计背景与核心架构

传统 Kubernetes Pod 在销毁或重新调度以调整 GPU 规格时，容器根文件系统（`/`）内通过 `conda`、`pip` 或 `apt` 安装的软件包会全部丢失；而如果使用虚拟机则会带来高昂的镜像转换成本与 GPU 直通损耗。

`modules/devbox` 继承原 `wutz/devpilot` 的核心思想，将开发机建模为**“不可变容器基础镜像下层 + 独立 PVC `upper/` 可写增量层 + 计算 Pod 按需启停”**的两态（`Running` / `Paused`）状态机：

1. **关机零算力占用、开机秒级恢复环境**：停止开发机（`Paused`）时，控制器立即删除计算 Pod 彻底释放昂贵的 GPU/CPU/内存配额，但完整保留 `{devbox}-system` 系统盘 PVC；重新开机或跨节点改配（包括切换至 **0 卡无卡规格**）时，新 Pod 挂载同一块系统盘 PVC 的 `upper/` 子目录，所有已安装依赖与配置毫发无损。
2. **与镜像中心免 `containerd.sock` 导出无缝契约**：由于增量修改固定落在系统盘 PVC 的 `upper/` 子路径（`wellknown.DevBoxUpperDirSubPath = "upper"`），`modules/image` 的 `image-helper snapshot` 可直接挂载该 PVC 打包增量层并追加推送到 Harbor，宿主机计算节点无需暴露任何容器运行时特权套接字。
3. **免费 2C4G `AICoder` 协同省卡**：对齐[算力牛 AICoder 工作流](https://docs.neogpu.com/ai-coder/storage.html)，为租户提供运行在纯 CPU 免费池的轻量辅助实例，用于网页端/SSH 上传下载数据集、拉取 HuggingFace 权重写入共享高性能存储或使用 `crane` 同步镜像，避免占用多卡开发机等待慢速公网 I/O。

```mermaid
stateDiagram-v2
    [*] --> Pending: 提交 DevBox CR (等待租户 Namespace / 排队)
    Pending --> Starting: 绑定 {devbox}-system PVC 并创建 Pod + Service
    Starting --> Running: Pod Ready (注入 SSH 公钥、Docker 免密凭据、CPUSET)
    Running --> Paused: 手动 stop / startSuspended=true / 闲时自动关机到期<br/>(删除计算 Pod 释放 GPU，保留系统盘 PVC)
    Paused --> Starting: 手动 start 或 resize 改配 (含切换 0 卡无卡规格)
    Running --> Failed: 容器异常退出或镜像拉取失败
    Paused --> [*]: 删除 DevBox CR (Finalizer 级联释放 Pod 与系统盘 PVC)
    Running --> [*]: 删除 DevBox CR
```

## 2. CRD API 详细规范

源码位于 `apis/devbox/v1alpha1/types.go`，包含 `DevBox` 与 `AICoder` 两个命名空间级资源：

### 2.1 `DevBox`（交互式开发机）

- **核心 Spec 字段**：
  - `workspace` / `resourcePool` / `instanceType`：指定归属租户、目标资源池与算力规格；当 `instanceType` 指向 `gpu: 0` 的纯 CPU 规格时，即为**无卡开机模式**（对齐[算力牛无卡开机规范](https://docs.neogpu.com/ai-studio/dev-instance/)）。
  - `image`：基础容器镜像地址（支持公共 `ClusterImage` 或租户私有仓库镜像）。
  - `systemDiskGiB` / `storageClassName`：持久化系统盘容量（默认 `100` GiB，仅支持在线单向扩容，禁止缩容防文件系统损坏）。
  - `startSuspended` / `idleShutdownMinutes`：创建即挂起开关，以及连续空闲自动关机分钟数（默认 `30` 分钟，`0` 表示永不自动关机）。
  - `volumes[]`：统一声明式挂载扩展存储，支持 `sharedVolume`（共享高性能存储）、`cloudDisk`（个人云盘）、`objectMount`（对象存储挂载）、`publicData`（公共数据只读池）与原生 `pvc`。
  - `cpuSet`：请求 Kubelet Static CPU Manager 独占绑核并透传物理核拓扑环境变量。
  - `sshEnabled` / `sshPublicKeys[]` / `extraPorts[]`：默认开启容器内 `2222` 端口非特权兼容 `sshd` 并创建 ClusterIP `Service` 供 `SSHGateway` 路由；`extraPorts` 暴露 Jupyter、Gradio、TensorBoard 等调试端口。
- **核心 Status 字段**：
  - `phase`：`Pending` | `Starting` | `Running` | `Paused` | `Failed`。
  - `podName` / `nodeName`：当前承载的计算 Pod 与物理节点。
  - `sshHost` / `sshPort` / `accessURLs`：SSH 连接坐标与 Web 预览入口映射。
  - `lastActiveAt`：最近活跃时间戳（驱动闲时自动关机计算）。

### 2.2 `AICoder`（免费 CPU 辅助实例）

- 默认绑定 `resourcePool: free`、`instanceType: 2c4g`、`idleShutdownMinutes: 15`，支持挂载共享存储与 Git 仓库列表（`repositories[]`），并在 `status.webURL` 暴露内嵌至控制台顶栏抽屉的在线终端地址。

## 3. 关键工程实现细节

### 3.1 命名空间竞态自适应等待（`awaitNamespace`）

外部平台或自动化脚本常在同一批 YAML 清单中同时提交集群级 `Workspace` 与命名空间级 `DevBox`。`DevBoxReconciler` 在创建 PVC 前显式检查租户命名空间是否已就绪；若尚未创建，则写入 `Phase = Pending`（`Reason = WorkspacePending`）并以 `2s` 间隔轻量重入队列，避免因控制器并发竞态误标为 `Failed`。

### 3.2 免密凭证与动态公钥热注入（`pkg/devboxpack`）

1. **SSH 公钥合并与权限矫正**：控制器自动挂载租户命名空间下的 `kubeport-ssh-authorized-keys` Secret（只读挂载于 `/etc/kubeport/ssh/authorized_keys`）。由于 OpenSSH `sshd` 严格拒绝组可读或全局可读的公钥文件，启动入口脚本在拉起 `/usr/sbin/sshd -D -e -p 2222` 前自动将其复制至 `/root/.ssh/authorized_keys` 并执行 `chmod 700 /root/.ssh && chmod 600 /root/.ssh/authorized_keys`。
2. **租户镜像仓库免登录推送**：自动以 `optional: true` 将 `kubeport-docker-config` Secret 挂载至 `/root/.docker`（以及环境变量配置路径），同时注入 `ImagePullSecrets: [kubeport-registry-pull]`，使用户在开发机内使用 `crane` 或 `buildctl` 推送自定义镜像时无需手动 `docker login`（对齐[算力牛镜像中心免登录体验](https://docs.neogpu.com/fundamentals/image-hub/)）。
3. **统一存储声明推导**：对于 `sharedVolume`、`cloudDisk`、`objectMount`、`publicData` 四类高级存储对象，`devboxpack` 严格遵循跨模块命名契约推导底层 PVC 名称 `kp-{kind}-{sanitizedName}`，无需 import `modules/storage` 即可零耦合挂载。

### 3.3 K8s 容器内 `CPUSET` 透传与闲时关机倒计时机制（增强设计）

1. **可用物理核与 NUMA 拓扑透传**：在多租户 Kubernetes 节点上，容器内读取 `/proc/cpuinfo` 会看到整机全部物理核，直接按总核数启动 DataLoader 线程会导致严重上下文切换争抢。对标[算力牛开发机 `MIZAR_CPUSET` 规范](https://docs.neogpu.com/ai-studio/dev-instance/)，开发机启动钩子解析容器 cgroup v2 `cpuset.cpus.effective` 与 GPU PCIe 亲和 NUMA 节点，自动写入 `/etc/environment`（暴露 `KP_CPUSET`、`KP_CPUSET_NUMA`），方便用户通过 `taskset` 精准绑核。
2. **闲时自动关机与倒计时取消**：
   - 纯函数 `devboxpack.IdleDeadline(db, now)` 基于 `status.lastActiveAt`（缺省取 `creationTimestamp`）与 `spec.idleShutdownMinutes` 计算精确关机截止时刻 `deadline`；
   - `DevBoxReconciler` 动态将 `RequeueAfter` 缩短至 `min(5m, time.Until(deadline))`，到期瞬间调用 `pause()` 删除 Pod 并转入 `Paused`；
   - 当距离 `deadline` 不足 15 分钟时，上层控制台展示倒计时横幅；用户点击“取消当次自动关机”或产生活跃 SSH/WebSocket 流量时，刷新 `status.lastActiveAt`（或 `devbox.scclabs.dev/last-active-at` 注解），自动顺延下一周期。

## 4. 深度测试验证矩阵（针对“待深度测试验证”补齐）

为推动原 `devpilot` 从“初步完备”迈向生产 GA 标准，制定以下三层验证矩阵：

| 测试层级 | 验证场景 | 核心断言指标 |
| :--- | :--- | :--- |
| **纯函数单测 (`make test MOD=devbox`)** | `Pod()` 卷挂载推导、`SystemDiskClaim` 默认 100GiB 与单向扩容、`IdleDeadline` 边界计算（刚创建零时间戳防误关机、`0` 分钟禁用、超时触发） | 无集群秒级运行，覆盖率 $\ge 85\%$ |
| **控制面集成测试 (`make test-integration`)** | `Workspace` 与 `DevBox` 乱序提交自愈、`StartSuspended` 直接进 `Paused`、在线调大 `systemDiskGiB` 触发 PVC 扩容而调小安全忽略、闲时到期自动删 Pod 保 PVC | 基于 `envtest` 断言 `status.phase` 与 `Conditions` 演进 |
| **真实集群 E2E (`make e2e`)** | 创建开发机 $\rightarrow$ 写入 `/var/lib/kubeport/upper` 文件 $\rightarrow$ 挂起再恢复验证文件持久保留 $\rightarrow$ 改配为 `0` 卡规格重启 $\rightarrow$ 触发 `ImageBuild(mode=Snapshot)` 导出新镜像并拉起训练任务 | `hack/e2e/run.sh` 全链路自动化回归通过 |
