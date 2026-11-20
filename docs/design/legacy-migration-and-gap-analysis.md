# 前身子项目导入映射、模块缺口补齐与架构审查改进总表

本文档汇总三部分核心内容：(1) 合仓前各独立子项目向 `kubeport` 单仓的导入映射与功能补齐矩阵；(2) CQRS 双平面与双轨第三方集成定位；(3) **对现有原型代码与早期设计逐模块交叉审查发现的 12 项深层工程缺陷及其改进规范总账本**。

## 1. 架构基线与双轨集成定位

1. **推荐第三方标准集成路径（Tier 1，覆盖 90% 团队）：直接对接 `kp-hub` 统一 REST / ConnectRPC 接口**
   - 算力编排走无状态 CRD 转发与 Kubernetes User Impersonation；
   - 高频可观测性查询（多 Rank 实时/历史日志、GPU/RDMA/LLM 指标、受限 PromQL）旁路 `kube-apiserver` 直连集群 `kp-o11y-gateway`；
   - 海量长周期计量流水由集群 72h `UsageRecord` Outbox 异步幂等归档至中心 PostgreSQL / ClickHouse 数据库并定期 GC etcd，支撑亚秒级跨月多维聚合。
2. **底层内核集成路径（Tier 2，面向 10% 自有监控与数仓底座团队）：仅部署 `charts/kp-cluster` 对接 K8s CRD**
   - 算力集群 Operator 与零控制器依赖 `apis/` 子模块保持 100% 断网闭环自治。
3. **机制与商业策略彻底剥离**：全栈不内置免费功能、赠送额度、套餐折扣或余额停机逻辑。

## 2. 前身子项目导入与模块补齐全景矩阵

