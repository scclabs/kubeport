# 生产高可用运维、GPU 节点故障自愈与升级灾备指南

本指南面向负责大规模 GPU 智算集群日常稳定性保障的 SRE 与平台运维团队，以**单集群生产高可用运行**为主线，定义 **KubePort** 控制面无损升级、GPU 物理硬件故障隔离自愈闭环、`etcd` 与核心资产灾备及自监控规范，并在 §4 补充**多集群联邦扩展（`--mode=fleet`）**的专项运维要点。

## 1. 单集群控制面高可用与业务零中断滚动升级

### 1.1 控制面与运行态工作负载彻底解耦原则

KubePort 所有集群组件——包括无状态单集群 API 网关（`kp-hub --mode=standalone`）与 Operator 套件（`kp-operator-core`、`kp-operator-workload`）——均遵循**“控制面重启零数据面闪断”**准则：
- **单集群 API 网关高可用（`charts/kp-cluster` `api.enabled=true`）**：`kp-hub --mode=standalone` 无外置数据库状态，配置共享 Ed25519 签名密钥（`api.sts.signingKeySecret`）后即可设置 `api.replicas >= 2` 配合 PodAntiAffinity 实现无状态水平高可用。各边缘网关本地缓存 `/.well-known/jwks.json` 离线验签，API 网关滚动重启期间线上推理流量、SSH 开发终端与日志监控查询零闪断。
- **Operator 控制器高可用**：`kp-operator-core` 与 `kp-operator-workload` 通过 Kubernetes Lease 执行 Leader Election（建议 `operator.replicas: 2` 一主一备热待命）。升级 Operator 二进制绝不会重启已创建的 `DevBox`、`TrainJob` 或 `InferService` Pod（控制器仅在关键拓扑摘要变化时才更新底层 Pod）。

### 1.2 单集群 CRD Schema 演进与标准升级操作顺序

单集群变更严格遵循**“先向后兼容演进 CRD → 再滚动升级 `charts/kp-cluster`（Operator + 无状态 API 网关）”**：

```console
# 1. 先应用新版 CRD 定义（Helm 默认不自动覆盖已安装的 crds/ 目录，需显式 Server-Side Apply）
$ kubectl apply --server-side -f ./charts/kp-cluster/crds/

# 2. 滚动升级单集群 Operator 与内置无状态 API 网关，并观察选主与调谐错误率
$ helm upgrade kubeport ./charts/kp-cluster -n kubeport-system -f values-standalone-prod.yaml --wait
```

> **若涉及存量旧标签迁移**：先运行 `./hack/migrate-from-legacy.sh`（Dry-Run 预览），核对无误后执行 `./hack/migrate-from-legacy.sh --apply` 幂等补齐新标签。

## 2. 大规模集群 GPU / RDMA 硬件故障自动隔离与任务自愈闭环

在百机千卡集群中，单卡显存 ECC 双比特翻转、Xid 掉卡或光模块闪断是日常高频事件。若故障节点未被及时打上污点隔离，新提交或容错重拉起的 `TrainJob` 会被 Kubernetes Scheduler 反复调度回同一台坏机器，形成“秒级崩溃消耗光重试次数”的故障黑洞！

生产环境标准闭环由四步自动衔接组成：

```mermaid
graph LR
    Detect["1. 节点硬件异常检测<br/>DCGM Exporter / NPD 捕获<br/>Xid 48/79/94 · DBE ECC · IB Down"] --> Taint["2. 自动封锁与隔离污点<br/>Cordon 节点并打上<br/>scclabs.dev/gpu-unhealthy:NoSchedule"]
    Taint --> Attribute["3. 故障归因记录<br/>kp-o11y-gateway 关联受影响负载<br/>生成 NODE_GPU_HARDWARE_FAULT 事件"]
    Attribute --> Heal["4. 工作负载分级自愈<br/>• TrainJob: 全组止损 + 新健康节点续训<br/>• InferService: 自动剔除异常副本补新卡"]
```

