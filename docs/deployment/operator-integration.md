# 部署指南（二）：单集群基础设施环境准备与 `charts/kp-cluster` 算力底座部署指南

本指南面向负责建设与运维 AI 算力集群（标准 K8s GPU 集群或边缘单机 K3s）的平台基础设施与运维团队，用于准备底层驱动、存储 CSI、调度组件，并部署完整的 **`charts/kp-cluster` 单集群算力底座**。

> **对外接口边界铁律（必读）**：
> - KubePort **统一通过 `charts/kp-cluster` 内置的无状态 REST API Server（`kp-apiserver`，`api.enabled=true`）对外提供对接**（Google AIP `/v1` REST API、`kpctl` CLI / MCP 与内嵌 Web 控制台）；
> - 集群内的 Kubernetes Operator 及 `*.scclabs.dev` CRD 属于**内部算力执行引擎**，**不向外部业务系统或用户暴露底层 `kube-apiserver` 或分发 kubeconfig**；
> - 完整的 API 网关生产配置与第三方对接指南，请参阅 [部署指南（一）：单集群一体化部署与第三方标准对接指南](./standalone-and-demo.md) 与 [全功能 REST API 参考规范](./api-integration-reference.md)。

## 1. 算力集群前置环境要求

### 1.1 必选驱动与存储网络组件

