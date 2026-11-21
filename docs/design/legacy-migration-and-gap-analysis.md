# 前身子项目原始架构核查、全量合并矩阵与工程改进总账本

本文档用于对合仓前各独立子项目（见原始架构规划清单）向 `kubeport` 模块化单仓的**原始设计合并完整性**进行逐项核查登记，同时汇总三层解耦集成定位（单 PostgreSQL 控制面 + 自治子集群 + 直连边缘数据面）与针对初版代码审查发现的深层缺陷改进账本。

## 1. 原始子项目架构设计核查范围与状态说明

### 1.1 已获取并完成 100% 全量核查与文档合入的原始设计源

以下原始设计规范与公开 Go API 契约已逐行核对完毕，并将初版合仓时被简化的全部核心机制完整补入 `docs/design/*.md`：

1. **`imagedock` 详细编码设计文档** + **[wutz/imagebuild/pkg/imagebuild](https://pkg.go.dev/github.com/wutz/imagebuild/pkg/imagebuild) (`v0.2.0`)** + **[wutz/workspace/pkg/harbor](https://pkg.go.dev/github.com/wutz/workspace/pkg/harbor) (`v0.5.2`)**：已 100% 合入 [镜像船坞详细设计](./image.md)（按第一性原理剥离商业免费配额与宽限期策略，完整保留全部 7 个内部技术包与四合一构建/预检/预热/Webhook 机制）。
2. **[wutz/sshgateway/api/v1alpha1](https://pkg.go.dev/github.com/wutz/sshgateway/api/v1alpha1) & [pkg/sshgateway](https://pkg.go.dev/github.com/wutz/sshgateway/pkg/sshgateway) (`v0.4.0`)**：已 100% 合入 [网络与网关详细设计](./gateway-and-network.md)（完整恢复三层 Gateway API 模型、双跳 Ed25519 认证、后端 `<svc>-hostkey` 主机密钥钉死防中间人、`NormalizeAuthorizedKey` 弱密钥/危险选项拦截及 `CreationTimestamp` 用户名冲突裁决）。
3. **[wutz/workspace/pkg/instancetype](https://pkg.go.dev/github.com/wutz/workspace/pkg/instancetype) & [pkg/kf](https://pkg.go.dev/github.com/wutz/workspace/pkg/kf) (`v0.5.2`)**：已 100% 合入 [租户工作空间详细设计](./workspace.md)（完整保留 GPU `Class` 自动推导、调度器等价 `PodRequests` 公式、离散可启动数计算与 Kueue `v1beta2` 非结构化投影）。
4. **《云原生一站式 AI 训推平台 PRD v3.0》与《kubeport 模块化单仓搬迁架构设计》**：已将其中关于 `devpilot`、`trainpilot`、`inferpilot`、`storage`、`fileserver`、`modeldock` 的全部技术架构点（剥离免费商业包装后）100% 合入各对应模块详细设计文档。

### 1.2 待接入本地仓库目录进行源码级二次逐文件核对的子仓库清单

> **本地文件夹授权提示**：当前工作区仅连接了 `/Users/wutz/dev/kubeport`，而 `wutz/devpilot`、`wutz/trainpilot`、`wutz/inferpilot`、`wutz/fileserver`、`wutz/modeldock`、`wutz/kubemeter`（以及 `wutz/workspace`、`wutz/sshgateway` 仓内未发布至 `pkg.go.dev` 的内部 Markdown 设计文档）属于未公开索引的私有仓库或位于当前授权目录之外。若你本机存有这些原仓库副本（例如 `/Users/wutz/dev/devpilot` 等或上级目录），将其加入 **Connected Folders（已连接文件夹）** 后即可继续对原仓内每一份 `.md` 与源码做 1:1 逐文件比对补遗。

## 2. 本轮核查追回并全量补入文档的 18 项原设计遗漏清单

在对初版合仓代码与早期简版文档逐一比对上述原始设计源时，发现以下 **18 项关键原始架构设计曾在合仓脚手架阶段被遗漏或过度简化**，现已全部恢复并固化至对应模块的详细设计文档中：

| 序号 | 所属模块与原项目 | 初版合仓时遗漏或简化的原始设计内容 | 现已补入的目标详细设计位置 |
| :--- | :--- | :--- | :--- |
| **1** | `gateway` (`wutz/sshgateway`) | 丢失了对齐 Gateway API 的三层模型（缺少 `SSHGatewayClass`、`AllowedRoutes` 命名空间准入选择器与 `Accepted`/`ResolvedRefs`/`Programmed` 标准 Condition 体系） | [gateway-and-network.md §2.1](./gateway-and-network.md) |
| **2** | `gateway` (`wutz/sshgateway`) | 丢失了 `sshpiperd` **双跳密码学认证与后端 `<svc>-hostkey` 主机指纹钉死（`known_hosts_data`）**，存在 Pod IP 重分配中间人风险 | [gateway-and-network.md §2.2](./gateway-and-network.md) |
| **3** | `gateway` (`wutz/sshgateway`) | 丢失了 `NormalizeAuthorizedKey` 安全清洗（未拦截带 `command=/from=` 选项的公钥、SSH 证书、DSA 及 `< 2048` 位弱 RSA 密钥）与按 `CreationTimestamp` 先到先得的 `UsernameConflict` 裁决 | [gateway-and-network.md §2.2](./gateway-and-network.md) |
| **4** | `image` (`imagedock`) | 遗漏了零 Dockerfile 的 **`BaseImageScript`（基于已有镜像追加命令自动合成规范化层）** 构建模式与 `CleanPath` 路径防穿越契约 | [image.md §2 & §3.5](./image.md) |
| **5** | `image` (`imagedock`) | 遗漏了 **`pkg/inspector` 免拉层 OCI Config JSON 静态兼容性探针**（秒级校验 CPU 架构、CUDA 环境变量与阻塞式 `Entrypoint` 风险）及提交训练/推理前的 `Scopes` 准入拦截契约 | [image.md §2, §3.1 & §4.4](./image.md) |
| **6** | `image` (`imagedock`) | 遗漏了 **`:9443/webhooks/harbor` 实时事件接收器**（开发机内手工 `buildx`/`crane` 推送后自动回流建档并触发质检）与 `RemoveTagOrArtifact` 末位标签连带删制品防悬空机制 | [image.md §1, §2 & §5](./image.md) |
| **7** | `image` (`imagedock`) | 遗漏了 `DevBoxCommit` 中内核 OverlayFS `0:0` 字符设备及 `trusted.overlay.opaque` 扩展属性向标准 OCI `.wh.` / `.wh..wh..opq` 删除标记的流式转换规范，以及 `--warmup-driver=daemonset\|kruise` 双预热驱动细节 | [image.md §4.2 & §4.3](./image.md) |
| **8** | `workspace` (`wutz/workspace`) | 遗漏了 `pkg/instancetype` 中 **GPU `Class` 自动聚类推导公式**（按同型号节点 `(Allocatable - Reserved) / GPUs` 取整下界）与含 Sidecar/PodOverhead 的精确 `PodRequests` 计算 | [workspace.md §2](./workspace.md) |
| **9** | `workspace` (`wutz/workspace` + PRD) | 遗漏了 **共享开发机池（`SharedDevBox` 单节点高密复用 + 可选 [HAMi](https://project-hami.io/zh/docs) 显存硬限额隔离，禁跑训推）**、Spot 自动重排队策略，以及**「角色动作 × 授权资源池范围」二维权限模型** | [workspace.md §1 & §3](./workspace.md) |
| **10** | `devbox` (`wutz/devpilot` + PRD) | 遗漏了部署期细粒度子进度状态（`WaitingWorkspace → Queuing → SchedulingNode → MountingVolumes → PullingImage → InitializingEnv`）与闲时自动关机 **倒计时预警 + 一键取消当次关机（`skipIdleShutdownUntil`）** | [devbox.md §3.1, §3.2 & §5.4](./devbox.md) |
| **11** | `devbox` (`wutz/devpilot` + PRD) | 遗漏了容器内 `KP_CPUSET` / `KP_CPUSET_GPUS` / `KP_CPUSET_NUMA_*` 物理核与近端 NUMA 拓扑自动注入、可选容器内构建能力（免密注入 `kubeport-docker-config` + SSH MOTD 横幅） | [devbox.md §5.2 & §5.3](./devbox.md) |
| **12** | `devbox` (`devpilot` 验证规范) | 遗漏了**系统盘 100% 写满时 `sshd` 独立内存运行目录应急登录保护**、子进程 `OOMKilled` 防连坐杀 `sshd` 守护，以及 `AICoder` 一键重启/重置/跨区 `rsync`/运行中开发机跳转清单与 **L0–L4 五层验证金字塔** | [devbox.md §3.3, §5.1 & §6](./devbox.md) |
| **13** | `train` (`wutz/trainpilot` + PRD) | 遗漏了 **机架与接入交换机拓扑变量注入（`KP_TOPOLOGY_RACK` / `KP_TOPOLOGY_SWITCH`）** 及联动 [Volcano](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/) 的 ToR 交换机紧凑亲和调度 | [train.md §3.1 & §4.1](./train.md) |
| **14** | `train` (`wutz/trainpilot` + PRD) | 遗漏了 **疑似故障节点自动上报与换机隔离（`suspectedBadNodes` 自动注入下一轮 `attempt` 反亲和）**、分轮次独立留存**容错历史日志**，以及**原地登录 Worker 调试与一键全组进程调用栈聚类采集（排查 NCCL 卡死）** | [train.md §4.2 & §4.3](./train.md) |
| **15** | `train` (`wutz/trainpilot` + PRD) | 遗漏了千卡集群压测向导中的 **二分法慢卡/劣化光模块自动折半定位算法**、并行存储多机并发 Checkpoint 极限写压测与千卡 MFU 线性加速比烤机套件 | [train.md §4.4](./train.md) |
| **16** | `infer` (`wutz/inferpilot` + PRD) | 遗漏了 **手动分批控制升级（`ManualBatch` 批次暂停门控）**、实例列表新旧版本标记、**单实例/跨页批量重建（`recreateInstances`）**、**指定实例缩容（`scaleInInstances`）** 与一键克隆服务配置 | [infer.md §3 & §4.1](./infer.md) |
| **17** | `infer` (`wutz/inferpilot` + PRD) | 遗漏了 **三种访问控制模式动态开关**（集群内网直连 / API Key 公网 OpenAI 接口 / 平台账号保护公网 Web UI）以及 [llm-d](https://llm-d.ai/docs/architecture) **Prefill/Decode 分离部署池** | [infer.md §1, §3 & §4.3](./infer.md) |
| **18** | `storage` (`PRD` + `fileserver`) | 遗漏了单台开发机最多挂载 **5 块个人云盘（`CloudDisk`）** 的准入约束，以及 `kp-fileagent` 在线流式打包/解包与跨可用区数据同步细节 | [storage.md §3.3](./storage.md) · [gateway-and-network.md §4](./gateway-and-network.md) |

## 3. 原型代码不合理设计审查与工程改进总账本（P0–P2 Hardening Ledger）

除全量找回上述原始设计外，针对当前单仓代码逐模块静态走读识别出的 **12 项深层工程缺陷**及其改进规范汇总如下：

| 优先级 | 涉及模块 | 初版代码中的不合理点 / Bug | 固化于设计规范的工程解决方案 |
| :--- | :--- | :--- | :--- |
| **P0** | **全局计算负载** (`kubeutil`) | 容器默认共享内存仅 `64MiB`，导致 PyTorch 多进程 `DataLoader`、机内 NCCL SHM 与 vLLM IPC 启动即报 `Bus error` 崩溃 | 为 `DevBox`、`TrainJob`、`InferService`、`RLJob` 默认挂载 `medium: Memory`、上限为请求内存 `50%` 的共享内存卷 |
| **P0** | **`workspace` + 全负载** | 负载控制器仅读取了 `InstanceType` 选择器而忽略了 `ResourcePool` 的 `NodeSelector`/`Taints` 与池授权白名单 | 准入层硬校验命名空间、池白名单与池模式（如 `SharedDevBox` 禁入训推），通过 `PlacementFor(pool, it)` 强制合并池选择器与容忍 |
| **P0** | **`storage` + `catalog`** | 集群级 `SharedVolume` / `PublicData` / 公共模型未在租户空间生成 PVC 导致 Pod 永久 `Pending`；靠 Pod `SubPath` 隔离易被绕过越权读全盘；`MustParse("")` 会触发控制器进程 Panic | 引入跨命名空间一对一 `claimRef` 锁定的静态 PV/PVC 投影控制器，将租户子目录根路径物理下沉至静态 PV CSI 属性层；替换为安全 `ParseQuantity` 并采用 `.staging` + SHA-256 原子重命名提交 |
| **P0** | **`train`** | Worker 未设 `hostname`/`subdomain` 且 `MASTER_ADDR` 误拼为不可解析的 `{job}-0.{ns}.svc`；`PodGroup.minResources` 硬编码 `1C1G` 造成伪成组死锁；单节点失败后未清理其余活跃节点空烧卡时 | 显式注入 `hostname` + `subdomain: {job}-master` 对齐 `{job}-0.{job}-master.{ns}.svc`；`minResources` 等于精确 `Workers × InstanceType`；单点失败立即全组止损并按 `maxRetries` 换机续训 |
| **P0** | **`infer`** | 升级时单次循环全删旧副本导致 100% 断流；开启 `distributed` 创建完 LWS 未返回又重复创建单机 Pod 双倍占卡；缺 `StartupProbe` 致百 GB 模型加载超 90s 被误杀重启 | 实施 `maxSurge/maxUnavailable` 门控滚动/手动分批升级；严格互斥执行单机/LWS/分离分支；配齐 `30m` `StartupProbe` 与 `120s` `preStop` SSE 流式排空 |
| **P0** | **`devbox`** | `hub` `:stop` 写 `spec.suspend` 而 CRD 仅定义 `startSuspended` 致启停错位；运行态 `ensurePod` 忽略改配；仅挂空目录未覆盖主目录与包路径；未注册 Finalizer | 统一 `spec.suspend` 字段契约；基于 `pod-spec-hash` 执行“优雅删旧 Pod → 确认 RWO `VolumeAttachment` 解绑 → 拉起新规格 Pod”；落盘用户空间目录树持久化并补齐 Finalizer |
| **P1** | **`metering` + `hub`** | `5m` 采样盲区导致 `< 5m` 短任务删除后 100% 漏计；同一小时内同实例多次启停被吞增量；`hub` 使用 `float64` 求和且 `Limit: 5000` 截断 | 中心 `kp-hub` 单套 PostgreSQL 承载 Append-Only 幂等 `metering_records`（整点切片 + 终态同事务原子尾结 + 5m 延迟清理子集群 CRD 释放 `etcd`）；子集群增加 Pod 删除前强制结清钩子、精确界定 `PodScheduled → FinishedAt` 并全链路采用 `big.Rat` / `NUMERIC` 定点数 |
| **P1** | **`image`** | 强迫调用方按构建模式区分提交至 `{workspace}` 或 `{workspace}-build` 双空间；`podLogTail` 从头读 8KiB 截断末尾产物 JSON | 所有 `ImageBuild` 100% 统一提交至主空间 `{workspace}`（跨空间 BuildKit 改用标签 Watch + Finalizer）；改用容器 `termination-log` 原子回传构建结果 JSON |
| **P1** | **`gateway`** | 分散在 `SSHRouteReconciler` 并发挑端口存在 TOCTOU 撞端口竞态；千租户常驻 `kp-fileagent` 浪费内存 | 恢复原 `wutz/sshgateway` 单端口 `sshpiperd` 用户名路由为主推模式（端口池模式收口至单一 `SSHGatewayReconciler` 原子锁分配）；边缘网关本地缓存 JWKS 离线验签 15m Ed25519 STS JWT；`kp-fileagent` 按需秒级唤醒、空闲 `30m` 缩至 `0` |
| **P1** | **`observability`** | 原系统仅能查活跃单 Pod 实时流，崩溃/挂起后日志灭失且无 GPU/RDMA/LLM 指标与节点硬件归因 | 新增 `modules/observability` 与边缘 `kp-o11y-gateway`（离线验签 STS JWT + 语法树强注入租户命名空间），终态 CRD 延迟 5m 清理确保尾部日志排空入 VictoriaLogs，原始遥测绝不进 PG 与 `etcd` |
| **P2** | **`rl` (实验)** | `SharedVolume` 漏加 `kp-sharedvolume-` 前缀断链；多异构角色池独立申请易发生跨作业死锁 | 复用统一卷推导纯函数，接入 Kueue 多 PodSet 联合原子准入与 Checkpoint 原子目录重命名 |
| **P2** | **`sandbox` (实验)** | 主容器跑 `sleep infinity` 未启动 `:8080` Agent；硬编码覆盖镜像 `PATH`；池镜像更新不刷新存量 `Warm` 实例 | 改由 `sandbox-agent serve` 作为 PID 1 守护进程收割子进程、动态保留前置拼接 `PATH`、按 `template-hash` 滚动刷新空闲热池 |
