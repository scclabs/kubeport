# 部署指南（二）：算力子集群（Spoke）Operator 环境准备与部署指南（内部执行面）

本指南面向负责建设与纳管算力子集群（标准 K8s GPU 集群、边缘单机 K3s 或 BYOC 集群）的平台基础设施与运维团队，用于准备底层算力集群依赖组件、部署 `charts/kp-cluster` 执行面 Operator，并将其安全接入中心控制面 `kp-hub`。

> **对外接口边界铁律（必读）**：
> - KubePort **仅通过 `kp-hub` 对外提供 API 对接**（Google AIP `/v1` REST API、`kpctl` CLI / MCP 与内嵌 Web 控制台）；
> - 算力子集群内的 Kubernetes Operator（`charts/kp-cluster`）及 `*.scclabs.dev` CRD 属于**内部算力执行引擎**，由 `kp-hub` 水平触发声明式调谐引擎（Sync Engine）通过 Server-Side Apply 统一驱动，**不对外提供对接，也严禁向外部业务系统、租户或第三方分销平台暴露子集群 `kube-apiserver`**。
> - 平台全栈控制面部署与第三方标准 API 接入，请参阅 [部署指南（一）：`kp-hub` 统一平台部署与第三方标准对接指南](./standalone-and-demo.md) 与 [第三方接口对接总览](./api-integration-reference.md)。

## 1. 算力集群前置环境要求

### 1.1 必选驱动与存储网络组件

