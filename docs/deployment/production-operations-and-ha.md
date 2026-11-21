# 生产高可用运维、GPU 节点故障自愈与升级灾备指南

本指南面向负责大规模 GPU 智算集群日常稳定性保障的 SRE 与平台运维团队，定义 **KubePort** 控制面无损升级、GPU 物理硬件故障隔离自愈闭环、etcd 与数据库灾备及自监控规范。

## 1. 控制面高可用与业务零中断滚动升级

### 1.1 控制面与运行态工作负载彻底解耦原则

KubePort 所有 Operator（`kp-operator-core`、`kp-operator-workload`）与中心聚合控制面（`kp-hub`）均遵循**“控制面重启零数据面闪断”**准则：
- **升级 `kp-hub`**：`kp-hub` 多副本无状态部署（建议生产 `replicaCount >= 2` 配合 PodAntiAffinity）。下行 Dispatcher 通过 PostgreSQL `FOR UPDATE SKIP LOCKED` 并发安全抢占待同步行并对子集群执行幂等 **Server-Side Apply**，即便副本在收到 K8s 响应后、回写 `synced_gen` 前意外宕机，其余副本重试也绝不会产生重复的孤儿 Pod；同时，各边缘网关本地缓存 `/.well-known/jwks.json` 离线验签，升级期间线上推理流量、SSH 开发终端与日志监控查询零闪断；算力集群的 `kp-cluster-agent` 在隧道流断开后百毫秒内自动重连健康副本。
- **升级 `charts/kp-cluster` Operator**：控制器通过 Kubernetes Lease 执行 Leader Election（一主一备热待命）。升级 Operator 二进制绝不会重启已创建的 `DevBox`、`TrainJob` 或 `InferService` Pod（因为控制器仅在关键拓扑摘要变化时才更新底层 Pod）。

### 1.2 CRD Schema 演进与标准升级操作顺序

生产多集群变更严格遵循**“先演进 CRD（向后兼容新增可选字段） → 再灰度升级单可用区 Operator → 最后升级中心 `kp-hub`”**：

```console
# 1. 先应用新版 CRD 定义（Helm 默认不自动覆盖已安装的 crds/ 目录，需显式 apply）
$ kubectl apply --server-side -f ./charts/kp-cluster/crds/

# 2. 在灰度可用区升级 Operator 控制面并观察选主与调谐错误率
$ helm upgrade kubeport ./charts/kp-cluster -n kubeport-system -f values-cluster-prod.yaml --wait

# 3. 验证存量负载未发生非预期重建后，推进全量可用区与中心 kp-hub 升级
$ helm upgrade kp-hub ./charts/kp-hub -n kubeport-system -f values-hub-prod.yaml --wait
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

## 3. `etcd` 容量防护、单 PostgreSQL 灾备与反熵一致性保障

1. **算力集群 `etcd` 激进卸载保护**：
   - 在 `kp-hub` 统一控制面模式下，批处理任务（`TrainingJob`、`ImageBuildJob` 等）进入终态（`SUCCEEDED`/`FAILED`/`CANCELED`）后立即在中心 PostgreSQL 永久冻结归档并结算尾账，同时调度 **5 分钟延迟 `GC_CLEANUP`**（预留给节点 `vlagent` 排空容器尾部日志入 [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/)），随后自动删除子集群 CRD，使子集群 `etcd` 仅承载活跃运行态对象；
   - 子集群物理核验 `UsageRecord` Outbox CR 保持默认 `72h` TTL 回收机制；Tier-2 独立部署模式下历史终态 CRD 建议保留上限 `7～14 天`。
2. **中心唯一事实源 PostgreSQL 高可用、灾备与 5 分钟反熵自愈**：
   - 单套 PostgreSQL 承载全平台 6 组核心控制面表、IAM 绑定、终态归档与 `metering_records` 账本，生产环境必须采用主从流复制（同步备库 / 自动故障转移）+ 每日全量备份 + WAL 时间点恢复（PITR），并确保部分索引 `idx_workloads_pending_sync` 与 `idx_workloads_active_quota` 保持健康（开启合理 autovacuum）；
   - `kp-hub` 内置 **5 分钟反熵巡检（Anti-Entropy）**，定期比对数据库中 `is_active = TRUE` 的活跃负载与各在线集群内存 Informer 缓存（并结合子集群 `72h` 不可变 `Sealed` `UsageRecord` Outbox 核验），在极端网络闪断或数据库 PITR 恢复后自动修复遗漏状态并重放账单切片。
3. **共享并行存储与镜像仓库灾备**：
   - 租户核心资产集中在并行文件系统（`SharedVolume`）与 [Harbor](https://goharbor.io/) 镜像仓库：建议启用 Harbor 跨可用区异步镜像复制（映射于 `ImageRegistry.spec.replicas[]`），并对关键 `ModelVersion` / `DatasetVersion` 启用对象存储冷备归档。

## 4. 平台控制面自身可观测性黄金指标

运维监控系统应统一抓取 `kp-hub`、`kp-operator-core` 与 `kp-operator-workload` 暴露在 `:8081/metrics` 的自身运行指标并配置核心告警：

| 监控对象 | 关键指标 / 状态信号 | 推荐告警阈值 |
| :--- | :--- | :--- |
| **Hub Sync Engine 同步积压与退避** | `desired_gen != synced_gen` 待同步行数、`sync_attempts > 5` 负载数、反熵巡检修复计数 | 待同步积压持续 `3m` 超过 `100` 行，或单集群指数退避重试持续增长不收敛 |
| **中心 PostgreSQL 健康与连接池** | 主从复制延迟（WAL Lag）、事务咨询锁等待耗时、连接池饱和度 | 复制延迟超过 `5s` 或 `pg_advisory_xact_lock` P99 等待超过 `500ms` |
| **Operator 调谐环健康度** | `controller_runtime_reconcile_errors_total`、`workqueue_depth` | 连续 `5m` 错误率大于 `1%` 或队列积压持续增长不收敛 |
| **计量切片与采集存活自检** | 整点 `metering_records` 写入延迟、`Workspace.status.conditions[type="MeteringCollecting"]` | 整点后 `10m` 仍未完成切片写入，或子集群采集超过 `15m` 未刷新 |
| **多集群连接与隧道健康** | `clusters.last_heartbeat_at` / `ManagedCluster.status.agentSilent == true` | 任一生产算力集群断连或静默假死超过 `2m` |
| **安全沙箱热池枯竭** | `SandboxPool` 当前空闲 `Warm` 实例数 `/ warmPoolSize` | 空闲水位连续 `3m` 低于 `20%`（热池扩容跟不上突发申领速率） |
