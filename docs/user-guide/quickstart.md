# 快速上手（`kpctl` & MCP）

```bash
# 配置 API Server 地址、凭据与默认命名空间
kpctl auth login --server https://api.example.com --api-key kp_sk_... -n team-a

# 查看集群动态发现的资源类型与 Schema
kpctl kinds
kpctl schema DevBox

# 通过 Server-Side Apply 提交资源并等待就绪
kpctl apply -f workload.yaml -n team-a --wait

# 查询、查看详情、跟踪日志、执行命令与删除
kpctl get devboxes -n team-a
kpctl describe devbox my-box -n team-a
kpctl logs devbox/my-box -n team-a --tail 50
kpctl exec devbox/my-box -n team-a -- ls -la /workspace
kpctl delete devbox my-box -n team-a

# 为 AI 编程 Agent 启动 STDIO MCP Server
KP_AGENT=1 kpctl mcp serve
```
