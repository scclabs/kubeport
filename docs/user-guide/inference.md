# 用户使用指南（五）：推理服务部署、灰度升级与弹性扩缩容

本指南介绍如何通过 `InferService`（REST 集合 `inferservices`）将基座模型或训练产出的自定义 Checkpoint 部署为在线推理服务，涵盖单机多副本、跨节点显存分片分布式推理、零副本算力释放、Cron 定时缩零与基于 `HTTPGateway` / `GatewayRoute` 的七层暴露。

> **接口边界提示**：KubePort 统一通过集群内置的无状态 `kp-apiserver`（REST API、`kpctl` CLI 与 Web 控制台）对外提供对接，底层 Kubernetes Operator 与 CRD 不对外裸露。下文声明式配置示例均通过 `kpctl infer deploy -f` 或 `kp-apiserver` `/v1/workspaces/{ws}/inferservices` 接口提交，在线推理大流量则直连集群边缘推理网关。

## 1. 部署单机 GPU 或纯 CPU 推理服务

指定推理运行时镜像（如 vLLM、SGLang、Triton），直接绑定 `ModelVersion` 快照或只读挂载 `SharedVolume` 中的权重目录即可上线：

```yaml
apiVersion: infer.scclabs.dev/v1alpha1
kind: InferService
metadata:
  name: qwen25-coder-32b
  namespace: team-nlp
spec:
  workspace: team-nlp
  displayName: "Qwen2.5-Coder-32B 在线推理服务"
  image: harbor.kubeport.internal/public/vllm-openai:v0.7.2
  modelVersion: qwen25-coder-32b-fp8-v1
  resourcePool: h800-rdma
  instanceType: gpu-h800-2x
  replicas: 2
  port: 8000
  servePath: /health
  args:
    - "--max-model-len=32768"
    - "--tensor-parallel-size=2"
```

> **纯 CPU 推理服务**：对于轻量级重排序（Reranker）、API 路由编排或 ONNX CPU 模型，只需将 `instanceType` 指向 `gpu: 0` 的纯 CPU 规格即可运行在 CPU 池中。

通过 `kpctl` 部署并查看生成的访问端点与实时日志：

```console
$ kpctl --workspace team-nlp infer deploy -f inferservice.yaml --wait
$ kpctl --workspace team-nlp infer list
$ kpctl --workspace team-nlp infer logs qwen25-coder-32b
```

## 2. 部署跨节点显存分片超大模型推理服务

当模型参数与上下文 KV-Cache 超出单台 8 卡机器显存物理上限（如 671B 满血 MoE 模型）时，声明 `spec.distributed` 字段（集群安装 [LeaderWorkerSet](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) 后自动将每个逻辑服务副本编排为 `1 Leader + N Workers` 原子协同单元，并支持开启 RDMA 加速跨机张量/专家并行通信）：

```yaml
apiVersion: infer.scclabs.dev/v1alpha1
kind: InferService
metadata:
  name: deepseek-r1-671b
  namespace: team-nlp
spec:
  workspace: team-nlp
  displayName: "DeepSeek-R1 双机 16 卡分布式推理"
  image: harbor.kubeport.internal/public/sglang:v0.4.3-cuda12.4
  resourcePool: h800-rdma
  instanceType: gpu-h800-8x
  replicas: 2
  port: 8000
  servePath: /health
  distributed:
    workers: 1                  # 单逻辑副本由 1 台 Leader + 1 台 Worker (共 16 卡) 组成
    parallelism: tensor
    tensorParallelSize: 16
    rdma: true
  volumes:
    - kind: modelVersion        # 支持 modelVersion | sharedVolume | cloudDisk | pvc | objectMount
      name: deepseek-r1-weights
      readOnly: true
```

## 3. 三种容量伸缩与空闲显存回收机制

### 3.1 手动副本调节（支持缩容至 `0` 归还全部加速卡）

底层控制器严格从高序号向低序号回收副本，确保健康低序号实例上的活跃流式请求不被中断：

