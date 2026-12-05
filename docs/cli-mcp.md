# `kpctl` CLI 与 STDIO MCP

`kpctl` 是面向运维与排障的命令行客户端，并内置能力自适应的 STDIO MCP 服务（`kpctl mcp serve`）。

## 1. 配置与机器模式

- **配置文件**：`~/.kubeport/config.yaml`（可通过 `KP_CONFIG` 覆写）。
- **环境变量**：`KP_CONTEXT`、`KP_SERVER`（兼容 `KP_API_URL`）、`KP_API_KEY`、`KP_NAMESPACE`（兼容 `KP_WORKSPACE`）。
- **Agent 机器模式（`KP_AGENT=1`）**：禁用交互提示与 ANSI 色彩，默认 `-o json`，所有错误均结构化返回；所有子命令支持 `--help-json`。

## 2. 常用命令

```bash
kpctl auth login --server https://api.example.com --api-key kp_sk_... -n team-a
kpctl auth whoami
kpctl auth sts --audience fileserver --scope files:rw
kpctl auth keygen --user acme --namespaces acme --expires-at 8760h --qps 10
kpctl cluster status
kpctl capabilities
kpctl types                        # 碎片感知可调度槽位
kpctl storageclass                 # 脱敏存储目录
kpctl usage --group-by workload
kpctl volume session               # 唤醒 FileServer/default 并签发 STS
kpctl volume ls /
kpctl volume cp ./train.py datasets:/train.py
kpctl volume diagnose datasets
kpctl diagnose devbox/pt-dev -n team-a
kpctl logs traintask run-1 -n team-a --rank 0 --follow
kpctl exec devbox pt-dev -n team-a -- nvidia-smi
KP_AGENT=1 kpctl mcp serve
```

`kpctl diagnose <kind>/<name>` 支持 `devbox`、`imagebuild`、`traintask`、`traintaskgroup`、`benchmark`、`inferenceservice`、`volume`。

## 3. MCP 工具（`kpctl mcp serve`）

启动时自动探测 `/v1/capabilities`，动态暴露最多 7 个 STDIO 只读/排障工具：

| 工具 | 依赖能力 | 用途 |
| --- | --- | --- |
| `kp_capabilities` | 始终 | 已安装模块、特性开关与平台默认值 |
| `kp_instancetypes_list` | `instanceTypes` | 算力规格与实时可调度槽位 |
| `kp_storageclasses_list` | `storageClasses` | 脱敏存储类目录 |
| `kp_usage_query` | `usage` | 时间窗与维度计量聚合 |
| `kp_workload_diagnose` | `diagnose` | 6 类工作负载与 Volume 的 4 维诊断 |
| `kp_workload_logs_exec` | `diagnose` | 8 跳 Owner 图日志与非交互执行 |
| `kp_volume_transfer` | `fileSession` | FileServer STS 会话与 WebDAV 列目录 |
