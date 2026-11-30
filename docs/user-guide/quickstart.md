# 快速上手（`kpctl` & MCP）

```bash
# 1. 登录并检查集群已安装的算子能力与可用算力规格
kpctl auth login --server https://api.example.com --api-key kp_sk_... -n team-a
kpctl version
kpctl capabilities
kpctl types

# 2. 管理数据卷（自动同步 FileServer/default、STS WebDAV 传输与回收站）
kpctl volume create datasets --size 50Gi
kpctl volume list
kpctl volume session
kpctl volume cp ./train.py datasets:/train.py
kpctl volume expand datasets --size 100Gi
kpctl volume trash datasets          # 软删进入回收站
kpctl volume restore datasets        # 从回收站恢复并重新挂载

# 3. 交互式 DevBox 开发机（支持 GPU->CPU 无残留降配与 SSH）
kpctl devbox ssh-keys set "ssh-ed25519 AAAA... dev@workstation"
kpctl devbox create pt-dev --image pytorch:25.08 --instance-type gpu-5090-rdma-1x --volume datasets:/data
kpctl devbox ssh pt-dev
kpctl devbox resize pt-dev --instance-type cpu-16c61g
kpctl devbox commit pt-dev --repository harbor.local/team-a/devbox --tag v1

# 4. 镜像构建、模型预热与导出
kpctl image build my-img --base-image alpine:3.20 --script "echo ok" --output harbor.local/team-a/app:v1
kpctl model list
kpctl model export --volume datasets --target harbor.local/team-a/ckpt:v1

# 5. 分布式训练与 5 合 1 大模型推理服务
kpctl train submit run-1 --image pytorch:25.08 --instance-type gpu-5090-rdma-1x --workers 1 -- python train.py
kpctl infer deploy qwen --image vllm/vllm-openai:v0.6.0 --instance-type gpu-5090-rdma-1x --route --model-name qwen-2.5 --rate-limit-rpm 60
kpctl infer scale qwen --replicas 2

# 6. 计量用量与 4 维一体诊断
kpctl usage --group-by workload
kpctl diagnose devbox/pt-dev

# 7. 集群管理员 raw 透传与 Agent STDIO MCP 服务
kpctl raw get pods -n team-a
KP_AGENT=1 kpctl mcp serve
```
