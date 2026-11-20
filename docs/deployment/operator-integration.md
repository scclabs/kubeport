# 部署指南（一）：核心 Kubernetes Operator 独立部署与外部团队集成

本指南面向**将 KubePort 的开发机、训练任务、推理服务及配套底座能力集成至自有业务平台或调度系统的研发与基础设施团队**。

KubePort 的核心交付物是完全自治的 Kubernetes Operator 套件（`charts/kp-cluster`）。您可以**仅在算力集群部署 Operator 而不安装中心 `kp-hub`**，直接通过标准 Kubernetes API 或零控制器依赖的 `apis` Go 子模块驱动全套算力编排；所有商业策略（配额发放、定价计费、审批工作流）完全由您的上层系统自主掌控。若您需要包含 Web 控制台、多集群聚合网关与 `kpctl` 客户端的独立全栈部署或演示环境，请参阅 [部署指南（二）：全栈独立部署与演示环境搭建](./standalone-and-demo.md)。

## 1. 算力集群前置环境要求

### 1.1 基础软件与核心驱动

| 组件类别 | 版本与配置要求 | 基础设施职责说明 |
| :--- | :--- | :--- |
| **Kubernetes** | `v1.28+`（推荐 `v1.31 ~ v1.34`） | 集群声明式控制面，支持 CRD CEL 静态校验 |
| **Helm** | `v3.12+` | 部署与升级 `charts/kp-cluster` |
| **容器网络 (CNI)** | 推荐 [Cilium](https://docs.cilium.io/en/stable/)（或任意兼容 `NetworkPolicy` 的 CNI） | 执行租户命名空间东西向网络隔离，可选启用 [Cilium BGP](https://docs.cilium.io/en/stable/network/bgp-control-plane/bgp-control-plane/) 暴露四层 SSH 网关 VIP |
| **加速器设备插件** | GPU Device Plugin / GPU Operator 及可选 RDMA Device Plugin | 向节点注册 `nvidia.com/gpu` 与 `rdma/hca` 资源；共享切分池可选配 [HAMi](https://project-hami.io/docs/faq) |
| **持久化存储 CSI** | RWO 块存储 CSI + RWX 并行文件系统 CSI（Lustre / GPFS） | 分别承载开发机系统盘/`CloudDisk` 与跨阶段零拷贝共享卷 `SharedVolume`；对象存储缓存挂载推荐安装 [JuiceFS CSI Driver](https://juicefs.com/docs/csi/introduction/) |
| **容器镜像仓库** | [Harbor](https://goharbor.io/)（`v2.8+`）或标准 OCI Registry | 托管公共基础镜像与租户构建产物 |

### 1.2 按需渐进启用的上游云原生组件（零强依赖自动探测）

KubePort 控制器通过 `RESTMapper` 动态感知集群已安装的扩展 API，**未安装下列可选组件时 Operator 自动平滑降级运行**：

- **[Volcano Scheduler](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/)**：安装后，多节点 `TrainJob` 自动派生 `PodGroup` 启用原子成组调度（Gang Scheduling）防止互锁；
- **[Kueue](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/)**：安装后，`Queue` CR 自动投影为 `ClusterQueue` 与 `LocalQueue`，启用工作守恒空闲借用与优先级抢占；
- **[LeaderWorkerSet (LWS)](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/)**：安装后，`InferService` 在配置 `spec.distributed` 时自动启用跨节点显存分片分布式推理；
- **[gVisor](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/) / [Kata Containers](https://katacontainers.io/)**：仅当启用实验性安全沙箱模块（`modules.sandbox=true`）时在沙箱节点池配置对应 `RuntimeClass`。

## 2. 安装核心 Operator 套件（`charts/kp-cluster`）

在被外部平台集成的场景下，设置 `agent.enabled=false` 即可禁用向 `kp-hub` 的反向隧道连接，使集群完全由本地 Kubernetes API 驱动。

### 2.1 生产推荐拓扑：底座与负载双进程拆分模式（`split`）

默认 `deploymentMode=split` 部署两个独立 Leader-Elected 控制器进程，隔离基础环境调谐与高频工作负载调谐：
- `{release}-kp-core`：承载 `workspace`、`storage`、`catalog`、`image`、`metering`、`gateway`；
- `{release}-kp-workload`：承载 `devbox`、`train`、`infer`（及按需开启的实验性 `rl`、`sandbox`）。

创建生产配置文件 `values-operator-prod.yaml`：

```yaml
deploymentMode: split

image:
  registry: ghcr.io/scclabs/kubeport
  pullPolicy: IfNotPresent

# 纯 Operator 被集成模式：关闭 Hub 隧道 Agent
agent:
  enabled: false

# 启用主力核心模块，默认关闭实验性模块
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
  resources:
    requests:
      cpu: 200m
      memory: 256Mi
    limits:
      cpu: "1"
      memory: 1Gi

fileagent:
  enabled: false
```

执行 Helm 安装：

```console
$ helm upgrade --install kubeport ./charts/kp-cluster \
    --namespace kubeport-system --create-namespace \
    -f values-operator-prod.yaml --wait
```

### 2.2 轻量/边缘集群拓扑：单进程全合一模式（`allInOne`）

在测试环境或控制面资源受限集群中，可将全部启用模块收敛进单一进程 `kp-all-in-one`：

```console
$ helm upgrade --install kubeport ./charts/kp-cluster \
    --namespace kubeport-system --create-namespace \
    --set deploymentMode=allInOne \
    --set agent.enabled=false \
    --set modules.rl=false \
    --set modules.sandbox=false --wait
```

### 2.3 初始化集群物理供给原语

控制器就绪后，按集群真实硬件拓扑声明集群级底座对象：
1. 为节点标记物理分区标签（如 `pool.scclabs.dev/name=h800-rdma`、`pool.scclabs.dev/name=cpu-aux`）；
2. 创建 `InstanceType` 定义离散硬件规格向量（如 `cpu-0gpu-8c32g`、`gpu-h800-1x`、`gpu-h800-8x`）；
3. 创建 `ResourcePool` 关联节点选择器、污点与 RDMA 属性；
4. 创建 `ImageRegistry`、`ClusterImage` 与关联并行文件系统的 `SharedVolume`。

## 3. 外部团队代码级对接规范

### 3.1 引入零控制器依赖的 `apis` Go 子模块

仓库下的 `apis/` 为独立 Go 子模块（`github.com/scclabs/kubeport/apis`，仅依赖 `k8s.io/apimachinery`），外部 Go 服务可直接导入全部强类型 Schema 与确定性命名函数，不会污染宿主项目的 `client-go` 版本树：

```go
package integration

import (
	"context"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	devboxv1alpha1 "github.com/scclabs/kubeport/apis/devbox/v1alpha1"
	kpscheme "github.com/scclabs/kubeport/apis/scheme"
	"github.com/scclabs/kubeport/apis/wellknown"
)

func NewScheme() *runtime.Scheme {
	return kpscheme.Scheme()
}

func CreateTenantDevBox(ctx context.Context, k8sClient client.Client) error {
	box := &devboxv1alpha1.DevBox{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "alice-pytorch",
			Namespace: wellknown.WorkspaceNamespace("team-nlp"),
		},
		Spec: devboxv1alpha1.DevBoxSpec{
			Workspace:           "team-nlp",
			ResourcePool:        "h800-rdma",
			InstanceType:        "gpu-h800-1x",
			Image:               "harbor.kubeport.internal/public/pytorch:2.5-cuda12.4",
			SystemDiskGiB:       100,
			IdleShutdownMinutes: 60,
		},
	}
	return k8sClient.Create(ctx, box)
}
```

### 3.2 状态机观测与外部账务系统对接约定

1. **租户生命周期顺序**：创建集群级 `Workspace` 对象后观测 `status.phase == "Running"`（确保命名空间、RBAC、网络隔离与公钥 Secret 已物化），随后在同名命名空间管理工作负载。
2. **消费客观物理计量流水**：外部计费或内部成本分摊系统可直接 Watch 或分页拉取 `metering.scclabs.dev/v1alpha1` 下的已封存 `UsageRecord`（即 `spec.windowEnd` 已到达整点边界的不可变记录），读取精确物理消耗量 `spec.quantity` 在外部套用自有商业定价与额度抵扣规则。
3. **透传终端用户身份**：建议外部网关采用 Kubernetes User Impersonation 请求头转发用户操作，直接复用 `WorkspaceReconciler` 维护的集群原生四级 RBAC 隔离边界。
