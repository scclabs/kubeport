# 部署指南（二）：单集群基础设施环境准备与 `charts/kp-cluster` 算力底座部署指南

本指南面向负责建设与运维 AI 算力集群（标准 K8s GPU 集群或边缘单机 K3s）的平台基础设施与运维团队，用于准备底层驱动、存储 CSI、调度组件，并部署完整的 **`charts/kp-cluster` 单集群算力底座**。

> **对外接口边界铁律（必读）**：
> - KubePort **统一通过 `charts/kp-cluster` 内置的无状态 REST API Server（`kp-apiserver`，`api.enabled=true`）对外提供对接**（Google AIP `/v1` & `/api/v1` REST API、`kpctl` CLI / MCP 与内嵌 Web 控制台）；
> - 集群内的 Kubernetes Operator 及 `*.scclabs.dev` CRD 属于**内部算力执行引擎**，**不向外部业务系统或用户暴露底层 `kube-apiserver` 或分发 kubeconfig**；
> - 完整的 API 网关生产配置与第三方对接指南，请参阅 [部署指南（一）：单集群一体化部署与第三方标准对接指南](./standalone-and-demo.md) 与 [全功能 REST API 参考规范](./api-integration-reference.md)。

## 1. 算力集群前置环境要求

### 1.1 必选驱动与存储网络组件

| 组件类别 | 版本与配置要求 | 基础设施职责说明 |
| :--- | :--- | :--- |
| **Kubernetes & Helm** | K8s `v1.28+`（推荐 `v1.31 ~ v1.34`）或轻量单机 K3s；Helm `v3.12+` | 支撑 CRD CEL 校验规则与 `charts/kp-cluster` 安装 |
| **容器网络 (CNI)** | 推荐 [Cilium](https://docs.cilium.io/en/stable/)（或兼容 `NetworkPolicy` 的 CNI） | 执行工作空间东西向隔离，可选启用 [Cilium BGP](https://docs.cilium.io/en/stable/network/bgp-control-plane/bgp-control-plane/) 暴露 SSH 网关 |
| **加速器插件** | GPU Device Plugin / GPU Operator 及可选 RDMA 插件 | 向节点注册 `nvidia.com/gpu` 与 `rdma/hca`；共享切分池可选配 HAMi 显存隔离插件 |
| **持久化存储 CSI** | RWO 块存储 CSI + RWX 并行存储 CSI + 可选 [JuiceFS CSI](https://juicefs.com/docs/csi/introduction/) | 分别承载系统盘/`CloudDisk`、`SharedVolume` 并行卷与对象存储本地缓存挂载 |
| **容器镜像仓库** | [Harbor](https://goharbor.io/)（`v2.8+`）或标准 OCI Registry | 托管公共基础镜像与构建产物 |

### 1.2 统一单调度器混部方案与按需增强组件（`RESTMapper` 自动探测）

为避免**开发机（`DevBox`）、在线推理（`InferService`）与分布式训练（`TrainJob`）**在同一 GPU 池混部时出现双调度器脑裂与节点碎片打散，KubePort 统一采用 **`kube-scheduler` 单调度器 + [Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/)** 架构（**不再依赖 Volcano**）：

- **[Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/)（推荐生产必装）**：
  - `Queue` 自动映射为 `ClusterQueue` / `LocalQueue`（配合 `Workspace.spec.cohort` 实现跨空间空闲借用与抢占）；
  - `DevBox`、`InferService`（含 `LeaderWorkerSet`）与 `TrainJob` 均可通过 `spec.queue` 与 `spec.priority` 统一纳入 Kueue 配额记账与三级优先级抢占（推荐 **`infer > devbox > train`**）；
  - 多节点 `TrainJob` 自动注入 `kueue.x-k8s.io/pod-group-name` 与 `kueue.x-k8s.io/pod-group-total-count`，配合 Kueue `waitForPodsReady` 与 **TAS（Topology-Aware Scheduling）** 实现全有或全无（All-or-Nothing）成组准入；
  - 建议在 `kube-scheduler` 中开启 `MostAllocated` 装箱打分（避免 1~2 卡开发机打碎 8 卡整机），并按需配 `scheduler-plugins/Coscheduling` 过渡（待 Kubernetes 原生 Gang Scheduling KEP-4671 / `scheduling.k8s.io` `Workload`+`PodGroup` 从 v1.35/v1.36 Alpha 演进至 Beta/GA 后可无缝切换至原生绑定）。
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

完成安装后，即可直接通过本集群的 API 网关（`kpctl` / Web 控制台 / REST API）初始化 `ResourcePool`、`InstanceType`、`Workspace` 与 `Queue` 并对外提供算力服务。

## 3. 集群运行边界与运维铁律

- **统一鉴权与 RBAC 模拟**：外部业务系统、脚本与研发成员统一通过 `kp-apiserver` REST API 提交资源，由 API Server 完成认证与 per-caller RBAC 模拟（`Impersonate-User`/`Impersonate-Group`），集群 `ValidatingAdmissionWebhook` 与 CEL 兜底校验命名空间、资源池与配额红线；
- **严禁分发集群 kubeconfig**：任何场景下都不应向外部业务方或研发用户分发算力集群 kubeconfig。
