# 部署指南（二）：单集群基础设施环境准备与 `charts/kp-cluster` 算力底座部署指南

本指南面向负责建设与运维 AI 算力集群（标准 K8s GPU 集群或边缘单机 K3s）的平台基础设施与运维团队，用于准备底层驱动、存储 CSI、调度组件，并部署完整的 **`charts/kp-cluster` 单集群算力底座**（同时说明如何按需开启 `agent` 接入多集群联邦扩展）。

> **对外接口边界铁律（必读）**：
> - KubePort **统一通过 REST API 网关（`kp-hub`）对外提供对接**（Google AIP `/v1` & `/api/v1` REST API、`kpctl` CLI / MCP 与内嵌 Web 控制台）——在单集群模式下由 `charts/kp-cluster` 内置 `api.enabled=true` 直接提供，在多集群扩展模式下由联邦 `charts/kp-hub` 提供；
> - 集群内的 Kubernetes Operator 及 `*.scclabs.dev` CRD 属于**内部算力执行引擎**，**不向外部业务系统、租户或第三方平台暴露底层 `kube-apiserver` 或分发 kubeconfig**；
> - 完整的单集群 API 网关生产配置、第三方对接与多集群联邦部署，请参阅 [部署指南（一）：单集群一体化部署与第三方标准对接指南](./standalone-and-demo.md) 与 [全功能 REST API 参考规范](./api-integration-reference.md)。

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

未安装以下组件时，集群 Operator 自动降级为基础原生模式运行：
- **[Volcano Scheduler](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/)**：多节点 `TrainJob` 自动创建 `PodGroup` 启用原子成组调度；
- **[Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/)**：`Queue` 自动映射为 `ClusterQueue` / `LocalQueue` 实现空闲借用与抢占；
- **[LeaderWorkerSet (LWS)](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/)**：`InferService` 自动启用跨节点显存分片分布式推理；
- **[gVisor](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/) / [Kata Containers](https://katacontainers.io/)**：启用实验性 `sandbox` 模块时提供内核/虚拟化强隔离。

## 2. 安装 `charts/kp-cluster` 算力底座

### 2.1 默认首选：单集群独立完整部署（`api.enabled=true`、`agent.enabled=false`）

在完成前置组件与集群边缘监控采集栈（[DCGM Exporter](https://docs.nvidia.com/datacenter/cloud-native/gpu-telemetry/latest/dcgm-exporter.html) + [VictoriaMetrics](https://docs.victoriametrics.com/victoriametrics/cluster-victoriametrics/) + [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/)）就绪后，直接以单集群无状态一体化模式安装 `charts/kp-cluster`（零外部数据库、零反向隧道）：

```yaml
# values-single-cluster.yaml
deploymentMode: split   # 单机 K3s 边缘节点或轻量测试集群可设为 allInOne

image:
  registry: ghcr.io/scclabs/kubeport
  pullPolicy: IfNotPresent

# 开启集群内置无状态 REST API 网关与 Web 控制台（kp-hub --mode=standalone）
api:
  enabled: true
  replicas: 2
  clusterName: "cn-north-az1"
  displayName: "CN North AZ1"
  keysSecret: "kp-api-keys"
  sts:
    signingKeySecret: "kp-sts-ed25519"
  ingress:
    enabled: true
    className: nginx
    host: kp.cn-north-az1.example.com
    tls:
      enabled: true
      secretName: kp-api-tls

# 单集群独立运行关闭联邦隧道代理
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
    -f values-single-cluster.yaml --wait
```

完成安装后，即可直接通过本集群的 API 网关（`kpctl` / Web 控制台 / REST API）初始化 `ResourcePool`、`InstanceType`、`Workspace` 与 `Queue` 并对外提供算力服务。

### 2.2 可选扩展：作为算力子集群接入多集群联邦（`agent.enabled=true`）

若未来需要将本集群纳入中心 `charts/kp-hub`（`mode: fleet`）统一多集群管理，无需迁移任何已有工作负载，仅需更新 Helm 配置开启 `agent`（跨机房/单机 K3s/BYOC 推荐 mTLS 反向隧道，零入站端口；内网互通集群可使用 Hub 侧 `DIRECT` 模式）：

```yaml
# values-fleet-spoke-override.yaml
api:
  enabled: false   # 由中心联邦 kp-hub 统一对外暴露 API（也可按需保留本地只读/直连入口）

agent:
  enabled: true
  hubURL: "https://hub.kubeport.internal:9443"
  clusterName: "cn-north-az1"
  # 生产环境推荐使用离线签发或 cert-manager 管理的 mTLS 凭证 Secret（含 tls.crt/tls.key/ca.crt）；
  # 首次一次性接入也可临时使用 kpctl cluster join 生成的 bootstrapToken
  certSecret: "kp-agent-tls"
```

```console
$ helm upgrade kubeport ./charts/kp-cluster \
    --namespace kubeport-system \
    -f values-single-cluster.yaml -f values-fleet-spoke-override.yaml --wait
```

## 3. 集群运行边界与运维铁律

### 3.1 禁止向外部租户暴露 `kube-apiserver` 与绕过 API 网关直写 CRD

- **统一鉴权与 RBAC 模拟**：外部业务系统、脚本与租户统一通过 `kp-hub` REST API（单集群 `standalone` 或联邦 `fleet`）提交资源，由网关完成认证与 per-caller RBAC 模拟（`Impersonate-User`/`Impersonate-Group`），集群 `ValidatingAdmissionWebhook` 与 CEL 兜底校验命名空间、资源池与配额红线；
- **严禁分发集群 kubeconfig**：任何场景下都不应向外部租户分发算力集群 kubeconfig。若启用了多集群联邦扩展 + 中心 PostgreSQL，绕过 Hub 直接 `kubectl apply` 写入子集群 CRD 更会导致中心 PG 与子集群状态脑裂。

### 3.2 边缘数据面离线验签与本地物理计量 `etcd` 低水位保障

1. **边缘数据面直连（零 API 网关带宽瓶颈）**：集群内 Edge SSH Gateway（`sshpiperd`）、Gateway API / Envoy 推理网关与独立可观测网关通过定期缓存 `GET /.well-known/jwks.json`（兼容 `/v1/.well-known/jwks.json`）在本地完成 15 分钟 Ed25519 STS JWT 离线验签。高频日志、GPU 指标与推理/SSH 大带宽流量直连边缘网关，彻底隔离对 `kube-apiserver` 的查询压力。
2. **本地精确物理计量与 `etcd` 低水位保护**：集群 `modules/metering` 维护不可变 `UsageRecord` CR（配合 Pod Finalizer 删除前强制结清与精确有理数 `big.Rat` 核算），并通过 `GET /v1/metering` 与 `GET /v1/workspaces/{ws}/metering` 直接对外提供聚合查询；内置 GC Reconciler 自动清理超过默认 `72h` 保留期的 `Sealed` 记录，确保集群 `etcd` 长期维持低水位。