| 领域 | 原规划子项与前身子项目 | KubePort 对应模块 (`v1alpha1`) | 设计文档与补齐结论 |
| :--- | :--- | :--- | :--- |
| **租户** | 工作空间（`wutz/workspace`） | `modules/workspace` (`workspace.scclabs.dev`) | [租户工作空间设计](./workspace.md) + [零信任安全与准入控制](../architecture/security-and-admission.md) |
| **计算（主力）** | 开发机（`wutz/devpilot`） | `modules/devbox` (`devbox.scclabs.dev`) | [开发机与轻量工作台设计](./devbox.md) |
| **计算（主力）** | 训练任务（`wutz/trainpilot`） | `modules/train` (`train.scclabs.dev`) | [分布式训练与压测设计](./train.md) |
| **计算（主力）** | 推理服务（`wutz/inferpilot`） | `modules/infer` (`infer.scclabs.dev`) | [推理服务设计](./infer.md) |
| **存储（配套）** | 全闪存储管理 + 对象存储挂载 | `modules/storage` (`storage.scclabs.dev`) | [存储管理设计](./storage.md)（补齐原生 PVC 六大缺口与 [JuiceFS CSI](https://juicefs.com/docs/csi/introduction/) 缓存挂载） |
| **存储（配套）** | 镜像管理与构建（`imagedock` / `wutz/imagebuild`） | `modules/image` (`image.scclabs.dev`) | [镜像船坞与构建设计](./image.md) |
| **存储（配套）** | 模型（`wutz/modeldock`）+ 数据集管理 | `modules/catalog` (`catalog.scclabs.dev`) | [模型与数据集目录设计](./catalog.md) |
| **网络（配套）** | SSH（`wutz/sshgateway`）+ 文件（`wutz/fileserver`）+ HTTP 网关 | `modules/gateway` (`gateway.scclabs.dev`) | [网络与对外服务网关设计](./gateway-and-network.md) |
| **可观测（新增）** | 伴随式日志、GPU/LLM 指标与故障归因 | `modules/observability` (`o11y.scclabs.dev`) | [可观测性子模块设计](./observability.md) |
| **计量（重设计）** | 计量系统（`wutz/kubemeter`） | `modules/metering` (`metering.scclabs.dev`) | [资源计量与归档库设计](./metering.md) |
| **统一网关** | 多集群统一 API 与客户端 | `hub/` + `cli/` + `web/` (`cluster.scclabs.dev`) | [统一 API 网关设计](./hub-and-clients.md) + [第三方 API 对接参考](../deployment/api-integration-reference.md) |
| **实验前瞻** | 强化学习 + 安全沙箱 | `modules/rl` + `modules/sandbox` | [强化学习设计](./experimental-rl.md) · [安全沙箱设计](./experimental-sandbox.md) |

## 3. 全模块不合理设计审查与改进总账本（Code-vs-Target Hardening Ledger）

通过对当前代码库与早期设计的逐行交叉审计，识别出以下 **12 项关键工程缺陷**，均已在各模块设计文档中完成改进方案定稿，供后续编码迭代按优先级逐项收敛：

| 优先级 | 涉及模块 | 原实现 / 早期设计中的不合理点 | 改进后的工程规范（详见对应设计文档） |
| :--- | :--- | :--- | :--- |
| **P0** | **全局计算负载** (`kubeutil`) | 未挂载内存型共享内存卷，容器默认 `64MiB` 共享内存导致 PyTorch `DataLoader`、NCCL 机内通信与 vLLM 多卡 IPC 启动即崩溃（`Bus error`） | 为 `DevBox`、`TrainJob`、`InferService`、`RLJob` 默认自动注入 `medium: Memory`、`sizeLimit` 为请求内存 `50%` 的共享内存卷（受容器内存 cgroup 约束） |
| **P0** | **`workspace` + 全负载** | 各负载控制器仅读取了 `InstanceType` 选择器而忽略了 `ResourcePool` 的 `NodeSelector`/`Taints` 与租户白名单，存在跨池混跑与越权占卡漏洞 | 引入准入控制 Webhook/CEL 校验命名空间与池白名单，并通过 `PlacementFor(pool, it)` 强制合并池级选择器与污点容忍；禁止租户直建裸 Pod 绕过控制器 |
| **P0** | **`storage` + `catalog`** | 集群级 `SharedVolume` / `PublicData` / 公共 `ModelVersion` 未在租户命名空间物化 PVC（Pod 无法跨空间挂 PVC 永久 `Pending`）；且仅靠 Pod `SubPath` 隔离易被绕过越权读全盘；`catalogpack` 对空容量调用 `MustParse` 会触发进程 Panic | 新增跨命名空间静态 PV/PVC 投影控制器，将租户子目录根路径物理下沉锚定在静态 PV CSI 属性层；将 `MustParse` 替换为安全错误返回，物化改为 `.staging` + SHA-256 原子提交信标，并禁止辅助下载 Pod 落入 GPU 节点产生碎片 |
| **P0** | **`train`** | Worker 未设置 `hostname`/`subdomain` 且 `MASTER_ADDR` 拼为不可解析的 `{job}-0.{ns}.svc`；Volcano `PodGroup.minResources` 硬编码为 `1C1G` 导致伪成组死锁；单节点失败后未立即清理其余活跃节点导致空烧卡时 | 显式注入 `hostname` + `subdomain: {job}-master` 对齐标准 FQDN `{job}-0.{job}-master.{ns}.svc`；`minResources` 精确等于 `Workers × InstanceType`；任一节点失败立即全组止损，支持 `maxRetries` 递增 `attempt` 整组续训 |
| **P0** | **`infer`** | 版本变更时在单个循环内一次性删除全部旧副本导致线上 100% 断流；启用 `distributed` 时创建完 LWS 未返回又重复创建单机 Pod 双倍抢卡；缺少 `StartupProbe` 导致大模型加载超 90s 被误杀重启 | 实施受 `maxUnavailable` 门控的逐批滚动升级与 `{svc}-stable`/`{svc}-canary` 双 Service 权重切流；严格互斥执行单机 Pod 与 LWS 分支；增加最长 30m `StartupProbe` 与 `preStop` 流式优雅排空 |
| **P0** | **`devbox`** | 仅挂载 `/var/lib/kubeport/upper` 空目录导致用户主目录与 `conda/pip` 包挂起即丢；运行态 `ensurePod` 忽略规格变更导致 `resize` 失效；直接跨节点重建 RWO 卷易触发 `Multi-Attach` | 默认采用零特权用户空间目录树持久化映射（覆盖主目录与 `conda/usr-local`）；基于 `pod-spec-hash` 执行“优雅终止旧 Pod → 确认 RWO 卷解绑 → 创建新 Pod”状态机，强制要求网络块存储 |
| **P1** | **`metering` + `hub`** | `5m` 轮询间隔导致运行不足 5 分钟即停止/删除的短任务 100% 漏计；同一小时内同实例多次启停被 `AtLeast` 吞掉增量；`hub/metering.go` 使用 `float64` 求和且 `List(Limit: 5000)` 截断 | 增加 Pod 删除前强制结清钩子（Finalizer / 终止事件即时刷盘）与按 Pod UID 切片累加机制；精确界定 `PodScheduled → FinishedAt` 物理槽位区间；全链路统一 `big.Rat` / PostgreSQL `NUMERIC(24,6)` 并落地 72h Outbox 归档与 GC |
| **P1** | **`image`** | 强迫用户按构建模式区分提交至 `{workspace}` 或 `{workspace}-build` 两个命名空间；活跃开发机直接挂盘快照存在脏页风险；`podLogTail` 从头截取 8KiB 会丢弃末尾结果 JSON | 所有 `ImageBuild` 统一提交于主空间 `{workspace}`（跨空间 BuildKit Pod 改用标签 Watch + Finalizer 管理）；优先采用 CSI `VolumeSnapshot` 一致性克隆提取；改用 `/dev/termination-log` 原子回传构建产物 JSON |
| **P1** | **`gateway`** | 分散在 `SSHRouteReconciler` 中并发读取分配端口存在 TOCTOU 双发撞端口竞态；每租户常驻 `kp-fileagent` 在多租户规模下浪费内存 | 主推单端口 `sshpiperd` 用户名路由模式（零端口分配）；端口池模式收敛至单一 `SSHGatewayReconciler` 原子锁分配；`kp-fileagent` 升级为按需秒级唤醒与空闲 30m 缩至 0 |
| **P1** | **`observability`** | 仅支持单活跃 Pod 实时流，崩溃/挂起后日志丢失且无 GPU/LLM 指标与硬件故障归因 | 落地 `modules/observability` 与旁路 APIServer 的 `kp-o11y-gateway`，提供双态多 Rank 日志、标准化指标与脱敏节点硬件异常归因 |
| **P2** | **`rl` (实验)** | `SharedVolume` 未加 `kp-sharedvolume-` 前缀断链；采样池与训练池独立申请易发生跨作业死锁 | 统一卷推导函数，接入 Kueue 多角色联合原子准入与权重原子重命名发布 |
| **P2** | **`sandbox` (实验)** | 主容器运行 `sleep infinity` 未启动 `sandbox-agent :8080`；硬编码覆盖镜像 `PATH`；池镜像更新不刷新存量 `Warm` 实例 | 改由 `sandbox-agent serve` 作为 PID 1 入口守护并收割僵尸进程、动态前置拼接 `PATH`、按 `template-hash` 滚动刷新空闲热池 |