```console
# 高峰期水平扩容至 4 副本
$ kpctl --workspace team-nlp infer scale qwen25-coder-32b --replicas 4

# 暂停对外服务时缩容至 0，立即释放全部 GPU 槽位归还资源池（保留服务定义与路由配置）
$ kpctl --workspace team-nlp infer scale qwen25-coder-32b --replicas 0
```

### 3.2 按时间窗定时伸缩（`spec.schedule`，控制器内置支持）

针对存在明显昼夜潮汐特征的内部辅助研发或离线批量评测服务，可配置 Cron 规则（标准 5 段表达式）在非工作时段自动缩容至 `0` 释放物理算力，并在高峰前自动预热拉起：

```yaml
spec:
  replicas: 2
  schedule:
    timezone: Asia/Shanghai
    scaleUpCron: "30 8 * * 1-5"     # 工作日 08:30 自动拉起恢复至 2 副本
    scaleDownCron: "0 21 * * 1-5"   # 工作日 21:00 自动缩容至 0 归还 GPU
```

### 3.3 自动扩缩容与 llm-d / Canary / 实例运维（KEDA、HPA、GAIE、Exec/Isolate/Recreate）

`InferService.spec.autoscaling` 自动编排 KEDA `ScaledObject`（支持 `queue-depth`、`gpu-cache`、`qps`、`custom` 及内置 KEDA Cron 协同）并在仅需 `cpu`/`memory` 且未安装 KEDA 时自动回退原生 `HorizontalPodAutoscaler`：

```yaml
spec:
  allowPreemptible: false
  llmRouting:
    enabled: true
    prefixCacheAware: true
    kvCacheAware: true
  autoscaling:
    minReplicas: 1
    maxReplicas: 8
    backend: auto
    metric: queue-depth
    target: "16"
```

## 4. 版本灰度/分批发布（`Rollout`）、实例运维与七层网关暴露（`GatewayRoute`）

1. **灰度升级、ManualBatch 与秒级回滚**：支持 `RollingUpdate`、双 Service 权重切分 `Canary`（配合 `GatewayRoute` 自动流量切分）及自动暂停 `ManualBatch`：

```console
$ kpctl --workspace team-nlp infer rollout qwen25-coder-32b \
    --image harbor.kubeport.internal/public/vllm-openai:v0.7.3 \
    --strategy Canary --canary-percent 20
$ kpctl --workspace team-nlp infer promote qwen25-coder-32b
$ kpctl --workspace team-nlp infer rollback qwen25-coder-32b
```

2. **单实例排查、隔离摘流与重建**：

```console
$ kpctl --workspace team-nlp infer instances qwen25-coder-32b
$ kpctl --workspace team-nlp infer logs qwen25-coder-32b --canary --tail 100
$ kpctl --workspace team-nlp infer exec qwen25-coder-32b --replica 0 -- nvidia-smi
$ kpctl --workspace team-nlp infer isolate qwen25-coder-32b --pod qwen25-coder-32b-0
$ kpctl --workspace team-nlp infer unisolate qwen25-coder-32b --pod qwen25-coder-32b-0
$ kpctl --workspace team-nlp infer recreate qwen25-coder-32b --pod qwen25-coder-32b-0
```

2. **通过 `GatewayRoute` 对外暴露推理端点**：配合管理员预设的共享或专属 `HTTPGateway`，创建 `GatewayRoute` 即可通过 Kubernetes Gateway API 暴露 HTTPS 入口并按需启用 `/v1/auth/verify` 工作空间成员态鉴权或源网段 CIDR 白名单：

```yaml
apiVersion: gateway.scclabs.dev/v1alpha1
kind: GatewayRoute
metadata:
  name: qwen-api-route
  namespace: team-nlp
spec:
  workspace: team-nlp
  targetKind: infer
  targetName: qwen25-coder-32b
  targetPort: 8000
  host: qwen.apps.cluster.example.com
  tlsEnabled: true
  authMode: workspace-member
```
