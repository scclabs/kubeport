# 实验性功能提前架构设计：智能体高密度安全沙箱（`modules/sandbox`）

> **状态声明：实验性功能（Experimental / Alpha）**
> 本项目当前核心生产交付目标为开发机（`devbox`）、训练任务（`train`）、推理服务（`infer`）及配套底座服务。安全沙箱（`sandbox`）模块作为支撑 AI Agent 工具执行与强化学习代码评测的实验性功能完成提前架构设计与首版原型建模，在 `charts/kp-cluster` 中可通过 `--set modules.sandbox=false` 独立关闭。

- **API Group / Version**：`sandbox.scclabs.dev/v1alpha1`
- **隔离运行时生态**：[gVisor (`runsc`)](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/)、[Kata Containers](https://katacontainers.io/)、Kubernetes `RuntimeClass` 与 `NetworkPolicy`
- **协同模块契约**：为外部 AI Agent（经 `kpctl sandbox` 或 `kpctl mcp serve`）及内部 `modules/rl`（`RLJob` 环境评测池）提供亚秒级强隔离执行环境，并由 `modules/metering` 按 `sandbox-second` 秒级颗粒度精确计费。

## 1. 设计背景与核心挑战

当大模型智能体（Coding Agent、Data Analysis Agent）或强化学习训练器（GRPO 代码单元测试评分）需要运行模型实时生成的 Python/Bash/C++ 代码时，传统 Kubernetes `Job` 或 `DevBox` 存在三大根本不适配点：

1. **冷启动延迟过高**：普通 Pod 从调度、挂载卷到容器进程启动通常需要 `2s ~ 15s`，而 Agent 多轮工具调用与 RL 单步上千条代码评测要求**百毫秒级（Sub-Second）**拿到干净可用的执行句柄。
2. **内核逃逸与内网渗透风险**：模型生成或受提示词注入的代码属于完全不可信负载，共享宿主机 Linux 内核的默认 `runc` 容器一旦触发内核提权漏洞，或通过默认挂载的 ServiceAccount Token 访问集群 APIServer、横向探测内网数据库，将造成灾难性安全事故。
3. **沙箱泄漏与跨会话残留污染**：异常中断的 Agent 会话容易遗留僵尸容器长期占满算力；同时绝不能把上一个租户执行过代码的脏文件系统直接复用于下一个请求。

## 2. 热池预热 + CAS 原子领用 + 用完即毁架构设计

`modules/sandbox` 通过三层资源模型——**`SandboxPool`（常驻热池管理器） $\rightarrow$ `Sandbox`（单实例隔离载体） $\rightarrow$ `SandboxClaim`（租约句柄）**——同时实现毫秒级分配与零残留强隔离：

```mermaid
stateDiagram-v2
    [*] --> Warm: SandboxPool 预先补齐 warmPoolSize 个就绪 Pod<br/>(gVisor/Kata + NetworkPolicy + 注入 sandbox-agent)
    Warm --> Claimed: SandboxClaim 发起 CAS 乐观锁抢占<br/>(仅当 status.claimRef 为空时写入并二次读回确认)
    Claimed --> Running: 写入 bootstrapFiles，返回 execEndpoint / uploadEndpoint
    Running --> Releasing: 主动设置 spec.released=true 或到达 TTL (status.expiresAt)
    Releasing --> [*]: 彻底删除 Sandbox CR 及其底层 Pod 与脏文件系统<br/>(绝不回收复用脏实例；Pool 自动异步补充全新 Warm 实例)
```

### 2.1 三大控制器职责切分（源码见 `modules/sandbox/controller/`）

1. **`SandboxPoolReconciler`（容量维持与裁剪）**：
   - 按确定性递增序号 `{pool}-0001, {pool}-0002...`（`sandboxpack.SandboxName`，重启后从现存最大序号续接）维持 `warmPoolSize` 个处于 `Warm` 就绪态的空闲沙箱，并确保 `Warm + Claimed <= maxPoolSize`；
   - 利用 `sandbox.scclabs.dev/claim-ref` 原子元数据注解避免新扩容沙箱在 `status` 子资源尚未回写窗口期内被池控制器误判为空闲冗余实例裁剪。
2. **`SandboxReconciler`（强隔离 Pod 与 Egress 网络策略物化）**：
   - 为每个 `Sandbox` 同步创建底层 Pod `{sbx}-sbx` 及同生命周期绑定的专属 `NetworkPolicy` `{sbx}-netpol`。
3. **`SandboxClaimReconciler`（CAS 无锁并发绑定与 TTL 死神回收）**：
   - **Compare-And-Set 防双发铁律**：高并发场景下多个 Agent 同时申领沙箱时，仅对 `status.claimRef == ""` 的 `Warm` 沙箱发起 Patch 并**重新读取确认自身获胜**后才向调用方返回 `Bound`，宁可重试绝不允许两个 Agent 拿到同一个沙箱；
   - **TTL 自动强制回收**：取 `claim.spec.ttlSeconds`（缺省回退至池级 `defaultTTLSeconds: 1800`）计算 `status.expiresAt`；无论客户端主动设置 `spec.released: true` 还是超时到期，均将 `SandboxClaim` 标记为 `Released`（保留租约审计与秒级计量记录），并**直接删除对应的 `Sandbox` CR 及底层 Pod**，随后由 `SandboxPool` 异步拉起全新干净实例补充热池。

## 3. 多层纵深安全防御设计（`pkg/sandboxpack`）

每个沙箱 Pod 在构造阶段（`sandboxpack.Pod`）强制实施五道不可绕过的硬件/内核/网络隔离防线：

| 防御层级 | 具体工程实现 | 阻断的攻击面 |
| :--- | :--- | :--- |
| **1. 内核级虚拟化隔离 (`RuntimeClass`)** | 默认绑定 `runtimeClassName: gvisor`（[gVisor](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/) 用户态内核拦截系统调用），高敏或需嵌套虚拟化场景支持切换为 `kata`（[Kata Containers](https://katacontainers.io/) 轻量级 MicroVM）或 `runc-rootless` | 阻断恶意代码利用宿主机 Linux 内核漏洞逃逸 |
| **2. 零集群凭证挂载** | 硬编码强制注入 `automountServiceAccountToken: false` 与 `enableServiceLinks: false` | 彻底切断沙箱内读取 `/var/run/secrets/kubernetes.io` 或通过环境变量嗅探同命名空间服务 IP 的路径 |
| **3. 三档强制 Egress 网络策略** | 每个沙箱自带同名 `NetworkPolicy`：<br>• `none`：完全断网（连集群 DNS 一并阻断，适合纯算法/数学代码评测）；<br>• `egress-allowlist`（默认）：仅放行 `kube-dns` 与白名单 CIDR 的 `80/443/8080/8443/9418` 端口；<br>• `egress-open`：允许公网访问（仍受租户东西向隔离约束） | 防止恶意代码反弹 Shell、挖矿或横向扫描企业内网其他节点 |
| **4. 零侵入平台执行代理注入** | 通过只读 InitContainer（`ghcr.io/scclabs/kubeport/sandbox-runtime`）将静态编译的 `sandbox-agent` 拷贝至 `emptyDir` `/opt/kubeport/bin` 并置于 `PATH` 首位，任意标准 Python/Node/Ubuntu 镜像无需改造即可支持远程命令执行 | 免除用户自定义评测镜像预装 SSHD 或特权守护进程 |
| **5. 临时空间配额与极速优雅销毁** | 工作目录 `/workspace` 挂载带 `SizeLimit` 上限的 `emptyDir`，且设置 `terminationGracePeriodSeconds: 5` | 防止磁盘写满打挂宿主机 kubelet，保障释放时 5 秒内强制销毁干净 |

## 4. 命令执行、流式文件传输与后续演进

1. **统一 API / CLI / MCP 操控链路**：
   - `SandboxClaimStatus` 输出与具体网关域名解耦的相对路径 `/api/v1/sandboxes/{claim}/exec` 与 `/api/v1/sandboxes/{claim}/files`；
   - 文件上传下载（`kpctl sandbox upload / download`）采用内存流式 Tar 重打包校验（`hub/sandboxxfer.go`），无需沙箱镜像内置 `scp`/`sftp`，即可安全传入多文件代码目录并取回评测产物。
2. **演进规划（Beta 阶段目标）**：
   - **基于内存/磁盘快照的亚秒级有状态休眠恢复（`spec.idleSnapshot`）**：对接 CRIU 或 Firecracker/Kata VM Snapshot，将 Agent 多轮长对话中途暂停的沙箱状态冻结为快照镜像（记录于 `Sandbox.status.snapshotImage`），用户下一轮提问时毫秒级恢复完整内存上下文。
