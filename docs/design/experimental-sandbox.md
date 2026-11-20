# 实验性功能提前架构设计：智能体高密度安全沙箱（`modules/sandbox`）

> **状态声明：实验性功能（Experimental / Alpha）**
> 本项目当前核心生产交付目标为开发机（`devbox`）、训练任务（`train`）、推理服务（`infer`）及配套底座服务。安全沙箱（`sandbox`）模块作为支撑 AI Agent 工具执行与强化学习代码评测的实验性功能完成提前架构设计与首版原型建模，在 `charts/kp-cluster` 中可通过 `--set modules.sandbox=false` 独立关闭。

- **API Group / Version**：`sandbox.scclabs.dev/v1alpha1`
- **隔离运行时生态**：[gVisor (`runsc`)](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/)、[Kata Containers](https://katacontainers.io/)、Kubernetes `RuntimeClass` 与 `NetworkPolicy`
- **协同模块契约**：为外部 AI Agent（经 `kpctl sandbox` 或 `kpctl mcp serve`）及内部 `modules/rl`（`RLJob` 环境评测池）提供百毫秒级强隔离代码执行环境，并由 `modules/metering` 按 `sandbox-second` 秒级精度客观记录物理持有时长。

## 1. 第一性原理推导：不可信瞬态代码执行的三个刚性约束

当智能体或强化学习验证器需要高频运行大模型动态合成的代码时，其物理与安全需求同常规长周期微服务或 `Job` 完全相反：

1. **延迟下界约束（Sub-Second Allocation vs. Pod Cold-Start）**：Kubernetes 创建新 Pod 经历调度、CNI 配网、挂载卷到容器入口启动存在数秒固有延迟，无法支撑单轮 RL 上千次单元测试或 Agent 连续工具调用。消除冷启动的唯一第一性原理路径是**空间换时间——预先维持已启动就绪的常驻热池（Warm Pool），领用退化为纯控制面指针原子绑定**。
2. **不可信代码零信任边界（Kernel & Network Isolation）**：模型生成的代码等同于任意外部攻击载荷。共享宿主机 Linux 内核的标准 `runc` 容器面临内核系统调用逃逸风险，且默认注入的集群凭证与内网连通性会导致横向渗透。因此必须实施**用户态内核 / 轻量虚拟化隔离 + 零凭证挂载 + 默认阻断内网出站**。
3. **状态零残留铁律（Destroy-on-Release）**：已被领用执行过未知代码的沙箱可能残留后台驻留进程或被篡改的文件系统，**绝不能清理后放回空闲池二次复用**——释放或租约（TTL）到期必须彻底销毁底层实例，并由池控制器在后台异步补充全新干净实例。

## 2. 常驻热池 + CAS 无锁绑定 + 用完即毁状态机

`modules/sandbox` 采用三元声明式模型——**`SandboxPool`（容量水位控制器） $\rightarrow$ `Sandbox`（单实例隔离载体） $\rightarrow$ `SandboxClaim`（并发领用租约）**：

```mermaid
stateDiagram-v2
    [*] --> Warm: SandboxPool 维持 warmPoolSize 个就绪实例<br/>(gVisor/Kata + NetworkPolicy + 注入 sandbox-agent)
    Warm --> Claimed: SandboxClaim 发起 CAS 乐观并发抢占<br/>(仅当 status.claimRef 为空时写入并二次读回确认胜出)
    Claimed --> Running: 注入初始文件 bootstrapFiles，暴露 execEndpoint / uploadEndpoint
    Running --> Releasing: 主动标记 spec.released=true 或到达 TTL (status.expiresAt)
    Releasing --> [*]: 彻底删除 Sandbox CR 及底层 Pod 与临时文件系统<br/>(零脏状态复用；SandboxPool 异步补齐全新 Warm 实例)
```

### 2.1 三大调谐器职责解耦（源码见 `modules/sandbox/controller/`）

1. **`SandboxPoolReconciler`（热池水位恒定控制）**：
   - 按单调递增序号 `{pool}-0001, {pool}-0002...`（重启后从存量最大序号续接，绝不碰撞历史实例名）维持 `warmPoolSize` 个 `Warm` 态空闲实例，并保证 `Warm + Claimed <= maxPoolSize`；
   - 通过元数据注解 `sandbox.scclabs.dev/claim-ref` 消除状态子资源异步回写窗口内的误缩容竞态。
2. **`SandboxReconciler`（隔离载体与网络策略原子物化）**：
   - 为每个 `Sandbox` 同步创建底层隔离 Pod `{sbx}-sbx` 及同生命周期绑定的专属 `NetworkPolicy` `{sbx}-netpol`。
3. **`SandboxClaimReconciler`（CAS 防双发抢占与 TTL 强制回收）**：
   - **Compare-And-Set 互斥保证**：高并发 Agent 同时申领时，仅挑取 `status.claimRef == ""` 的 `Warm` 实例执行带版本校验的更新，并在写入后二次读回确认 `claimRef` 确为自身后才置为 `Bound`，从根本上杜绝两个调用方拿到同一沙箱；
   - **强制租约上限（TTL Reaper）**：根据 `claim.spec.ttlSeconds`（缺省取池级 `defaultTTLSeconds: 1800`）计算 `status.expiresAt`，到期自动将租约归档为 `Released` 并级联销毁底层 `Sandbox`，彻底杜绝异常中断的会话泄漏集群算力。

## 3. 五层纵深安全隔离矩阵（`pkg/sandboxpack`）

每个沙箱 Pod 在纯函数构造阶段强制注入五层不可绕过的防御约束：

| 隔离维度 | 底层机制设计 | 消除的威胁面 |
| :--- | :--- | :--- |
| **1. 系统调用 / 虚拟化边界 (`RuntimeClass`)** | 默认强制绑定 `runtimeClassName: gvisor`（[gVisor](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/) 用户态安全内核拦截过滤 syscall），支持按池切换为 `kata`（[Kata Containers](https://katacontainers.io/) 硬件虚拟化 MicroVM）或 `runc-rootless` | 阻断利用宿主机内核漏洞提权逃逸 |
| **2. 集群控制面零凭据暴露** | 强制硬编码 `automountServiceAccountToken: false` 与 `enableServiceLinks: false` | 彻底切断沙箱内访问 Kubernetes APIServer 或通过环境变量枚举同命名空间服务拓扑 |
| **3. 三档强制出站网络隔离** | 每实例绑定专属 `NetworkPolicy`：<br>• `none`：完全断网（含阻断 DNS，适合纯代码评测）；<br>• `egress-allowlist`（默认）：仅放行集群 DNS 与白名单网段受限端口；<br>• `egress-open`：允许外部网络但仍阻断集群东西向内网网段 | 阻断反向 Shell、未授权外联与内网横向探测 |
| **4. 零侵入静态执行代理注入** | 通过 InitContainer 将静态链接的 `sandbox-agent` 拷贝至内存卷并前置加入 `PATH`，任意标准基础镜像无需预装守护进程即可响应受控命令执行 | 避免修改用户评测镜像或运行高权限 SSH 服务 |
| **5. 磁盘定额与秒级强杀回收** | 工作区挂载严格限定 `SizeLimit` 的临时卷，设置 `terminationGracePeriodSeconds: 5` | 防止恶意死循环写爆节点磁盘，确保释放时 5 秒内彻底回收内核与内存资源 |

## 4. 执行流传输与后续演进

- **统一流式交互通道**：`SandboxClaimStatus` 输出标准相对端点 `/api/v1/sandboxes/{claim}/exec` 与 `/api/v1/sandboxes/{claim}/files`；`kpctl sandbox upload / download` 基于内存 Tar 流安全校验传输多文件代码树与运行产物，无需容器内包含额外外部工具。
- **后续演进方向**：探索对接 MicroVM / 内存增量快照（`spec.idleSnapshot`），支撑多轮长周期交互会话在空闲时挂起落盘、恢复时亚秒级唤醒内存上下文。