1. **硬件故障信号源**：通过 [NVIDIA DCGM Exporter](https://docs.nvidia.com/datacenter/cloud-native/gpu-telemetry/latest/dcgm-exporter.html) 与 Node Problem Detector 实时监测致命硬件指标（不可恢复双比特 ECC 错误 `DCGM_FI_DEV_ECC_DBE_VOL_TOTAL > 0`、致命 Xid 码 `31/43/48/63/64/74/79/94/95`、NVLink 链路断开、RoCE/IB 网卡链路 Down）。
2. **先隔离节点、再重启任务（Taint-Before-Evict 铁律）**：节点健康守护组件必须在驱逐或重启受损容器**之前**，先将该物理节点标记为不可调度（`unschedulable: true` 或添加故障 Taint），确保 `TrainJob` 递增 `attempt` 重建整组 Worker 时 100% 落在其他健康节点上。
3. **维修验收准入闭环**：线下更换光模块或 GPU 模组修复后，运维人员在独立验收池对该节点运行单机/双机 `BenchmarkSuite`（`pattern: nccl-test`）门禁压测，`status.results[].passed == true` 后方可解除隔离污点重返生产资源池。

## 3. 单集群 `etcd` 容量防护与核心资产灾备

1. **单集群 `etcd` 低水位保护**：
   - `modules/metering` 的不可变 `UsageRecord` CR 内置默认 `72h` TTL 自动回收机制，防止计量流水长期堆积；
   - 批处理任务（`TrainJob`、`ImageBuild`）的完整日志归档在集群 [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/) 中，建议配合定期归档/清理已终结历史 CR（或按需由上层业务系统定时拉取归档后清理），避免数万条历史批处理对象撑爆 `etcd`；
   - 集群 Kubernetes `etcd` 必须开启定期快照备份（推荐每小时快照 + 异地对象存储归档），以便极端故障下快速恢复 CRD 声明态。
2. **共享并行存储与镜像仓库灾备**：
   - 租户核心资产集中在并行文件系统（`SharedVolume`）与 [Harbor](https://goharbor.io/) 镜像仓库：建议启用 Harbor 跨可用区异步镜像复制（映射于 `ImageRegistry.spec.replicas[]`），并对关键 `ModelVersion` / `DatasetVersion` 启用对象存储冷备归档。

## 4. 可选扩展：多集群联邦模式（`--mode=fleet`）专项运维与灾备

> 仅当部署了 `charts/kp-hub`（`mode: fleet`）多集群联邦控制面时适用本节。

1. **多集群升级顺序**：严格遵循 **先升级各算力集群 CRD → 灰度升级单可用区 `charts/kp-cluster` → 最后升级联邦 `charts/kp-hub`**；`kp-cluster-agent` 在隧道断开后百毫秒内自动重连健康 Hub 副本。
2. **多副本无状态 `kp-hub` 高可用**：多副本部署（`replicaCount >= 2`）必须配置共享 `database.urlSecret`、`sts.signingKeySecret` 及隧道入口粘性路由；下行 Dispatcher 通过 PostgreSQL `FOR UPDATE SKIP LOCKED` 并发安全抢占待同步行并执行幂等 **Server-Side Apply**，即便副本中途宕机也绝不产生重复孤儿 Pod。
3. **单 PostgreSQL 高可用、终态 5 分钟延迟 GC 与反熵自愈**：
   - 启用单套 PostgreSQL 持久化时，批处理任务进入终态后立即在 PG 事务内冻结归档并结算尾账，同时调度 **5 分钟延迟 `GC_CLEANUP`**（预留给 `vlagent` 排空容器尾部日志入 VictoriaLogs）自动清理子集群 CRD 释放 `etcd`；
   - PostgreSQL 生产环境须配置主从流复制 + 每日全量备份 + WAL 时间点恢复（PITR），确保部分索引 `idx_workloads_pending_sync` 与 `idx_workloads_active_quota` 健康；`kp-hub` 内置 **5 分钟反熵巡检（Anti-Entropy）**在极端网络闪断或数据库 PITR 恢复后自动交叉核验修复遗漏状态。

## 5. 平台控制面自身可观测性黄金指标

运维监控系统应统一抓取 `kp-operator-core`、`kp-operator-workload` 与 `kp-hub` 暴露在 `:8081/metrics` 的自身运行指标并配置核心告警：

| 监控对象 | 适用模式 | 关键指标 / 状态信号 | 推荐告警阈值 |
| :--- | :--- | :--- | :--- |
| **Operator 调谐环健康度** | 单集群（必选） | `controller_runtime_reconcile_errors_total`、`workqueue_depth` | 连续 `5m` 错误率大于 `1%` 或队列积压持续增长不收敛 |
| **集群计量采集存活自检** | 单集群（必选） | `Workspace.status.conditions[type="MeteringCollecting"]` | 采集状态超过 `15m` 未刷新或出现持续错误 |
| **安全沙箱热池枯竭** | 单集群（启用 `sandbox`） | `SandboxPool` 当前空闲 `Warm` 实例数 `/ warmPoolSize` | 空闲水位连续 `3m` 低于 `20%`（热池扩容跟不上突发申领速率） |
| **Hub Sync Engine 同步积压** | 多集群扩展（`fleet`） | `desired_gen != synced_gen` 待同步行数、`sync_attempts > 5` 负载数 | 待同步积压持续 `3m` 超过 `100` 行，或单集群退避重试不收敛 |
| **中心 PostgreSQL 健康与连接池** | 多集群扩展（`fleet` + PG） | 主从复制延迟（WAL Lag）、事务咨询锁等待耗时、连接池饱和度 | 复制延迟超过 `5s` 或 `pg_advisory_xact_lock` P99 等待超过 `500ms` |
| **多集群连接与隧道健康** | 多集群扩展（`fleet`） | `clusters.last_heartbeat_at` / `ManagedCluster.status.agentSilent == true` | 任一生产算力集群断连或静默假死超过 `2m` |
