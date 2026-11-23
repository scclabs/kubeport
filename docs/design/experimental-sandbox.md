# 实验性功能提前架构设计：智能体高密度安全沙箱（`modules/sandbox`）

> **状态声明：实验性功能（Experimental / Alpha）**
> 本项目当前核心生产交付目标为开发机（`devbox`）、训练任务（`train`）、推理服务（`infer`）及配套底座服务。安全沙箱（`sandbox`）模块作为支撑 AI Agent 工具执行与强化学习代码评测的实验性功能完成提前架构设计与原型建模，在 `charts/kp-cluster` 中可通过 `--set modules.sandbox=false` 独立关闭。

- **API Group / Version**：`sandbox.scclabs.dev/v1alpha1`
- **隔离运行时生态**：[gVisor (`runsc`)](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/)、[Kata Containers](https://katacontainers.io/)、Kubernetes `RuntimeClass` 与 `NetworkPolicy`
- **模块定位**：通过 **`SandboxPool`（常驻热池） → `Sandbox`（单实例隔离载体） → `SandboxClaim`（CAS 原子租约）** 三元模型，提供百毫秒级领用与用完即毁的强隔离不可信代码执行环境。

## 1. 常驻热池 + CAS 无锁绑定 + 用完即毁状态机

```mermaid
stateDiagram-v2
    [*] --> Warm: SandboxPool 维持 warmPoolSize 个就绪 Pod<br/>(PID 1 运行 sandbox-agent serve :8080)
    Warm --> Claimed: SandboxClaim 乐观锁 CAS 绑定<br/>(校验 status.claimRef 为空且 poolHash 为最新)
    Claimed --> Running: 写入 bootstrapFiles，返回流式 exec / files 端点
    Running --> Releasing: 主动标记 spec.released=true 或到达 TTL (status.expiresAt)
    Releasing --> [*]: 5s 内强制销毁 Sandbox CR 与底层脏 Pod<br/>(绝不回收复用；Pool 异步补充全新干净实例)
```

## 2. 不合理功能点审查与关键架构改进（Design Refinements）

经逐行审查现有沙箱原型代码（`modules/sandbox/pkg/sandboxpack/sandbox.go` 与控制器），识别并修正以下四项会导致执行不可达、环境变量覆盖或热池陈旧的严重工程缺陷：

### 2.1 【重大改进一】修复 `sandbox-agent` 只拷贝未启动导致 `:8080` 执行端口不可达的致命缺陷

- **原代码缺陷诊断**：`sandboxpack.Pod` 虽然用 InitContainer 将 `sandbox-agent` 拷贝到了共享内存卷，但主容器的 `Command` 却写成了 `sleep infinity`！这意味着容器启动后**根本没有任何进程监听 `ExecPort (:8080)`**，`kp-apiserver` 转发来的远程代码执行与文件上传请求会 100% `Connection refused`；同时用户代码派生的孤儿后台子进程在 `sleep` 作为 PID 1 时无人收割（`waitpid`），会产生大量僵尸进程。
- **改进后的 PID 1 守护包装器架构**：
  - 主容器固定以静态编译的 `/opt/kubeport/bin/sandbox-agent serve --port 8080` 作为 **PID 1 入口守护进程**（若用户自定义了后台常驻子命令，则由 `sandbox-agent` 作为父进程拉起并托管生命周期）；
  - `sandbox-agent` 同时承担三项核心职责：(1) 作为合法的 Linux `init` 进程自动收割一切孤儿子进程；(2) 提供带单次超时熔断与输出流控的进程组执行接口（超时使用负 PID 杀灭整个进程树 `-pgid`，防止子孙进程残留）；(3) 配置 HTTP `ReadinessProbe` 探测 `:8080/healthz`，确保只有代理真正就绪的沙箱才进入 `Warm` 可领用池。

### 2.2 【重大改进二】修复 `addPath` 硬编码覆盖用户镜像原有 `PATH`（破坏 Conda / Node / Rust 工具链）的缺陷

- **原代码缺陷诊断**：`sandboxpack.addPath` 直接注入了写死的系统默认路径字符串，覆盖掉了自定义评测镜像 Dockerfile `ENV PATH` 中预置的虚拟环境目录（如 `/opt/conda/bin`、`/root/.cargo/bin`），导致评测脚本报 `python: command not found` 或命中错误的系统旧版解释器。
- **改进设计**：不在 Pod Spec 静态覆盖 `PATH`，而是在 `sandbox-agent` 启动子进程时读取容器镜像自身的原始运行时 `os.Getenv("PATH")`，动态将平台工具目录前置拼接，100% 保留用户评测镜像的工具链环境。

### 2.3 【重大改进三】补齐 `SandboxPool` 镜像更新时的热池滚动换血机制（Template Hash Rollout）

- **原设计缺失**：当管理员更新 `SandboxPool.spec.image` 或 `env` 升级评测依赖包后，已处于 `Warm` 态的存量空闲沙箱不会更新，导致新提交的 `SandboxClaim` 持续领到旧版本镜像实例。
- **改进设计**：`SandboxPoolReconciler` 计算池规格摘要写入 `Sandbox` 标签 `sandbox.scclabs.dev/template-hash`：
  1. `SandboxClaim` 抢占时**仅挑选匹配当前最新 `template-hash` 的 `Warm` 实例**；
  2. 池调谐器对持有旧 Hash 且未被领用（`Warm`）的陈旧空闲沙箱执行分批优雅销毁并补建新 Hash 实例，而已被领用（`Claimed`）的实例不受打扰直至正常释放。

### 2.4 【重大改进四】加固容器安全上下文与 `SizeLimit` 严格校验

1. **补齐最小权限 `SecurityContext`**：除强制绑定 `RuntimeClass`（[gVisor](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/) / [Kata](https://katacontainers.io/)）与禁用 `AutomountServiceAccountToken` 外，显式注入 `allowPrivilegeEscalation: false`、`capabilities: {drop: ["ALL"]}` 及 `seccompProfile: {type: RuntimeDefault}`。
2. **修复非法 `SizeLimit` 静默回退为无限磁盘的漏洞**：原 `sandboxpack.sizeLimit` 对解析失败的字符串返回 `nil`（变成无上限内存/磁盘卷，恶意代码可写瘫宿主机 Kubelet）；改进后默认强制赋予池级保底磁盘定额（如 `10Gi`），并在准入层严格拒绝非法格式。
