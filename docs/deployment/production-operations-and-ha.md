# 生产高可用运维、GPU 节点故障自愈与升级灾备指南

本指南面向负责大规模 GPU 智算集群日常稳定性保障的 SRE 与平台运维团队，定义 **KubePort** 控制面无损升级、GPU 物理硬件故障隔离自愈闭环、etcd 与数据库灾备及自监控规范。

## 1. 控制面高可用与业务零中断滚动升级

### 1.1 控制面与运行态工作负载彻底解耦原则

KubePort 所有 Operator（`kp-operator-core`、`kp-operator-workload`）与中心网关（`kp-hub`）均遵循**“控制面重启零数据面闪断”**准则：
- **升级 `kp-hub`**：`kp-hub` 无状态多副本部署（建议生产 `replicaCount >= 2` 配合 PodAntiAffinity）；滚动升级期间，算力集群的 `kp-cluster-agent` 在检测到单条 mTLS 隧道流断开后，在百毫秒内通过指数退避自动重连至健康副本，正在运行的训练与推理容器完全无感。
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

## 3. etcd 容量防护、计量账本灾备与数据一致性保障

1. **算力集群 etcd 水位保护**：
   - 严禁关闭已归档 `UsageRecord` CR 的 TTL 回收机制（默认保留 `72h`）；
   - 已终态（`Succeeded` / `Failed`）的历史 `TrainJob`、`ImageBuild` 与 `Released` 态 `SandboxClaim` 建议配置保留上限（如保留 `7～14 天` 元数据，详细日志与指标早已持久化在 [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/) 与 [VictoriaMetrics](https://docs.victoriametrics.com/victoriametrics/cluster-victoriametrics/) 中）。
2. **中心计量数据库（PostgreSQL / ClickHouse）高可用与灾备**：
   - 计量归档库承载对外结算对账核心数据，生产环境必须采用主从流复制或分布式多副本部署，并开启每日全量备份 + WAL/Binlog 时间点恢复（PITR）；
   - 万一中心计量数据库经历极端故障回滚了最近数小时数据，由于各算力集群本地 etcd 仍保留最近 `72 小时` 的不可变 `Sealed` `UsageRecord` Outbox，重启 `kp-hub` `Metering Ingestor` 并回拨同步位点即可 **100% 无损重放恢复全部账单流水**！
3. **共享并行存储与镜像仓库灾备**：
   - 租户核心资产集中在并行文件系统（`SharedVolume`）与 [Harbor](https://goharbor.io/) 镜像仓库：建议启用 Harbor 跨可用区异步镜像复制（映射于 `ImageRegistry.spec.replicas[]`），并对关键 `ModelVersion` / `DatasetVersion` 启用对象存储冷备归档。

## 4. 平台控制面自身可观测性黄金指标

运维监控系统应统一抓取 `kp-operator-core`、`kp-operator-workload` 与 `kp-hub` 暴露在 `:8081/metrics` 的自身运行指标并配置核心告警：

| 监控对象 | 关键指标 / 状态信号 | 推荐告警阈值 |
| :--- | :--- | :--- |
| **Operator 调谐环健康度** | `controller_runtime_reconcile_errors_total`、`workqueue_depth` | 连续 `5m` 错误率大于 `1%` 或队列积压持续增长不收敛 |
| **计量采集存活自检** | `Workspace.status.conditions[type="MeteringCollecting"].lastTransitionTime` | 距当前时间超过 `15m` 未刷新（疑似采集器卡死或失主） |
| **多集群反向隧道健康** | `ManagedCluster.status.agentSilent == true` 或 `Ready != True` | 任一生产可用区集群断连或静默假死超过 `2m` |
| **安全沙箱热池枯竭** | `SandboxPool` 当前空闲 `Warm` 实例数 `/ warmPoolSize` | 空闲水位连续 `3m` 低于 `20%`（热池扩容跟不上突发申领速率） |
