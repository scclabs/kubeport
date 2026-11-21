# 部署指南（二）：底层 Kubernetes Operator 独立部署指南（面向自有监控与数仓底座团队）

本指南面向**已具备成熟自研多集群 Kubernetes 管控平台、自有全局监控/日志中心以及自有计费数仓的底层基础设施团队（约占 10% 的深度内核集成场景）**。

> **架构选型提示**：如果您需要开箱即用的多集群统一 Google AIP `/v1` 接口、两级商业多租户（直客/渠道分销）、单 PostgreSQL 终态归档与秒级计量流水，以及持 15 分钟 Ed25519 STS 直连边缘日志/GPU/LLM 监控网关的能力，**强烈建议优先采用 [部署指南（一）：`kp-hub` 统一平台部署与第三方标准对接指南](./standalone-and-demo.md) 直接对接 `kp-hub` 接口**，无需自行处理多集群路由、`kube-apiserver` 查询限流与子集群 `etcd` 历史对象膨胀问题。

## 1. 算力集群前置环境要求

### 1.1 必选驱动与存储网络组件

| 组件类别 | 版本与配置要求 | 基础设施职责说明 |
| :--- | :--- | :--- |
| **Kubernetes & Helm** | K8s `v1.28+`（推荐 `v1.31 ~ v1.34`）、Helm `v3.12+` | 支撑 CRD CEL 校验规则与 `charts/kp-cluster` 安装 |
| **容器网络 (CNI)** | 推荐 [Cilium](https://docs.cilium.io/en/stable/)（或兼容 `NetworkPolicy` 的 CNI） | 执行租户命名空间东西向隔离，可选启用 [Cilium BGP](https://docs.cilium.io/en/stable/network/bgp-control-plane/bgp-control-plane/) 暴露 SSH 网关 |
| **加速器插件** | GPU Device Plugin / GPU Operator 及可选 RDMA 插件 | 向节点注册 `nvidia.com/gpu` 与 `rdma/hca`；共享切分池可选配 HAMi 显存隔离插件 |
| **持久化存储 CSI** | RWO 块存储 CSI + RWX 并行存储 CSI + 可选 [JuiceFS CSI](https://juicefs.com/docs/csi/introduction/) | 分别承载系统盘/`CloudDisk`、`SharedVolume` 并行卷与对象存储本地缓存挂载 |
| **容器镜像仓库** | [Harbor](https://goharbor.io/)（`v2.8+`）或标准 OCI Registry | 托管公共基础镜像与租户构建产物 |

### 1.2 按需渐进增强的上游调度组件（`RESTMapper` 自动探测）

未安装以下组件时，Operator 自动降级为基础原生模式运行：
- **[Volcano Scheduler](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/)**：多节点 `TrainJob` 自动创建 `PodGroup` 启用原子成组调度；
- **[Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/)**：`Queue` 自动映射为 `ClusterQueue` / `LocalQueue` 实现空闲借用与抢占；
- **[LeaderWorkerSet (LWS)](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/)**：`InferService` 自动启用跨节点显存分片分布式推理；
- **[gVisor](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/) / [Kata Containers](https://katacontainers.io/)**：启用实验性 `sandbox` 模块时提供内核/虚拟化强隔离。

## 2. 仅部署算力集群 Operator 内核（`charts/kp-cluster`）

显式设置 `agent.enabled=false` 即可关闭向 `kp-hub` 的连接，使算力集群完全作为纯 Kubernetes CRD 控制面独立运行。

```yaml
# values-operator-only.yaml
deploymentMode: split   # 边缘或轻量测试集群可设为 allInOne

image:
  registry: ghcr.io/scclabs/kubeport
  pullPolicy: IfNotPresent

agent:
  enabled: false

modules:
  workspace: true
  storage: true
  catalog: true
  image: true
  metering: true
  gateway: true
  devbox: true
  train: true
  infer: true
  rl: false
  sandbox: false

operator:
  replicas: 2
  leaderElect: true
```

```console
$ helm upgrade --install kubeport ./charts/kp-cluster \
    --namespace kubeport-system --create-namespace \
    -f values-operator-only.yaml --wait
```

## 3. 纯 Operator 模式下的编码对接与数据消费规范

### 3.1 引入零控制器依赖的 `apis` Go 子模块编排负载

仓库内的 `apis/` 子模块仅依赖 `k8s.io/apimachinery`，基础设施团队可直接在自研管控后端中强类型构造并调谐 `*.scclabs.dev/v1alpha1` 资源（通过 `apis/scheme.Scheme()` 注册全部类型，使用 `apis/wellknown.WorkspaceNamespace(tenant)` 计算确定性租户命名空间）。

### 3.2 纯 Operator 模式下如何承接可观测性与计量归档？

当不部署 `kp-hub` 时，接入团队需在自有基础设施中承接以下两条高速数据链路，避免误用 Kubernetes APIServer 承载高频大吞吐查询：

1. **可观测性对接**：直接利用算力集群工作负载自动打上的标准标签（`workspace.scclabs.dev/name`、`kubeport.scclabs.dev/workload-kind`、`app.kubernetes.io/name`），接入自有 Prometheus / [VictoriaMetrics](https://docs.victoriametrics.com/victoriametrics/cluster-victoriametrics/) 联邦与 [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/) 日志中心，或单独在集群内部署无状态 `kp-o11y-gateway` 供内部网关直连（切勿将高频监控面板流量经由 `kube-apiserver` Service Proxy 转发）。
2. **计量 Outbox 消费与 etcd 清理**：编写轻量 Informer / 定时消费者拉取已封存（`spec.windowEnd` 非空）的 `UsageRecord` CR 幂等写入自有计费数据库，并在确认落库后清理历史 CR（或启用内置保留窗口 TTL），防止长周期运行撑满集群 etcd。
