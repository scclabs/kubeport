# 部署指南（一）：核心 Kubernetes Operator 独立部署与外部团队集成

本指南面向**需要将 KubePort 的开发机、训练任务、推理服务及配套资源管理能力集成至自有平台或业务系统的基础设施与研发团队**。

KubePort 的核心交付物是完全自治的 Kubernetes Operator 套件（`charts/kp-cluster`）。您可以**仅在算力集群部署 Operator 而不安装 `kp-hub`**，直接通过原生 Kubernetes API 或轻量 `apis` Go SDK 驱动全生命周期算力编排。若您需要包含 Web 控制台、多集群聚合网关与 `kpctl` 客户端的完整独立部署或演示环境，请参阅 [部署指南（二）：全栈独立部署与演示环境搭建](./standalone-and-demo.md)。

## 1. 算力集群前置环境要求

### 1.1 基础软件版本与必选组件

| 组件类别 | 版本与配置要求 | 用途说明 |
| :--- | :--- | :--- |
| **Kubernetes** | `v1.28+`（推荐 `v1.31 ~ v1.34`） | 集群基础编排引擎，需支持 CRD CEL 校验规则 |
| **Helm** | `v3.12+` | 支持从 [Helm OCI Registry](https://helm.sh/docs/topics/registries/) 或本地源码目录安装 `kp-cluster` Chart |
| **容器网络 (CNI)** | 推荐 [Cilium](https://docs.cilium.io/en/stable/)（或任意支持 `NetworkPolicy` 的 CNI） | 执行租户命名空间东西向网络隔离，可选启用 [Cilium BGP](https://docs.cilium.io/en/stable/network/bgp-control-plane/bgp-control-plane/) 暴露 SSH 网关 |
| **加速器插件** | [NVIDIA GPU Operator](https://docs.nvidia.com/datacenter/cloud-native/gpu-operator/latest/getting-started.html)（或异构加速卡 Device Plugin） | 向节点注册 `nvidia.com/gpu` 及可选 RDMA `rdma/hca` 资源；共享开发机池可选安装 [HAMi](https://project-hami.io/docs/faq) |
| **持久化存储 CSI** | 块存储 CSI + 并行文件系统 CSI（如 [Lustre CSI](https://docs.cloud.google.com/kubernetes-engine/docs/reference/lustre-csi-driver/lustre-csi-driver-reference) / [IBM Storage Scale CSI](https://www.ibm.com/docs/en/spectrum-scale-csi)） | 分别支撑开发机系统盘/`CloudDisk`（RWO）与跨负载互通的 `SharedVolume`（RWX）；对象存储挂载推荐安装 [JuiceFS CSI Driver](https://juicefs.com/docs/csi/introduction/) |
| **镜像仓库** | [Harbor v2.8+](https://goharbor.io/) 或标准 OCI Registry | 托管平台公共镜像与租户私有构建镜像 |

### 1.2 按需可选装的上游云原生调度组件（渐进增强）

KubePort 所有控制器均内置 `RESTMapper` 动态探测机制，**未安装以下可选组件时 Operator 仍可正常启动并自动优雅降级**：

- **[Volcano Scheduler](https://volcano.sh/docs/ecosystem/kubeflowonvolcano/)**：安装后，`TrainJob`（`workers > 1`）自动创建 `PodGroup` 启用多机成组调度（Gang Scheduling）；
- **[Kueue (`v0.8+`)](https://kueue.sigs.k8s.io/docs/tasks/manage/enforce_job_management/opt_in_namespace_management/)**：安装后，`Queue` CR 自动映射为 `ClusterQueue` 与 `LocalQueue` 实现跨池额度借用与高低优抢占；
- **[LeaderWorkerSet (LWS)](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/)**：安装后，`InferService` 在配置 `spec.distributed` 时自动启用跨多机 TP/PP 大模型分片推理；
- **[gVisor](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/) / [Kata Containers](https://katacontainers.io/)**：仅当启用实验性安全沙箱模块（`modules.sandbox=true`）时需要在沙箱节点池配置对应 `RuntimeClass`。

## 2. 安装核心 Operator 套件（`charts/kp-cluster`）

纯 Operator 被集成场景下，显式设置 `agent.enabled=false` 即可关闭向 `kp-hub` 的反向拨号代理，使算力集群处于完全独立自治模式。

### 2.1 生产推荐部署：控制面与负载面双进程拆分模式（`split`）

默认 `deploymentMode=split` 会部署两个独立的高可用控制器 Deployment（各自通过 Leader Election 选主）：
- `{release}-kp-core`：运行 `workspace`、`storage`、`catalog`、`image`、`metering`、`gateway` 六个底座控制器；
- `{release}-kp-workload`：运行 `devbox`、`train`、`infer`（及按需开启的实验性 `rl`、`sandbox`）负载控制器。

准备生产配置文件 `values-operator-prod.yaml`：

```yaml
deploymentMode: split

image:
  registry: ghcr.io/scclabs/kubeport
  pullPolicy: IfNotPresent

# 纯 Operator 独立被集成模式：不连接 kp-hub
agent:
  enabled: false

# 按团队实际需求裁剪模块：核心目标开启，实验性模块可按需关闭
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

使用 Helm 在算力集群的 `kubeport-system` 命名空间安装 `charts/kp-cluster`：

```console
$ helm upgrade --install kubeport ./charts/kp-cluster \
    --namespace kubeport-system --create-namespace \
    -f values-operator-prod.yaml --wait
```

（若直接从制品库拉取，可将 Chart 路径替换为公开制品地址 `oci://ghcr.io/scclabs/charts/kp-cluster`。）

### 2.2 边缘/轻量集群部署：单进程全合一模式（`allInOne`）

在测试集群或资源受限的边缘推理节点池，可将所有控制器合并进单一进程 `kp-all-in-one` 以降低控制面常驻内存开销：

```console
$ helm upgrade --install kubeport ./charts/kp-cluster \
    --namespace kubeport-system --create-namespace \
    --set deploymentMode=allInOne \
    --set agent.enabled=false \
    --set modules.rl=false \
    --set modules.sandbox=false --wait
```

### 2.3 验证安装与底座资源初始化

安装完成后，验证控制器与 CRD 就绪情况：

1. 检查 `kubeport-system` 命名空间下的控制器 Deployment 均处于 `Available` 状态；
2. 通过 `kubectl api-resources` 检查 `*.scclabs.dev` 各 API 组（`workspace`、`devbox`、`train`、`infer`、`storage`、`image`、`catalog`、`gateway`、`metering`）均已注册；
3. 按集群物理硬件规划，创建以下集群级基础设施 CR 完成初始化：
   - 为物理节点添加资源池标签（例如 `pool.scclabs.dev/name=h800-prod`）；
   - 创建 `InstanceType`（定义 `0` 卡无卡、`1` 卡、`4` 卡、`8` 卡 RDMA 等算力规格）；
   - 创建 `ResourcePool`（关联节点选择器与计费模式）；
   - 创建 `ImageRegistry` 与预置 `ClusterImage`；
   - 创建 `SharedVolume`（关联集群并行文件系统的 `StorageClass` 与 `subPathTemplate: "/tenants/{workspace}"`）。

## 3. 外部团队如何对接集成 KubePort Operator？

### 3.1 Go 平台直接引入零依赖契约模块 `apis`

`apis/` 是独立拆分的纯类型 Go 子模块（`github.com/scclabs/kubeport/apis`，仅依赖 `k8s.io/apimachinery`），外部业务后端引入该包不会干扰自身的 `controller-runtime` 或 `client-go` 版本依赖：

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
			ResourcePool:        "h800-prod",
			InstanceType:        "gpu-h800-1x",
			Image:               "harbor.example.internal/library/pytorch:2.5-cuda12.4",
			SystemDiskGiB:       100,
			IdleShutdownMinutes: 60,
		},
	}
	return k8sClient.Create(ctx, box)
}
```

### 3.2 跨语言控制面对接规范

1. **开通租户先建 `Workspace`**：创建集群级 `Workspace` CR 后，等待 `status.phase == "Running"`（此时同名命名空间、RBAC 与 SSH 公钥 Secret 均已由控制器自动就绪），再向该命名空间提交 `DevBox`、`TrainJob` 或 `InferService`。
2. **基于 `status` 而非日志判断终态**：所有控制器均将生命周期状态与输出端点收敛于 `status.phase`、`status.conditions` 及专用字段（如 `InferService.status.url`、`ImageBuild.status.digest`）。
3. **复用集群原生 RBAC 隔离**：建议外部业务网关通过 [Kubernetes User Impersonation](https://kubernetes.io/docs/reference/access-authn-authz/authentication/) 将终端用户映射为对应的成员身份与 `kp:workspace:{workspace}` 用户组访问 APIServer，无需在网关侧重复实现资源级鉴权。
