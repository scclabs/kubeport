# 用户使用指南（五）：推理服务部署、灰度升级与弹性扩缩容

本指南对标 [算力牛 AIStudio 推理服务](https://docs.neogpu.com/ai-studio/inference/)，介绍如何将开源模型或训练产出的自定义权重部署为高可用在线推理服务（`InferService`），涵盖单机推理、跨节点超大模型分布式推理、金丝雀可控升级与低谷定时缩容至 `0` 卡。

## 1. 部署单机与无卡推理服务

选择预置或自定义的推理引擎镜像（如 [vLLM](https://docs.vllm.ai/)、SGLang、[NVIDIA Triton](https://docs.nvidia.com/deeplearning/triton-inference-server/user-guide/docs/index.html)），关联 `ModelVersion`（默认只读挂载至模型目录）或直接挂载共享存储卷即可一键上线：

```yaml
apiVersion: infer.scclabs.dev/v1alpha1
kind: InferService
metadata:
  name: qwen25-coder-32b
  namespace: team-nlp
spec:
  workspace: team-nlp
  displayName: "Qwen2.5-Coder-32B 代码补全服务"
  image: harbor.kubeport.internal/public/vllm-openai:v0.7.2
  modelVersion: qwen25-coder-32b-fp8-v1
  resourcePool: h800-prod
  instanceType: gpu-h800-2x
  replicas: 2
  port: 8000
  servePath: /health
  args:
    - "--max-model-len=32768"
    - "--tensor-parallel-size=2"
```

> **部署无卡推理服务**：对于轻量级 Embedding 重排序、API 编排路由层或 CPU ONNX 模型，只需将 `instanceType` 指定为 `gpu: 0` 的纯 CPU 规格即可零显卡消耗上线。

通过 `kpctl` 部署并查看生成的访问端点：

```console
$ kpctl --workspace team-nlp infer deploy -f inferservice.yaml --wait
$ kpctl --workspace team-nlp infer list
$ kpctl --workspace team-nlp infer logs qwen25-coder-32b
```

## 2. 部署跨节点分布式超大模型推理服务

当部署 DeepSeek-V3/R1（671B）等单台 8 卡机器显存无法容纳的超大模型时，启用 `spec.distributed` 字段（集群安装 [LeaderWorkerSet](https://lws.sigs.k8s.io/stable/docs/concepts/leaderworkerset/) 后自动将一个逻辑服务副本编排为 `1 Leader + N Workers` 跨机协同单元，并支持开启 RDMA 加速跨机通信）：

```yaml
apiVersion: infer.scclabs.dev/v1alpha1
kind: InferService
metadata:
  name: deepseek-r1-671b
  namespace: team-nlp
spec:
  workspace: team-nlp
  displayName: "DeepSeek-R1 满血双机 16 卡分布式推理"
  image: harbor.kubeport.internal/public/sglang:v0.4.3-cuda12.4
  resourcePool: h800-prod
  instanceType: gpu-h800-8x
  replicas: 2
  port: 8000
  servePath: /health
  distributed:
    workers: 1                  # 每个逻辑副本包含 1 台 Leader + 1 台 Worker = 共 2 台 8 卡节点
    parallelism: tensor
    tensorParallelSize: 16
    rdma: true
  volumes:
    - kind: publicData
      name: deepseek-r1-weights
      readOnly: true
```

## 3. 三种扩缩容策略（含夜间缩容至 0 卡省费）

### 3.1 手动即时扩缩容（支持设为 `0` 释放全部 GPU）

```console
# 业务高峰扩容至 4 副本
$ kpctl --workspace team-nlp infer scale qwen25-coder-32b --replicas 4

# 暂停对外服务时缩容至 0，立即释放所有 GPU 停止算力计费（保留服务配置随时唤醒）
$ kpctl --workspace team-nlp infer scale qwen25-coder-32b --replicas 0
```

### 3.2 定时扩缩容（`spec.schedule`）

对于仅在工作时段（如工作日 `08:30 ~ 21:00`）使用的内部研发辅助模型或评测服务，配置 Cron 计划在夜间低谷自动缩容至 `0`：

```yaml
spec:
  replicas: 2
  schedule:
    timezone: Asia/Shanghai
    scaleUpCron: "30 8 * * 1-5"     # 工作日早 08:30 自动拉起恢复 2 副本
    scaleDownCron: "0 21 * * 1-5"   # 工作日晚 21:00 自动缩容至 0 释放显卡
```

### 3.3 基于负载指标自动扩缩容（`spec.autoscaling`）

支持基于并发队列深度（`queue-depth`）、请求速率（`qps`）或 KV-Cache 占用率（`gpu-cache`）自动在 `[minReplicas, maxReplicas]` 区间弹性伸缩：

```yaml
spec:
  autoscaling:
    minReplicas: 1
    maxReplicas: 8
    metric: queue-depth
    target: "16"
```

## 4. 金丝雀（Canary）与滚动升级控制

当更新推理引擎版本或切换新微调权重时，避免全量重启造成线上请求抖动，可通过 `kpctl infer rollout` 或 `spec.rollout` 执行灰度验证：

```console
# 启动金丝雀升级，先将 10% 流量切入新镜像副本观察延迟与输出质量
$ kpctl --workspace team-nlp infer rollout qwen25-coder-32b \
    --image harbor.kubeport.internal/public/vllm-openai:v0.7.3 \
    --strategy Canary \
    --canary-percent 10

# 验证无误后推进至全量滚动升级
$ kpctl --workspace team-nlp infer rollout qwen25-coder-32b \
    --image harbor.kubeport.internal/public/vllm-openai:v0.7.3 \
    --strategy RollingUpdate
```