| 组件类别 | 版本与配置要求 | 基础设施职责说明 |
| :--- | :--- | :--- |
| **Kubernetes & Helm** | K8s `v1.28+`（推荐 `v1.31 ~ v1.34`）或轻量单机 K3s；Helm `v3.12+` | 支撑 OpenAPI CRD Schema 校验与 `charts/kp-cluster` 安装 |
| **容器网络 (CNI)** | 推荐 [Cilium](https://docs.cilium.io/en/stable/)（或兼容 `NetworkPolicy` 的 CNI） | 执行工作空间基准入站策略与 `NetworkAccessPolicy`（在 Cilium 下支持 `CiliumNetworkPolicy` `toFQDNs` 域名过滤、`egressDeny` 与 `169.254.169.254/32` SSRF 阻断）；支持 `LoadBalancer` / `externalTrafficPolicy: Local` 暴露 `SSHGateway` |
| **L7 网关 (Gateway API)** | Kubernetes Gateway API `v1.1+`（可选 Envoy Gateway `v1.1+`） | 承载 `HTTPGateway` 与 `GatewayRoute`，配合 Envoy `SecurityPolicy` / `ClientTrafficPolicy` 提供源 CIDR 过滤、XFF `trustedProxyHops` 与 `/v1/auth/verify` 转发鉴权 |
| **加速器插件** | GPU Device Plugin / GPU Operator 及可选 RDMA 插件 | 向节点注册 `nvidia.com/gpu` 与 `rdma/hca`；NodeHardwareProbe 自动探测节点 GPU 规格并生成 `elastic-*` 同构资源池 |
| **持久化存储 CSI** | RWO 块存储 CSI + RWX 并行存储 CSI + 节点 `/dev/fuse` 设备 | 分别承载系统盘/`CloudDisk`、`SharedVolume` 并行卷；`InferService` 通过无特权 GeeseFS Native Sidecar 直接挂载 `ObjectMount`（无需 CSI） |
| **容器镜像仓库** | [Harbor](https://goharbor.io/)（`v2.8+`）或标准 OCI Registry | 托管公共基础镜像与构建产物 |

### 1.2 统一单调度器混部方案与按需增强组件（`RESTMapper` 自动探测）

为避免**开发机（`DevBox`）、在线推理（`InferService`）与分布式训练（`TrainJob`）**在同一 GPU 池混部时出现双调度器脑裂与节点碎片打散，KubePort 统一采用 **`kube-scheduler` 单调度器 + [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/)** 架构（**不再依赖 Volcano**）：

- **[Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/)（`kueue.x-k8s.io/v1beta1` / `v1beta2`，推荐生产必装）**：
  - `Workspace` 的 `computeQuotas`、`spotQuota` 与 `subQueues` 由控制器自动投影为 `ClusterQueue` / `LocalQueue`，并由 `CohortProjectionReconciler` 自动接入统一根 Cohort（`root-gpu-pool`）实现跨空间空闲借用与单向抢占；
  - `DevBox`、`InferService`（含 `LeaderWorkerSet`）、`TrainJob` 与 `BenchmarkSuite` 均可通过 `spec.queue` 与 `spec.priority` 纳入 Kueue 配额记账；平台自动安装五级 `PriorityClass`（`charts/kp-cluster/templates/priorityclasses.yaml` 与 `NodeHardwareProbeReconciler` 维护）：**`kp-infer-high (10000) > kp-devbox (5000) > kp-train (1000) > kp-tidal-batch (-500) > kp-spot-opportunistic (-1000, preemptionPolicy: Never)`**（`preemptible: true` 作业自动调度到低优抢占队列）；
  - `NodeHardwareProbeReconciler` 自动发现集群同构 GPU/CPU 节点并合成为 `elastic-*` 弹性 `ResourcePool` 与切分 `InstanceType`；专属池变更由 `ResourcePoolReconciler` 自动向节点同步独占 Taint；
  - 多节点 `TrainJob` 自动注入 `kueue.x-k8s.io/pod-group-name` 与 `kueue.x-k8s.io/pod-group-total-count`，配合 Kueue `waitForPodsReady` 实现全有或全无（All-or-Nothing）成组准入。
- **[LeaderWorkerSet (LWS)](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/)**：`InferService` 自动启用跨节点显存分片分布式推理（Kueue 原生纳管）；
- **[gVisor](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/) / [Kata Containers](https://katacontainers.io/)**：启用实验性 `sandbox` 模块时提供内核/虚拟化强隔离。

> 未安装上述组件时，集群 Operator 自动降级为基础原生模式运行（所有负载始终走默认 `kube-scheduler`）。

## 2. 安装 `charts/kp-cluster` 算力底座

在完成前置组件与集群边缘监控采集栈（[DCGM Exporter](https://docs.nvidia.com/datacenter/cloud-native/gpu-telemetry/latest/dcgm-exporter.html) + [VictoriaMetrics](https://docs.victoriametrics.com/victoriametrics/cluster-victoriametrics/) + [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/)）就绪后，直接安装 `charts/kp-cluster`（零外部数据库、零反向隧道）：

```yaml
# values-single-cluster.yaml
deploymentMode: split   # 单机 K3s 边缘节点或轻量测试集群可设为 allInOne

image:
  registry: ghcr.io/scclabs/kubeport
  pullPolicy: IfNotPresent

# 开启集群内置无状态 REST API Server 与 Web 控制台（kp-apiserver）
api:
  enabled: true
  replicas: 2
  clusterName: "cn-north-az1"
  displayName: "CN North AZ1"
  keysSecret: "kp-api-keys"
  sts:
    signingKeySecret: "kp-sts-ed25519"
  gateway:
    enabled: true
    parentName: default
    parentNamespace: kubeport-system
    sectionName: https
    host: kp.cn-north-az1.example.com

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
    -f values-single-cluster.yaml --wait
```

完成安装后，即可直接通过本集群的 API 网关（`kpctl` / 内置 Inspector / REST API）初始化 `ResourcePool`、`InstanceType`、`Workspace` 与 `SSHKey` 并对外提供算力服务。

## 3. 集群运行边界与运维铁律

- **统一认证与物理隔离**：外部业务系统、脚本与研发成员统一通过 `kp-apiserver` REST API 提交资源（多租户角色鉴权由上层 `kubeport-cloud` 统一强制执行），由 `kp-apiserver` 完成集群级 AuthN、命名空间与共享存储边界检查，集群控制器校验资源池白名单、网络策略与配额红线；
- **严禁分发集群 kubeconfig**：任何场景下都不应向外部业务方或研发用户分发算力集群 kubeconfig。
