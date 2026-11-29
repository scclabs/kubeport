# Quickstart (`kpctl` & MCP)

```bash
# Configure cluster connection
kpctl auth login --server https://api.example.com --api-key kp_sk_... -n team-a

# Inspect discovered cluster kinds and schemas
kpctl kinds
kpctl schema DevBox

# Apply manifests and wait until ready
kpctl apply -f workload.yaml -n team-a --wait

# Inspect, stream logs, exec, delete
kpctl get devboxes -n team-a
kpctl describe devbox my-box -n team-a
kpctl logs devbox/my-box -n team-a --tail 50
kpctl exec devbox/my-box -n team-a -- ls -la /workspace
kpctl delete devbox my-box -n team-a

# Run STDIO MCP server for AI coding agents
KP_AGENT=1 kpctl mcp serve
```