| 组件类别 | 版本与配置要求 | 基础设施职责说明 |
| :--- | :--- | :--- |
| **Kubernetes & Helm** | K8s `v1.28+`（推荐 `v1.31 ~ v1.34`）或轻量单机 K3s；Helm `v3.12+` | 支撑 CRD CEL 校验规则与 `charts/kp-cluster` 安装 |
| **容器网络 (CNI)** | 推荐 [Cilium](https://docs.cilium.io/en/stable/)（或兼容 `NetworkPolicy` 的 CNI） | 执行租户命名空间东西向隔离，可选启用 [Cilium BGP](https://docs.cilium.io/en/stable/network/bgp-control-plane/bgp-control-plane/) 暴露 SSH 网关 |
| **加速器插件** | GPU Device Plugin / GPU Operator 及可选 RDMA 插件 | 向节点注册 `nvidia.com/gpu` 与 `rdma/hca`；共享切分池可选配 HAMi 显存隔离插件 |
| **持久化存储 CSI** | RWO 块存储 CSI + RWX 并行存储 CSI + 可选 [JuiceFS CSI](https://juicefs.com/docs/csi/introduction/) | 分别承载系统盘/`CloudDisk`、`SharedVolume` 并行卷与对象存储本地缓存挂载 |
| **容器镜像仓库** | [Harbor](https://goharbor.io/)（`v2.8+`）或标准 OCI Registry | 托管公共基础镜像与租户构建产物 |

### 1.2 按需渐进增强的上游调度组件（`RESTMapper` 自动探测）

未安装以下组件时，子集群 Operator 自动降级为基础原生模式运行：
- **[Volcano Scheduler](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/)**：多节点 `TrainJob` 自动创建 `PodGroup` 启用原子成组调度；
- **[Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/)**：`Queue` 自动映射为 `ClusterQueue` / `LocalQueue` 实现空闲借用与抢占；
- **[LeaderWorkerSet (LWS)](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/)**：`InferService` 自动启用跨节点显存分片分布式推理；
- **[gVisor](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/) / [Kata Containers](https://katacontainers.io/)**：启用实验性 `sandbox` 模块时提供内核/虚拟化强隔离。

## 2. 安装算力子集群执行面（`charts/kp-cluster`）并接入 `kp-hub`

在完成前置组件与边缘监控采集栈（[DCGM Exporter](https://docs.nvidia.com/datacenter/cloud-native/gpu-telemetry/latest/dcgm-exporter.html) + [VictoriaMetrics](https://docs.victoriametrics.com/victoriametrics/cluster-victoriametrics/) + [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/)）就绪后，通过 `charts/kp-cluster` 安装算力子集群执行面，并根据机房网络形态选择 `DIRECT`（专线直连）或 `TUNNEL`（零入站端口 mTLS 反向隧道）模式接入 `kp-hub`：

```yaml
# values-spoke-cluster.yaml
deploymentMode: split   # 单机 K3s 边缘节点或轻量测试集群可设为 allInOne

image:
  registry: ghcr.io/scclabs/kubeport
  pullPolicy: IfNotPresent

# 边缘数据面（SSH / 推理网关 / kp-o11y-gateway）离线验签 15min Ed25519 STS JWT
edgeAuth:
  jwksUrl: "https://hub.kubeport.internal:7443/v1/.well-known/jwks.json"
  jwksRefreshInterval: "5m"

# 私有内网 / 单机 K3s / BYOC 集群开启 mTLS 反向隧道（专线直连集群可设为 false 并在 Hub 登记最小权限 kubeconfig）
agent:
  enabled: true
  hubTunnelEndpoint: "hub.kubeport.internal:9443"
  clusterName: "cn-north-az1"
  bootstrapTokenSecret: "kp-cluster-bootstrap"

modules:
  workspace: true
  storage: true
  catalog: true
  image: true
  metering: true
  gateway: true
  observability: true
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
    -f values-spoke-cluster.yaml --wait
```

完成安装后，通过中心 `kp-hub` 注册算力集群（`POST /v1/clusters`）并配置 `Queue` / `ResourcePool` 映射，即可对上层业务统一提供算力供给。

## 3. 子集群内部运行边界与运维铁律

### 3.1 禁止绕过 `kp-hub` 直写子集群 CRD（防 SSOT 脑裂铁律）

- **唯一事实源（SSOT）**：全平台租户、配额、`Workspace`、`Queue`、工作负载意图与秒级计量账本统一以中心 PostgreSQL 为唯一事实源，`kp-hub` Sync Engine 负责以 Server-Side Apply（`fieldManager: kubeport-hub`）将意图同步至子集群。
- **严禁外部直写**：任何外部业务系统、脚本或租户均不得直接连接子集群 `kube-apiserver` 或通过 `kubectl apply` 创建、修改、删除 `*.scclabs.dev` CRD——绕过 `kp-hub` 写入的资源不受中心队列配额事务锁约束，且无法被准确归档与秒级计量，会直接导致配额死账与算力漏计费。
- **最小权限控制面凭证**：`kp-hub` 仅持有针对该子集群专用 ServiceAccount 的最小权限凭证（或经由 `:9443` mTLS 反向隧道连接），严禁在任何场景下向外部调用方分发子集群 kubeconfig。

### 3.2 边缘数据面离线验签与内部物理计量 Outbox 保障

1. **边缘数据面直连（零中心库依赖）**：子集群内 Edge SSH Gateway（`sshpiperd`）、Gateway API / Envoy 推理网关与 `kp-o11y-gateway` 均通过定期缓存 `kp-hub` 暴露的 `GET /v1/.well-known/jwks.json` 在本地完成 15 分钟 Ed25519 STS JWT 离线验签。高频日志、GPU 指标与推理/SSH 大带宽流量直连边缘网关，彻底隔离对 `kube-apiserver` 的查询压力。
2. **内部物理计量 Outbox 与 `etcd` 低水位保护**：子集群 `modules/metering` 维护的 72h 不可变 `UsageRecord` CR 仅作为内部物理 Pod 级反熵核验与断网防丢缓冲（不对外提供消费接口），配合 `kp-hub` 5 分钟反熵巡检与终态批处理任务 5 分钟延迟 `GC_CLEANUP` 卸载机制，确保子集群 `etcd` 长期恒定维持低水位。
