# `kpctl` CLI 与 MCP 使用指南

`kpctl` 定位为面向开发者与 AI Agent 的**集群认证、目录查询、计量、数据面传输与排障工具箱**；业务工作负载与存储声明式 CRUD 统一使用 `kubectl apply` 或经 `/v1/k8s/...` 直写原生 CRD。

## 1. 配置与机器模式

- **配置文件与环境变量**：默认读取 `~/.kubeport/config.yaml`（可用 `KP_CONFIG` 覆写），支持环境变量 `KP_CONTEXT`、`KP_SERVER`（兼支持 `KP_API_URL`）、`KP_API_KEY`、`KP_NAMESPACE`（兼支持 `KP_WORKSPACE`）。
- **Agent 机器模式（`KP_AGENT=1`）**：禁用交互提示与 ANSI 色彩，默认启用 `-o json`，并以 `{"code","message","hint","retryable"}` 结构化返回错误；所有子命令均支持 `--help-json`。

## 2. 常用运维与管理工作流

```bash
# 1. 登录（-n 会写入默认命名空间）并查看集群能力与目录
kpctl auth login --server https://api.example.com --api-key kp_sk_... -n team-a
kpctl auth whoami
kpctl auth sts --audience fileserver --scope files:rw
kpctl auth keygen --user acme --namespaces ext-acme --expires-at 8760h --qps 10   # 离线生成 Key 与 keys.yaml 条目
kpctl version
kpctl cluster status
kpctl capabilities
kpctl types                        # 实时碎片感知可调度槽位
kpctl storageclass                 # 脱敏存储目录（按 Workspace storagePools 过滤）
kpctl usage --group-by workload    # 命名空间计量聚合

# 2. 数据面文件传输与卷诊断（FileServer STS WebDAV）
kpctl volume session               # 唤醒既有 FileServer/default 并签发短期 STS 令牌
kpctl volume ls /
kpctl volume cp ./train.py datasets:/train.py
kpctl volume diagnose datasets     # PVC Conditions、RWO 消费方与 Warning Event
```

## 3. 统一排障、日志与容器执行

`kpctl` 为全部工作负载（`devbox`、`imagebuild`、`traintask`、`traintaskgroup`、`benchmark`、`inferenceservice`）以及 `volume` 提供统一排障入口：

- **4 维一键诊断（`kpctl diagnose <kind>/<name>`）**：聚合资源自身 `status`/`conditions`、Kueue `Workload` 排队与接纳状态、关联 Pod 状态与崩溃前最近 50 行容器日志（`previous`），以及同命名空间 Warning `Event` 并推导根因建议。
- **日志流与非交互命令执行（`kpctl logs` / `kpctl exec`）**：沿最多 8 跳 `ownerReferences` 图定位目标容器，支持 `--tail`、`--follow`、`--previous`、`--rank`、`--replica`、`--pod`。

```bash
kpctl diagnose devbox/pt-dev -n team-a
kpctl diagnose volume/datasets -n team-a
kpctl logs devbox pt-dev -n team-a --tail 200 --previous
kpctl logs traintask run-1 -n team-a --rank 0 --follow
kpctl exec devbox pt-dev -n team-a -- nvidia-smi
kpctl exec inferenceservice qwen -n team-a --replica 0 -- ps aux
```

## 4. 能力自适应 MCP 服务（`cli/mcp`）

`KP_AGENT=1 kpctl mcp serve` 启动时探测 `/v1/capabilities`，按集群已安装的算子能力动态暴露最多 **7** 个 STDIO MCP 工具（不含任何业务写操作或裸资源工具）：

| 工具名 | 依赖能力 | 用途 |
| --- | --- | --- |
| `kp_capabilities` | 始终可用 | 查询集群已安装算子模块、特性开关与平台默认值 |
| `kp_instancetypes_list` | `instanceTypes` | 查询算力规格及实时多卡碎片感知可调度槽位 |
| `kp_storageclasses_list` | `storageClasses` | 查询脱敏后的存储类目录 |
| `kp_usage_query` | `usage` | 按时间窗与维度聚合命名空间计量用量 |
| `kp_workload_diagnose` | `diagnose` | 对 DevBox/ImageBuild/TrainTask/TrainTaskGroup/BenchmarkSuite/InferenceService/Volume 执行 4 维诊断 |
| `kp_workload_logs_exec` | `diagnose` | 8 跳 Owner 图日志读取与非交互容器命令执行 |
| `kp_volume_transfer` | `fileSession` | 签发 FileServer STS 会话与列出 WebDAV 目录 |
