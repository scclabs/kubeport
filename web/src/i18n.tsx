/**
 * Bilingual Chinese / English localization with automatic browser locale
 * detection (`auto` | `zh` | `en`).
 *
 * Persists the user's preference in `localStorage` (`kp.lang`) and reacts to
 * `window` `languagechange` events when set to `auto`, switching the entire
 * console instantaneously without a page reload.
 */

import { useEffect, useState } from "react";
import type { ResourceCategory } from "./resources/definitions";
import type { UserRole } from "./rbac";

export type LangMode = "auto" | "zh" | "en";
export type Locale = "zh" | "en";

const STORAGE_KEY = "kp.lang";
const EVENT_NAME = "kp:lang-changed";

export function detectSystemLocale(): Locale {
  try {
    const langs =
      Array.isArray(navigator.languages) && navigator.languages.length > 0
        ? navigator.languages
        : [navigator.language || "en"];
    for (const lang of langs) {
      if (typeof lang === "string" && lang.toLowerCase().startsWith("zh")) {
        return "zh";
      }
    }
  } catch {
    /* ignore navigator errors */
  }
  return "en";
}

export function storedLangMode(): LangMode {
  try {
    const raw = localStorage.getItem(STORAGE_KEY);
    if (raw === "auto" || raw === "zh" || raw === "en") {
      return raw;
    }
  } catch {
    /* ignore storage errors */
  }
  return "auto";
}

export function resolveLocale(mode: LangMode): Locale {
  return mode === "auto" ? detectSystemLocale() : mode;
}

export function applyDocumentLang(locale: Locale): void {
  try {
    document.documentElement.lang = locale === "zh" ? "zh-CN" : "en";
  } catch {
    /* ignore */
  }
}

export function setLangMode(mode: LangMode): void {
  try {
    localStorage.setItem(STORAGE_KEY, mode);
  } catch {
    /* ignore storage errors */
  }
  applyDocumentLang(resolveLocale(mode));
  window.dispatchEvent(new CustomEvent<LangMode>(EVENT_NAME, { detail: mode }));
}

export function nextLangMode(cur: LangMode): LangMode {
  if (cur === "auto") return "zh";
  if (cur === "zh") return "en";
  return "auto";
}

/* ---- Translations ------------------------------------------------------- */

const MESSAGES = {
  // Brand & Shell
  "shell.quickJump": { zh: "搜索资源、工作空间或命令…", en: "Search resources, workspaces, commands…" },
  "shell.quickJumpTitle": { zh: "全局搜索与命令面板 (⌘K)", en: "Global search & command palette (⌘K)" },
  "shell.hideSidebar": { zh: "收起侧边导航", en: "Collapse sidebar" },
  "shell.showSidebar": { zh: "展开侧边导航", en: "Expand sidebar" },
  "shell.cluster": { zh: "集群", en: "Cluster" },
  "shell.workspace": { zh: "项目空间", en: "Workspace" },
  "shell.workspaceFull": { zh: "工作空间", en: "Workspace" },
  "shell.allWorkspaces": { zh: "全部工作空间 ({n})", en: "All workspaces ({n})" },
  "shell.allWorkspacesPlaceholder": { zh: "全部工作空间", en: "All workspaces" },
  "shell.noWorkspacesAvailable": { zh: "暂无可用工作空间", en: "No workspaces available" },
  "shell.notSignedIn": { zh: "未登录", en: "Not signed in" },
  "shell.openTerminal": { zh: "Web 终端", en: "Terminal" },
  "shell.settings": { zh: "全局配置", en: "Global Config" },
  "shell.settingsTip": { zh: "全局配置：身份凭证、SSH 公钥、外观与能力边界", en: "Global Config: credentials, SSH keys, theme & capabilities" },
  "shell.pauseRefresh": { zh: "暂停自动刷新", en: "Pause live auto-refresh" },
  "shell.resumeRefresh": { zh: "恢复自动刷新", en: "Resume live auto-refresh" },
  "shell.paused": { zh: "已暂停", en: "Paused" },
  "shell.live": { zh: "实时同步", en: "Live" },
  "shell.helpDocs": { zh: "帮助与 CLI", en: "CLI & Help" },
  "shell.connecting": { zh: "正在连接…", en: "Connecting…" },
  "shell.connectingTo": { zh: "正在连接 {name}…", en: "Connecting to {name}…" },
  "shell.connectingSub": {
    zh: "正在校验身份凭证并加载集群资源视图",
    en: "Verifying credentials and loading cluster inventory",
  },
  "shell.viewErrorTitle": {
    zh: "当前页面渲染异常",
    en: "Page failed to render",
  },
  "shell.retry": { zh: "重试", en: "Retry" },
  "shell.backOverview": { zh: "返回概览", en: "Back to Overview" },

  // Roles
  "role.platform_admin": { zh: "集群管理员", en: "Cluster Admin" },
  "role.workspace_admin": { zh: "空间管理员", en: "Workspace Admin" },
  "role.user": { zh: "空间成员", en: "Workspace Member" },
  "role.viewer": { zh: "空间只读成员", en: "Workspace Viewer" },
  "role.platform_admin.desc": {
    zh: "拥有平台全局权限（Tier-1 workspace-managers / cluster-admin），可管理所有工作空间、NamespaceAccess、规格定价及集群基础设施",
    en: "Platform-wide authority across workspaces, NamespaceAccess, spec pricing, and cluster infrastructure",
  },
  "role.workspace_admin.desc": {
    zh: "在所属工作空间内拥有全部权限（NamespaceAccess admin），含网络接入、文件服务、镜像仓库与限流策略",
    en: "Full authority inside assigned workspaces, including gateways, file services, registries, and rate limits",
  },
  "role.user.desc": {
    zh: "工作空间研发成员（NamespaceAccess runner），可在授权工作空间内创建和管理开发机、训练、推理与存储资源",
    en: "Workspace runner account; manages DevBoxes, training, serving, and storage within assigned workspaces",
  },
  "role.viewer.desc": {
    zh: "工作空间只读成员（NamespaceAccess view），仅可查看资源、实时日志 (:logs) 与诊断 (:diagnose)，不可修改或执行命令",
    en: "Read-only workspace viewer; inspects resources, live logs (:logs), and diagnostics (:diagnose) without write or exec access",
  },

  // Top-level Navigation
  "nav.overview": { zh: "概览页", en: "Overview" },
  "nav.overviewL1": { zh: "概览页", en: "Overview" },
  "nav.overviewShort": { zh: "总览", en: "Overview" },
  "nav.productTitle": { zh: "机器学习平台", en: "ML Platform" },
  "nav.users": { zh: "成员与访问授权", en: "Access & Users" },
  "nav.clusters": { zh: "集群管理", en: "Clusters" },
  "nav.workspaces": { zh: "工作空间", en: "Workspaces" },
  "nav.resourcepools": { zh: "资源组", en: "Resource Groups" },
  "nav.pricing": { zh: "实例规格与定价", en: "Instance Specs & Pricing" },
  "nav.billing": { zh: "钱包与资源组", en: "Wallet & Resource Groups" },
  "nav.metering": { zh: "用量统计", en: "Usage Statistics" },
  "nav.aigateway": { zh: "AI 网关", en: "AI Gateway" },
  "nav.globalConfig": { zh: "全局配置", en: "Global Config" },
  "nav.adminSection": { zh: "管理", en: "Management" },
  "nav.workloads": { zh: "负载", en: "Workloads" },
  "nav.beta": { zh: "Beta", en: "Beta" },
  "nav.experimental": { zh: "实验性", en: "Experimental" },
  "nav.group.devbox_suite": { zh: "开发机", en: "DevBoxes" },
  "nav.group.sandboxes": { zh: "AI 沙箱", en: "AI Sandboxes" },
  "nav.group.training": { zh: "训练与评测", en: "Training & Benchmarks" },
  "nav.group.serving": { zh: "推理服务", en: "Inference Services" },
  "nav.group.metering_crds": { zh: "物理用量流水", en: "Physical Usage" },
  "nav.group.images": { zh: "镜像中心", en: "Image Center" },
  "nav.group.models_data": { zh: "模型与数据集", en: "Models & Datasets" },
  "nav.group.datasets": { zh: "数据集", en: "Datasets" },
  "nav.group.storage": { zh: "存储与回收站", en: "Storage & Recycle Bin" },
  "nav.group.resourcegroups": { zh: "资源组", en: "Resource Groups" },
  "nav.group.gateway": { zh: "SSH 网关", en: "SSH Gateway" },
  "nav.group.httpgateway": { zh: "HTTP 网关", en: "HTTP Gateway" },
  "nav.group.workloads": { zh: "计算", en: "Compute" },
  "nav.group.builds": { zh: "镜像构建与预热", en: "Builds & Prewarms" },
  "nav.group.resources": { zh: "资源池与规格", en: "Pools & Specs" },
  "nav.group.network": { zh: "SSH 接入", en: "SSH Access" },
  "nav.group.routing": { zh: "模型路由与治理", en: "Model Routing & Limits" },
  "nav.group.management": { zh: "空间与治理", en: "Workspaces & Governance" },

  // Architecture Layer Badges
  "layer.l1Short": { zh: "单集群", en: "Single-Cluster" },
  "layer.l1Full": { zh: "单集群控制台", en: "Single-Cluster Mode" },

  // Overview
  "overview.welcomeL1": { zh: "欢迎来到机器学习平台", en: "Welcome to ML Platform" },
  "overview.welcomeDescL1": {
    zh: "机器学习平台是一套服务于专业算法工程师，整合云原生的工具 + 算力（GPU、CPU 集群：{cluster}），进行一站式 AI 算法开发和迭代的平台。",
    en: "An end-to-end cloud-native AI compute platform integrating GPU/CPU cluster ({cluster}), interactive DevBoxes, distributed training, and online serving.",
  },
  "overview.bannerPrefix": { zh: "如需", en: "Visit " },
  "overview.bannerHighlight": { zh: "更丰富能力", en: "Global Config" },
  "overview.bannerSuffixL1": {
    zh: "可前往全局配置（当前运行：单集群模式）",
    en: " to manage credentials & services (Single-Cluster Mode)",
  },
  "overview.bannerSubLead": { zh: "可配置并使用以下能力：", en: "Integrated capabilities:" },
  "overview.bannerCap1K": { zh: "SSH 网关", en: "SSH Gateway" },
  "overview.bannerCap1V": { zh: "免密直连开发机", en: "Direct DevBox SSH" },
  "overview.bannerCap2K": { zh: "镜像中心", en: "Images" },
  "overview.bannerCap2V": { zh: "可自定义构建镜像", en: "Preset & BuildKit" },
  "overview.bannerCap3K": { zh: "存储", en: "Storage" },
  "overview.bannerCap3V": { zh: "并行卷 / 云盘 / 对象挂载", en: "SharedVolume / Disk / S3" },
  "overview.bannerCap4K": { zh: "日志", en: "Logs" },
  "overview.bannerCap4V": { zh: "实时容器日志流", en: "Live Pod Logs (:logs)" },
  "overview.bannerCap5K": { zh: "监控", en: "Metrics" },
  "overview.bannerCap5V": { zh: "边缘 STS 高级监控", en: "Edge STS Prometheus/VM" },
  "overview.bannerTitleL1": {
    zh: "如需更丰富能力可前往全局配置（单集群模式）",
    en: "Configure API server credentials and SSH keys in Global Config",
  },
  "overview.bannerItems": {
    zh: "已启用：CRD 生命周期 · Kueue 资源组与队列 · 实时容器日志 (:logs) · 离散库存 (/v1/inventory) · 边缘监控直连 (STS)",
    en: "Active: CRD lifecycle · Kueue resource groups & queues · Live pod logs (:logs) · Startable inventory · Edge STS observability",
  },
  "overview.goGlobalConfig": { zh: "前往配置", en: "Configure" },
  "overview.quickStartTitle": { zh: "快速入门", en: "Quick Start" },
  "overview.deepUseTitle": { zh: "深度使用", en: "Advanced" },
  "overview.quickStartSub": { zh: "零门槛体验完整模型生命周期", en: "Launch core AI workflows end-to-end" },

  // Hero Tab 1: Quick Start 3 Cards
  "overview.cardDevSpeed": { zh: "1 分钟可开发", en: "Dev in 1 min" },
  "overview.cardDevShortTitle": { zh: "开发机", en: "DevBoxes" },
  "overview.cardDevShortSub": { zh: "可快速拉起开发环境进行在线编译", en: "Spin up GPU workstations for interactive coding" },
  "overview.cardDevKicker": { zh: "交互式容器开发", en: "Interactive Dev" },
  "overview.cardDevTitle": { zh: "快速拉起开发环境 ｜ 支持在线调试", en: "Instant GPU DevBoxes ｜ Direct SSH Debugging" },
  "overview.cardDevDesc": {
    zh: "提供丰富的预置框架镜像与共享存储挂载方案，可快速拉起开发环境进行在线编译、调试代码并一键归档自定义镜像。",
    en: "Pre-configured AI images, persistent system disks, shared volume mounts, and one-click container image snapshot commit.",
  },
  "overview.cardDevCta": { zh: "一键开发", en: "Launch DevBox" },

  "overview.cardTrainSpeed": { zh: "30 秒可训练", en: "Train in 30s" },
  "overview.cardTrainShortTitle": { zh: "训练任务", en: "Training Jobs" },
  "overview.cardTrainShortSub": { zh: "通过表单配置，快速开启模型训练", en: "Submit distributed training jobs via guided forms" },
  "overview.cardTrainKicker": { zh: "分布式 GPU 训练", en: "Distributed Training" },
  "overview.cardTrainTitle": { zh: "预置多种训练配置 ｜ 加速分布式训练", en: "Multi-Framework Distributed Training ｜ Kueue Queues" },
  "overview.cardTrainDesc": {
    zh: "内置 Torchrun / DDP / Ray / MPI 分布式训练框架，支持 RDMA 高速互联、Kueue 队列弹性借用与实时容器日志流查看。",
    en: "Run Torchrun, DDP, Ray, or MPI jobs across RDMA resource groups with Kueue quota borrowing and live pod log streaming.",
  },
  "overview.cardTrainCta": { zh: "一键训练", en: "Submit Job" },

  "overview.cardInferSpeed": { zh: "3 分钟可请求", en: "Serve in 3 min" },
  "overview.cardInferShortTitle": { zh: "推理服务", en: "Inference Services" },
  "overview.cardInferShortSub": { zh: "基于预置配置，一键流畅部署模型", en: "Deploy scalable model endpoints with rollouts" },
  "overview.cardInferKicker": { zh: "模型推理部署", en: "Model Serving" },
  "overview.cardInferTitle": { zh: "预置主流推理引擎 ｜ 快速弹性部署", en: "Production Model Serving ｜ Canary & Scaling" },
  "overview.cardInferDesc": {
    zh: "兼容 vLLM / SGLang / TRT-LLM 等高性能推理镜像，支持多副本弹性扩缩容、滚动升级与金丝雀流量灰度发布。",
    en: "Serve LLMs with vLLM, SGLang, or TensorRT-LLM images, replica scaling, rolling updates, and canary rollouts.",
  },
  "overview.cardInferCta": { zh: "一键部署", en: "Deploy Service" },

  // Hero Tab 2: Deep Use 3 Cards
  "overview.deepRlSpeed": { zh: "三角色协同", en: "3-Role RL" },
  "overview.deepRlShortTitle": { zh: "强化学习 (RLJob)", en: "RL Training" },
  "overview.deepRlShortSub": { zh: "Rollout · 环境 · Trainer 闭环后训练", en: "Coordinated Rollout, Env & Trainer RL loops" },
  "overview.deepRlTitle": { zh: "GRPO / PPO / Agentic ｜ 强化学习闭环", en: "GRPO / PPO / Agentic ｜ Coordinated RL" },
  "overview.deepRlDesc": {
    zh: "原生编排 Rollout 采样、隔离沙箱环境与分布式 Trainer 权重同步，面向大模型推理对齐与智能体后训练场景。",
    en: "Orchestrate Rollout workers, isolated Sandbox environments, and Trainer nodes with automated weight synchronization.",
  },
  "overview.deepRlCta": { zh: "创建实验", en: "Open RL Jobs" },

  "overview.deepSbxSpeed": { zh: "毫秒级分配", en: "Sub-second Claim" },
  "overview.deepSbxShortTitle": { zh: "AI 沙箱温池", en: "AI Sandboxes" },
  "overview.deepSbxShortSub": { zh: "预热隔离容器池，支持命令执行与释放", en: "Pre-warmed gVisor/Kata pools with instant exec" },
  "overview.deepSbxTitle": { zh: "高密预热沙箱池 ｜ 安全代码执行与评测", en: "Warm Sandbox Pools ｜ Safe Code Execution" },
  "overview.deepSbxDesc": {
    zh: "基于 gVisor / Kata 强隔离运行时维护常驻热池，支持高并发毫秒级申请（SandboxClaim）、在线命令调试与自动回收。",
    en: "Maintain warm gVisor/Kata sandbox pools for instant agent tool execution, interactive command debugging, and TTL release.",
  },
  "overview.deepSbxCta": { zh: "申请沙箱", en: "Claim Sandbox" },

  "overview.deepAssetSpeed": { zh: "全链路闭环", en: "Full Lifecycle" },
  "overview.deepAssetShortTitle": { zh: "镜像中心与构建", en: "Image Center & Builds" },
  "overview.deepAssetShortSub": { zh: "预置镜像、私有仓库与 BuildKit 在线构建", en: "Preset images, private repos & BuildKit pipelines" },
  "overview.deepAssetTitle": { zh: "在线镜像构建 ｜ 私有仓库与快照归档", en: "Container Image Builds ｜ Snapshots & Registries" },
  "overview.deepAssetDesc": {
    zh: "支持 Git Dockerfile 在线构建、开发机环境一键快照导出与私有镜像仓库统一管理，快速沉淀可复用的训练与推理环境。",
    en: "Build images via BuildKit, snapshot DevBoxes into reusable containers, and manage private registries in one place.",
  },
  "overview.deepAssetCta": { zh: "进入镜像中心", en: "Open Images" },

  "overview.deepQueueSpeed": { zh: "配额治理", en: "Fair Scheduling" },
  "overview.deepQueueShortTitle": { zh: "队列与配额调度", en: "Queues & Quotas" },
  "overview.deepQueueShortSub": { zh: "Kueue 队列保障卡数与弹性借用", en: "Kueue guaranteed GPUs & cohort borrowing" },
  "overview.deepQueueTitle": { zh: "Kueue 调度队列 ｜ 保障卡数与弹性借用", en: "Kueue Scheduling Queues ｜ Guaranteed & Burst" },
  "overview.deepQueueDesc": {
    zh: "通过工作空间队列管理 GPU 保障配额、弹性借用上限与优先级抢占策略，提升集群整体算力利用率。",
    en: "Manage workspace GPU quotas, burst borrowing cohorts, and priority scheduling to maximize cluster utilization.",
  },
  "overview.deepQueueCta": { zh: "管理队列", en: "Manage Queues" },

  "overview.deepDataSpeed": { zh: "高速挂载", en: "Shared Assets" },
  "overview.deepDataShortTitle": { zh: "模型与共享存储", en: "Models & Storage" },
  "overview.deepDataShortSub": { zh: "模型版本管理、并行文件存储与对象挂载", en: "Model versions, shared volumes & S3 mounts" },
  "overview.deepDataTitle": { zh: "模型仓库与存储 ｜ 多任务高效共享数据", en: "Model Registry & Storage ｜ High-Throughput Mounts" },
  "overview.deepDataDesc": {
    zh: "统一管理模型版本、数据集、共享文件存储与对象存储挂载，支持跨开发机、训练任务和推理服务零拷贝复用。",
    en: "Organize model versions, datasets, parallel volumes, and object storage mounts shared across DevBoxes, training, and serving.",
  },
  "overview.deepDataCta": { zh: "浏览模型仓库", en: "Open Models" },

  "overview.viewDetail": { zh: "查看详情", en: "View list" },
  "overview.quickGuide": { zh: "快速指引", en: "Quick Guides" },
  "overview.bestPractices": { zh: "算力与负载实时看板", en: "Live Capacity & Workloads" },
  "overview.platformNotes": { zh: "平台分层动态与边界", en: "Architecture & Layer Status" },
  "overview.l1Subtitle": {
    zh: "单集群 {cluster} · 资源组容量、可启动规格槽位与实时工作负载",
    en: "Cluster {cluster} · resource group capacity, startable flavor slots, and live workloads",
  },
  "overview.quickActions": { zh: "实验与高频工作台", en: "Experiments & Workbench" },
  "overview.qaDevBox": { zh: "开发机", en: "DevBox" },
  "overview.qaDevBoxSub": { zh: "交互式容器开发与 SSH 接入", en: "Interactive GPU container & SSH" },
  "overview.qaTrain": { zh: "训练任务", en: "Training Job" },
  "overview.qaTrainSub": { zh: "分布式 PyTorch / Ray / MPI 训练", en: "Distributed PyTorch / Ray / MPI" },
  "overview.qaInfer": { zh: "推理服务", en: "Inference Service" },
  "overview.qaInferSub": { zh: "多副本推理、扩缩容与金丝雀发布", en: "Replica scaling & canary rollouts" },
  "overview.qaRl": { zh: "强化学习", en: "RL Jobs" },
  "overview.qaRlSub": { zh: "GRPO / PPO / Agentic 三角色协同训练", en: "GRPO / PPO / Agentic 3-role RL" },
  "overview.qaImage": { zh: "镜像中心", en: "Image Center" },
  "overview.qaImageSub": { zh: "预置镜像、私有仓库与 BuildKit 构建", en: "Preset images, repos & BuildKit" },
  "overview.qaSandbox": { zh: "AI 沙箱", en: "AI Sandboxes" },
  "overview.qaSandboxSub": { zh: "毫秒级温池申请、命令调试与释放", en: "Warm pool claims & isolated exec" },
  "overview.qaQueues": { zh: "队列管理", en: "Queues" },
  "overview.qaQueuesSub": { zh: "Kueue 队列配额与借用策略", en: "Kueue queue quotas & borrowing" },
  "overview.kpiGpu": { zh: "资源组 GPU 容量", en: "GPU Capacity" },
  "overview.kpiNodes": { zh: "资源组节点", en: "Resource Group Nodes" },
  "overview.kpiWorkloads": { zh: "活跃工作负载", en: "Active Workloads" },
  "overview.kpiPods": { zh: "运行中 Pods", en: "Running Pods" },
  "overview.kpiStartable": { zh: "可启动规格槽位", en: "Startable Slots" },
  "overview.sectionPools": { zh: "资源组与可启动规格槽位", en: "Resource Groups & Startable Slots" },
  "overview.sectionInventory": { zh: "可启动算力库存（/v1/inventory）", en: "Startable Inventory (/v1/inventory)" },
  "overview.sectionWorkloads": { zh: "活跃工作负载快照", en: "Active Workloads" },
  "overview.viewAll": { zh: "查看全部", en: "View all" },
  "overview.noPools": { zh: "暂无资源组数据", en: "No resource groups configured" },
  "overview.noPoolsBody": {
    zh: "超级管理员可在「资源组」页面创建 ResourcePool 并关联节点标签与实例规格。",
    en: "A Super Admin can register ResourcePools and InstanceTypes under Resource Groups.",
  },
  "overview.noWorkloads": { zh: "暂无工作负载数据", en: "No active workloads in current scope" },
  "overview.noWorkloadsBody": {
    zh: "可通过上方快速入门卡片创建开发机、训练任务或推理服务。",
    en: "Use the Quick Start cards above to launch a DevBox, Training Job, or Inference Service.",
  },
  "overview.selectWsHint": {
    zh: "请在左侧边栏选择一个工作空间以查看该空间的开发机、训练与推理负载。",
    en: "Select a workspace in the sidebar to inspect its DevBoxes, Training Jobs, and Inference Services.",
  },
  "overview.startableSlots": { zh: "可启动规格", en: "Startable" },
  "overview.boundaryNote": {
    zh: "kp-apiserver 同时支持私有化部署（内置控制台、多租户/工作空间/用户管理及按规格定价使用统计）与无头 REST API 输出（供外部公有云平台对接）；原始物理计量流水不含商业计费。",
    en: "kp-apiserver supports private deployment (console, workspace/user management, per-spec pricing & usage stats) and headless API delivery for external billing platforms; raw metering outbox stays pricing-free.",
  },
  "overview.viewCapabilities": { zh: "查看全局配置", en: "Open Global Config" },

  // Empty State & Pagination (Volcengine MLP standard)
  "empty.noData": { zh: "暂无数据", en: "No data" },
  "empty.tryFollowing": { zh: "您可尝试以下操作：", en: "You can try the following:" },
  "empty.tipSwitchAll": { zh: "切换筛选条件至「全部」或清空搜索关键词查看所有数据", en: "Switch filter to All or clear search keywords to view all records" },
  "empty.tipCheckScope": {
    zh: "检查左侧边栏选择的工作空间范围是否符合预期",
    en: "Verify that the selected Workspace in the sidebar matches your expected scope",
  },
  "empty.tipCreateFirst": { zh: "点击左上角「创建{label}」按钮新建首条资源记录", en: 'Click "Create {label}" at top-left to create your first resource' },
  "page.total": { zh: "共 {n} 条", en: "Total {n}" },
  "page.perPage": { zh: "{n} 条/页", en: "{n} / page" },

  // Theme & Language
  "theme.label": { zh: "主题外观", en: "Appearance" },
  "theme.system": { zh: "跟随系统", en: "System" },
  "theme.light": { zh: "浅色模式", en: "Light" },
  "theme.dark": { zh: "深色模式", en: "Dark" },
  "theme.toast": { zh: "外观已切换：{mode}", en: "Appearance: {mode}" },
  "theme.tip.system": { zh: "主题：跟随系统（点击切至浅色）", en: "Theme: System (click for Light)" },
  "theme.tip.light": { zh: "主题：浅色（点击切至深色）", en: "Theme: Light (click for Dark)" },
  "theme.tip.dark": { zh: "主题：深色（点击跟随系统）", en: "Theme: Dark (click for System)" },

  "lang.label": { zh: "界面语言", en: "Language" },
  "lang.auto": { zh: "自动", en: "Auto" },
  "lang.autoLong": { zh: "跟随本地语言", en: "Auto (System)" },
  "lang.zh": { zh: "中文", en: "中文" },
  "lang.en": { zh: "English", en: "English" },
  "lang.toast": { zh: "语言已切换：{mode}", en: "Language: {mode}" },
  "lang.tip.auto": {
    zh: "语言：跟随本地（当前中文，点击切换）",
    en: "Language: Auto (English, click to switch)",
  },
  "lang.tip.zh": { zh: "语言：简体中文（点击切至 English）", en: "Language: Chinese (click for English)" },
  "lang.tip.en": { zh: "语言：English（点击跟随系统）", en: "Language: English (click for Auto)" },

  // Auth / Sign-in
  "auth.title": { zh: "登录机器学习平台控制台", en: "Sign in to ML Platform Console" },
  "auth.settingsTitle": { zh: "集群设置", en: "Cluster Settings" },
  "auth.signIn": { zh: "验证并登录", en: "Verify & Sign in" },
  "auth.signingIn": { zh: "正在验证凭证…", en: "Verifying credential…" },
  "auth.signOut": { zh: "退出登录", en: "Sign out" },
  "auth.ledeStandalone": {
    zh: "通过 KubePort 无状态语义网关统一管理集群 {cluster} 的工作空间与 AI 负载。",
    en: "Manage compute cluster {cluster} through the stateless KubePort API gateway.",
  },
  "auth.rejectedMsg": {
    zh: "当前保存的 Workspace Token 或 API Key 已被拒绝（HTTP 401）。",
    en: "Your saved Workspace token or API key was rejected (HTTP 401).",
  },
  "auth.rejectedHint": {
    zh: "Token 可能已到期或账号已被挂起/轮换，请在下方导入新的 Workspace Kubeconfig / Token。",
    en: "The token may have expired or its ServiceAccount UID was rotated. Import a fresh Workspace kubeconfig or token below.",
  },
  "auth.subStandalone": {
    zh: "集群 {cluster} · 需要身份认证",
    en: "Cluster {cluster} · authentication required",
  },
  "auth.account": { zh: "Workspace 凭证", en: "Workspace credential" },
  "auth.password": { zh: "Bearer Token", en: "Bearer token" },
  "auth.tabAccount": { zh: "Workspace 凭证", en: "Workspace Token" },
  "auth.tabApiKey": { zh: "API Key", en: "API Key" },
  "auth.ssoBtn": { zh: "使用企业单点登录 (OIDC SSO)", en: "Sign in with OIDC SSO" },
  "auth.oidcError": { zh: "单点登录失败", en: "OIDC sign-in failed" },
  "auth.orAccount": { zh: "或导入 Workspace Token / Kubeconfig", en: "or paste a Workspace token / kubeconfig" },
  "auth.signedInAs": { zh: "已登录：{principal}", en: "signed in as {principal}" },
  "auth.openConsole": { zh: "进入控制台", en: "Open cluster console" },
  "auth.clearExpired": { zh: "清除过期凭证", en: "Clear expired credential" },
  "auth.expiredBadge": {
    zh: "保存的凭证已过期或无效，请重新导入",
    en: "saved credential expired or invalid — import a fresh token",
  },
  "auth.enterAccountErr": {
    zh: "请粘贴或上传有效的 Workspace Kubeconfig / Bearer Token",
    en: "Paste or upload a valid Workspace kubeconfig or Bearer token",
  },
  "auth.switchAccount": { zh: "切换账号", en: "Switch Account" },
  "auth.addAccount": { zh: "导入其他账号凭证", en: "Import / switch another credential" },
  "auth.addAccountTitle": { zh: "导入或切换账号凭证", en: "Import or Switch Credential" },
  "auth.addAccountSub": {
    zh: "支持直接粘贴或上传 kubectl ws 签发的 kubeconfig、ServiceAccount Token 或静态 API Key，已有凭证将保留便于在侧边栏一键切换不同角色。",
    en: "Paste or upload a kubeconfig from kubectl ws, a ServiceAccount token, or a static API key. Saved credentials remain available for one-click role switching.",
  },
  "auth.savedAccounts": { zh: "已保存凭证", en: "Saved credentials" },
  "auth.currentAccount": { zh: "当前账号", en: "Current account" },
  "auth.switchedToast": { zh: "已切换账号：{principal}", en: "Switched account: {principal}" },
  "auth.removedToast": { zh: "已移除保存的凭证：{principal}", en: "Removed saved credential: {principal}" },
  "auth.removeSaved": { zh: "移除保存的凭证", en: "Remove saved credential" },
  "auth.expiredShort": { zh: "已失效", en: "Expired" },
  "auth.sessionInvalidPrompt": {
    zh: "账号 {principal} 的 Workspace Token 已过期或已吊销，请重新签发并导入新凭证。",
    en: "Workspace token for {principal} expired or was revoked — mint and import a new token.",
  },
  "auth.apiKeyInvalidPrompt": {
    zh: "账号 {principal} 保存的 API Key 已被拒绝，请重新输入有效凭证。",
    en: "Saved API key for {principal} was rejected — enter a valid credential.",
  },
  "auth.signOutCurrent": { zh: "退出当前账号", en: "Sign out" },

  // Common actions & filters
  "common.all": { zh: "全部", en: "All" },
  "common.clusterScope": { zh: "集群范围", en: "Cluster Scope" },
  "common.active": { zh: "运行中", en: "Active" },
  "common.pending": { zh: "等待中", en: "Pending" },
  "common.failed": { zh: "异常", en: "Failed" },
  "common.suspended": { zh: "已挂起", en: "Suspended" },
  "common.ready": { zh: "就绪", en: "Ready" },
  "common.refresh": { zh: "刷新", en: "Refresh" },
  "common.create": { zh: "创建", en: "Create" },
  "common.open": { zh: "进入空间", en: "Open" },
  "common.manage": { zh: "详情", en: "Manage" },
  "common.inspect": { zh: "查看", en: "Inspect" },
  "common.edit": { zh: "编辑", en: "Edit" },
  "common.delete": { zh: "删除", en: "Delete" },
  "common.confirm": { zh: "确定", en: "Confirm" },
  "common.save": { zh: "保存", en: "Save" },
  "common.clear": { zh: "重置筛选", en: "Reset" },
  "common.add": { zh: "添加", en: "Add" },
  "common.remove": { zh: "移除", en: "Remove" },
  "common.close": { zh: "关闭", en: "Close" },
  "common.cancel": { zh: "取消", en: "Cancel" },
  "common.copy": { zh: "复制", en: "Copy" },
  "common.suspend": { zh: "挂起", en: "Suspend" },
  "common.resume": { zh: "恢复", en: "Resume" },
  "common.name": { zh: "名称", en: "Name" },
  "common.displayName": { zh: "显示名称", en: "Display name" },
  "common.status": { zh: "状态", en: "Status" },
  "common.age": { zh: "创建时间", en: "Created" },
  "common.actions": { zh: "操作", en: "Actions" },
  "common.search": { zh: "输入名称以搜索", en: "Enter name to search" },
  "common.readOnly": { zh: "只读权限", en: "Read-only" },
  "common.yes": { zh: "是", en: "yes" },
  "common.no": { zh: "否", en: "no" },

  // Users Management View
  "users.title": { zh: "用户管理", en: "Users" },
  "users.superAdminHint": {
    zh: "超级管理员可管理全平台用户（超级管理员与普通用户），创建的账号可直接通过账号密码登录控制台与 API。",
    en: "Super Admins manage platform users (platform_admin, user). Created accounts can sign in immediately.",
  },
  "users.noPermissionTitle": { zh: "需要管理员权限", en: "Administrator access required" },
  "users.noPermissionBody": {
    zh: "当前身份（{role}）无法管理用户，请联系平台管理员。",
    en: "Your current role ({role}) cannot manage users. Contact a Platform Admin.",
  },
  "users.backToWorkloads": { zh: "返回开发机列表", en: "Back to DevBoxes" },
  "users.metricTotal": { zh: "用户总数", en: "Total users" },
  "users.metricActive": { zh: "已启用", en: "Active" },
  "users.metricDisabled": { zh: "已禁用", en: "Disabled" },
  "users.metricAdmins": { zh: "管理员账号", en: "Admins" },
  "users.statusActive": { zh: "已启用", en: "Active" },
  "users.statusDisabled": { zh: "已禁用", en: "Disabled" },
  "users.newBtn": { zh: "创建用户", en: "Create User" },
  "users.search": { zh: "输入用户名、邮箱或工作空间以搜索", en: "Search username, email, workspace…" },
  "users.colUser": { zh: "用户", en: "User" },
  "users.colRole": { zh: "角色", en: "Role" },
  "users.colWorkspaces": { zh: "所属工作空间", en: "Workspaces" },
  "users.enableBtn": { zh: "启用", en: "Enable" },
  "users.disableBtn": { zh: "禁用", en: "Disable" },
  "users.resetPasswordBtn": { zh: "重置密码", en: "Reset Password" },
  "users.createTitle": { zh: "创建用户", en: "Create User" },
  "users.editTitle": { zh: "编辑用户", en: "Edit User" },
  "users.createSub": {
    zh: "创建并持久化平台用户账号，密码使用 bcrypt 加密存储且即时生效。",
    en: "Persists a managed user account with bcrypt-hashed password, active immediately.",
  },
  "users.basicSection": { zh: "基础账号信息", en: "Account Information" },
  "users.roleSection": { zh: "平台角色", en: "Platform Role" },
  "users.workspaceManagedHint": {
    zh: "普通用户的工作空间归属与空间内角色（所有者 / 管理员 / 成员 / 只读），请在「工作空间 → 成员管理」中配置。",
    en: "Assign workspaces and per-workspace roles (owner/admin/member/viewer) under Workspaces → Members.",
  },
  "users.securitySection": { zh: "登录凭证", en: "Credentials" },
  "users.usernameLabel": { zh: "登录账号 (Username)", en: "Username" },
  "users.usernameHint": {
    zh: "建议使用简洁的英文用户名（如 alice、zhangsan），支持字母、数字及 . _ - @",
    en: "Use a concise username (e.g. alice, zhangsan); letters, digits, and . _ - @ are supported",
  },
  "users.emailLabel": { zh: "邮箱（可选）", en: "Email (optional)" },
  "users.workspacesLabel": { zh: "授权工作空间", en: "Authorized Workspaces" },
  "users.workspacesHint": { zh: "点击选择该用户可访问的工作空间，或留空后由工作空间管理员邀请加入。", en: "Select workspaces this user can access, or leave empty to invite them from a workspace later." },
  "users.passwordLabel": { zh: "初始密码（至少 8 位）", en: "Initial Password (min 8 chars)" },
  "users.passwordOptionalLabel": { zh: "重置密码（留空则保持不变）", en: "New Password (leave blank to keep)" },
  "users.newPasswordLabel": { zh: "新密码（至少 8 位）", en: "New Password (min 8 chars)" },
  "users.passwordPlaceholder": { zh: "请输入至少 8 位密码", en: "At least 8 characters" },
  "users.errUsernameRequired": { zh: "请输入登录账号", en: "Username is required" },
  "users.errPasswordMin": { zh: "密码长度不能少于 8 位", en: "Password must be at least 8 characters" },
  "users.savedToast": { zh: "已保存用户 {name}", en: "Saved user {name}" },
  "users.deletedToast": { zh: "已删除用户 {name}", en: "Deleted user {name}" },
  "users.enabledToast": { zh: "已启用用户 {name}", en: "Enabled user {name}" },
  "users.disabledToast": { zh: "已禁用用户 {name}", en: "Disabled user {name}" },
  "users.resetPasswordToast": { zh: "已重置用户 {name} 的密码", en: "Reset password for {name}" },
  "users.confirmDelete": { zh: "确认删除用户「{name}」？此操作不可撤销。", en: 'Delete user "{name}"? This cannot be undone.' },
  "users.emptyBody": {
    zh: "点击左上角「创建用户」添加平台管理员或普通研发成员。",
    en: "Click Create User to add Platform Admins or workspace members.",
  },
  "users.emptyMatchBody": {
    zh: "请尝试清空搜索关键词或切换筛选条件。",
    en: "Try clearing search keywords or switching filters.",
  },

  // Workspaces View
  "ws.title": { zh: "工作空间列表", en: "Workspaces" },
  "ws.subtitle": {
    zh: "共 {n} 个工作空间 · 隔离命名空间、配额与资源组",
    en: "{n} workspaces · isolate namespaces, quotas, and resource groups",
  },
  "ws.subtitleTenant": {
    zh: "租户 {tenant} 下共 {n} 个工作空间 · 管理配额与资源组",
    en: "{n} workspaces in tenant {tenant} · manage quotas and resource groups",
  },
  "ws.detailSub": {
    zh: "命名空间资源概览与配额策略管理",
    en: "Namespace resource overview and quota policy",
  },
  "ws.detailSubAdmin": {
    zh: "工作空间视图 · 管理基础信息与网络策略",
    en: "Workspace view · manage workspace profile and network policy",
  },
  "ws.detailSubReadonly": {
    zh: "当前工作空间实时对象统计与只读配置摘要",
    en: "Live object counts and read-only policy summary for this workspace",
  },
  "ws.kpiMembers": { zh: "空间成员", en: "Members" },
  "ws.kpiResources": { zh: "命名空间资源", en: "Namespace Resources" },
  "ws.kpiPools": { zh: "授权资源组", en: "Resource Pools" },
  "ws.kpiQuota": { zh: "配额上限", en: "Quota Limits" },
  "ws.resourcesCard": { zh: "命名空间资源分布", en: "Namespace Resources" },
  "ws.resourcesEmpty": { zh: "当前工作空间下暂无活跃资源对象", en: "No active resources in this workspace yet" },
  "ws.pickUserOption": { zh: "选择系统已有用户…", en: "Select an existing user…" },
  "ws.manualUserOption": { zh: "手动输入其他账号…", en: "Enter another account manually…" },
  "ws.noCandidateUsers": { zh: "暂无可添加的系统用户，可手动输入账号", en: "No other system users available — enter manually" },
  "ws.roleOwner": { zh: "所有者 (owner)", en: "Owner" },
  "ws.roleAdmin": { zh: "管理员 (admin)", en: "Admin" },
  "ws.roleMember": { zh: "成员 (member)", en: "Member" },
  "ws.roleViewer": { zh: "只读 (viewer)", en: "Viewer" },
  "ws.quotaPlatformNote": {
    zh: "资源组白名单、存储池与配额上限由平台管理员统一管控。",
    en: "Resource pools, storage pools, and quota ceilings are governed by Platform Admins.",
  },
  "ws.saveProfileBtn": { zh: "保存基础信息", en: "Save profile" },
  "ws.colStoragePools": { zh: "授权存储池", en: "Storage pools" },
  "ws.colMaxStorage": { zh: "存储容量上限 (GiB)", en: "Max storage (GiB)" },
  "ws.colMaxPods": { zh: "最大 Pod 数", en: "Max pods" },
  "ws.unlimited": { zh: "不限制", en: "Unlimited" },
  "ws.allBtn": { zh: "工作空间列表", en: "Workspaces" },
  "ws.newBtn": { zh: "创建工作空间", en: "Create Workspace" },
  "ws.search": { zh: "输入工作空间名称以搜索", en: "Enter workspace name to search" },
  "ws.colTenant": { zh: "调度队列", en: "Queues" },
  "ws.colPools": { zh: "授权资源组", en: "Resource Groups" },
  "ws.colMembers": { zh: "成员数", en: "Members" },
  "ws.emptyTitle": { zh: "暂无数据", en: "No data" },
  "ws.emptyMatch": { zh: "暂无匹配工作空间", en: "No matching workspaces" },
  "ws.emptyBodyAdmin": {
    zh: "点击左上角「创建工作空间」隔离命名空间与算力配额。",
    en: "Create a workspace to isolate namespaces, quotas, and workloads.",
  },
  "ws.emptyBodyUser": {
    zh: "当前账号尚未分配工作空间，请联系平台管理员将您加入工作空间。",
    en: "No workspaces are assigned to your account yet. Contact your Platform Admin.",
  },
  "ws.switchedToast": { zh: "已切换工作空间：{name}", en: "Workspace scope: {name}" },
  "ws.allSwitchedToast": { zh: "已切换至全部工作空间", en: "Switched scope to all workspaces" },
  "ws.policyTitle": { zh: "成员授权与配额策略", en: "Members & Quota Policy" },
  "ws.policyLede": {
    zh: "管理集群 {cluster} 上的 Workspace 声明式策略，保存后通过 Server-Side Apply 实时生效。",
    en: "Workspace CRD on {cluster}. Saved via Server-Side Apply under your authenticated identity.",
  },
  "ws.membersCard": { zh: "空间成员管理", en: "Workspace Members" },
  "ws.quotasCard": { zh: "配额上限与关联资源组", en: "Quotas & Resource Pools" },
  "ws.addMember": { zh: "邀请成员账号", en: "Invite member" },
  "ws.memberRole": { zh: "角色权限", en: "Role" },
  "ws.inviteBtn": { zh: "添加成员", en: "Add member" },
  "ws.saveQuotasBtn": { zh: "保存配额与资源池", en: "Save quotas & pools" },
  "ws.suspendBtn": { zh: "挂起工作空间", en: "Suspend workspace" },
  "ws.resumeBtn": { zh: "恢复工作空间", en: "Resume workspace" },
  "ws.deleteBtn": { zh: "删除工作空间", en: "Delete workspace" },

  // Cluster / Resource Manager
  "cluster.newResource": { zh: "创建{label}", en: "Create {label}" },
  "cluster.searchPlaceholder": { zh: "输入{label}名称以搜索", en: "Enter {label} name to search" },
  "cluster.allWsTag": { zh: "全部工作空间", en: "all workspaces" },
  "cluster.wsRequiredTitle": { zh: "请先选择工作空间", en: "Select a workspace" },
  "cluster.wsRequiredBody": {
    zh: "请在左侧边栏选择一个工作空间以查看和管理该空间下的命名空间级资源。",
    en: "Choose a workspace in the sidebar to view and manage namespaced resources.",
  },
  "cluster.emptyTitle": { zh: "暂无数据", en: "No data" },
  "cluster.emptyMatch": { zh: "暂无数据", en: "No matching {label}" },
  "cluster.emptyScopeHint": {
    zh: "当前工作空间「{ws}」下暂无记录，可点击左上角按钮创建。",
    en: 'No items in workspace "{ws}" yet. Click Create at top-left to add one.',
  },
  "cluster.emptyClusterHint": {
    zh: "当前作用域下暂无记录，可点击左上角按钮创建。",
    en: "No items in the current scope yet. Click Create at top-left to add one.",
  },
  "cluster.statusShowing": {
    zh: "显示 {shown} / {total} 项 {label}",
    en: "Showing {shown} of {total} {label}",
  },
  "cluster.scopeAll": { zh: "全部工作空间", en: "All workspaces" },
  "cluster.scopeCluster": { zh: "集群级资源", en: "Cluster-scoped" },
  "cluster.scopeWs": { zh: "空间: {ws}", en: "Workspace: {ws}" },
  "common.namespace": { zh: "所属工作空间", en: "Workspace" },
  "common.logs": { zh: "日志", en: "Logs" },
  "common.debug": { zh: "在线调试", en: "Debug" },

  // Drawers (Create & Inspect)
  "drawer.basicInfo": { zh: "基本信息", en: "Basic information" },
  "drawer.configInfo": { zh: "参数配置", en: "Configuration" },
  "drawer.nameInvalid": {
    zh: "名称需为 1–63 位小写字母、数字或短横线，且以字母或数字开头和结尾。",
    en: "Use 1–63 lowercase letters, digits or '-', starting and ending with a letter or digit.",
  },
  "drawer.lookupEmpty": {
    zh: "当前工作空间暂无可选项，可直接输入名称。",
    en: "Nothing to choose from yet — type a name directly.",
  },
  "drawer.optionSelect": { zh: "请选择", en: "— select —" },
  "drawer.optionNone": { zh: "不设置", en: "— none —" },
  "drawer.createFailed": { zh: "创建 {kind} 失败", en: "Could not create {kind}." },
  "drawer.createdToast": { zh: "已创建 {kind} {name}", en: "Created {kind} {name}" },
  "drawer.tabOverview": { zh: "概览与操作", en: "Overview & Actions" },
  "drawer.tabOverviewReadonly": { zh: "资源概览", en: "Overview" },
  "drawer.tabEdit": { zh: "编辑 JSON", en: "Edit JSON" },
  "drawer.tabLogs": { zh: "实时日志", en: "Logs" },
  "drawer.copyJson": { zh: "复制 JSON", en: "Copy JSON" },
  "drawer.copyCli": { zh: "复制 CLI", en: "Copy CLI" },
  "drawer.submitCreate": { zh: "立即创建", en: "Create" },
  "drawer.saveChanges": { zh: "保存变更", en: "Save changes" },
  "drawer.submitting": { zh: "正在提交…", en: "Submitting…" },
  "drawer.reset": { zh: "重置", en: "Reset" },
  "drawer.actionsTitle": { zh: "生命周期操作", en: "Lifecycle Actions" },
  "drawer.conditionsTitle": { zh: "状态条件 (Conditions)", en: "Conditions" },

  // Metering & Instance Spec Pricing
  "metering.title": { zh: "用量统计", en: "Usage Statistics" },
  "metering.tabUsage": { zh: "使用情况统计", en: "Usage Statistics" },
  "metering.tabPricing": { zh: "实例规格与定价", en: "Instance Specs & Pricing" },
  "pricing.noPermissionTitle": { zh: "需要超级管理员权限", en: "Super Admin access required" },
  "pricing.noPermissionBody": {
    zh: "实例规格与定价属于集群范围资源，当前身份（{role}）无权管理，请联系平台超级管理员。",
    en: "Instance specs and pricing are cluster-scoped resources. Your current role ({role}) cannot manage them.",
  },
  "metering.today": { zh: "今天", en: "Today" },
  "metering.from": { zh: "开始时间", en: "From" },
  "metering.to": { zh: "结束时间", en: "To" },
  "metering.metric": { zh: "计量指标", en: "Metric" },
  "metering.colInstanceType": { zh: "实例规格", en: "Instance Type" },
  "metering.needNamespaceTitle": { zh: "请先选择工作空间", en: "Select a workspace first" },
  "metering.needNamespaceBody": {
    zh: "用量是按 Kubernetes 命名空间（工作空间）聚合的，请先在左上角选择一个工作空间。",
    en: "Usage is aggregated per Kubernetes namespace (workspace). Pick one from the workspace selector first.",
  },
  "metering.7d": { zh: "近 7 天", en: "7D" },
  "metering.30d": { zh: "近 30 天", en: "30D" },
  "metering.mtd": { zh: "本月至今", en: "MTD" },
  "metering.records": { zh: "查看原始计量流水", en: "Raw Usage Records" },
  "metering.noRecordsTitle": { zh: "暂无数据", en: "No data" },
  "metering.noRecordsBody": {
    zh: "所选时间窗口与工作空间下未产生任何资源消耗记录。",
    en: "No metered workload consumption was recorded during this period.",
  },
  "metering.bySpecTitle": { zh: "按实例规格统计与费用估算", en: "Per-Spec Usage & Cost Breakdown" },
  "metering.bySpecHint": {
    zh: "匹配规则优先级：规格+资源池 > 规格 > 默认通配 (*)",
    en: "Match precedence: spec+pool > spec > wildcard (*)",
  },
  "metering.colQuantity": { zh: "消耗量", en: "Quantity" },
  "metering.colEstCost": { zh: "估算费用", en: "Estimated Cost" },
  "metering.colCluster": { zh: "集群标识", en: "Cluster" },
  "metering.colRecords": { zh: "切片记录数", en: "Records" },
  "metering.colUsage": { zh: "集群用量与估算费用汇总", en: "Cluster Usage & Cost Summary" },

  // Unified Instance Specs & Reference Pricing (Platform Admin)
  "pricing.hint": {
    zh: "底层 Operator 自动探测集群节点硬件并生成实例规格（整机最大规格标记为「资源规格」供资源组使用）。管理员可点击「同步主流云参考价」实时拉取公开云市场 GPU/CPU 定价（Azure Retail / RunPod / SkyPilot + 实时汇率，支持通过 --pricing-feed-url 接入企业内部定价源及离线基准回退）并手动微调；面向外部公有云的原始物理计量接口（/v1/metering/records）始终不含价格字段。",
    en: "The workspace operator probes node hardware to synthesize InstanceTypes (marking whole-node max slices as ResourceSpecs for ResourcePools). Platform Admins can sync live public cloud GPU/CPU market rates (Azure Retail, RunPod, SkyPilot + FX, or --pricing-feed-url) and customize them here. Raw metering (/v1/metering/records) remains strictly pricing-free.",
  },
  "pricing.newBtn": { zh: "新增实例规格", en: "Add Instance Spec" },
  "pricing.syncBtn": { zh: "同步主流云参考价", en: "Sync Market Reference Prices" },
  "pricing.syncing": { zh: "正在拉取公开云市场定价…", en: "Fetching public cloud market pricing…" },
  "pricing.syncedToast": {
    zh: "已同步参考价（{source}）：更新 {updated} 项，保留 {skipped} 项",
    en: "Synced reference pricing ({source}): {updated} updated, {skipped} kept",
  },
  "pricing.syncReportTitle": {
    zh: "公开定价渠道同步完成（{source} · 更新 {updated} 项 / 保留 {skipped} 项）",
    en: "Market pricing synced ({source} · {updated} updated / {skipped} kept)",
  },
  "pricing.syncErrorToast": {
    zh: "参考价同步存在写入失败（成功 {updated} 项，失败 {errors} 项）",
    en: "Reference price sync had write failures ({updated} updated, {errors} failed)",
  },
  "pricing.syncReportErrorTitle": {
    zh: "参考价同步存在写入失败（{source} · 更新 {updated} 项 / 保留 {skipped} 项 / 失败 {errors} 项）",
    en: "Reference price sync had write failures ({source} · {updated} updated / {skipped} kept / {errors} failed)",
  },
  "pricing.sourceMarket": { zh: "公开市场", en: "Public Market" },
  "pricing.sourceCustom": { zh: "自定义源", en: "Custom Feed" },
  "pricing.sourceBaseline": { zh: "内建参考", en: "Baseline" },
  "pricing.sourceManual": { zh: "手动配置", en: "Manual" },
  "pricing.createTitle": { zh: "新增实例规格与参考价", en: "Add Instance Spec & Pricing" },
  "pricing.editTitle": { zh: "编辑实例规格与参考价", en: "Edit Instance Spec & Pricing" },
  "pricing.createSub": {
    zh: "统一管理 InstanceType 硬件配置、资源规格标记与内部核算参考单价。",
    en: "Manage InstanceType hardware configuration, ResourceSpec flag, and internal reference pricing.",
  },
  "pricing.colSpec": { zh: "实例规格 (InstanceType)", en: "Instance Spec" },
  "pricing.colHardware": { zh: "硬件配置", en: "Hardware" },
  "pricing.colPool": { zh: "资源池 (可选)", en: "Resource Pool" },
  "pricing.colMetric": { zh: "计量指标", en: "Metric" },
  "pricing.colUnitPrice": { zh: "单位参考价", en: "Unit Price" },
  "pricing.colHourlyEst": { zh: "整规格时价", en: "Est. Hourly" },
  "pricing.colDesc": { zh: "来源 / 说明", en: "Source / Notes" },
  "pricing.autoProbedBadge": { zh: "自动探测", en: "Auto-probed" },
  "pricing.unpriced": { zh: "未定价", en: "Unpriced" },
  "pricing.specNameLabel": { zh: "规格名称 (metadata.name)", en: "Spec Name (metadata.name)" },
  "pricing.displayNameLabel": { zh: "显示名称", en: "Display Name" },
  "pricing.cpuLabel": { zh: "CPU 核数", en: "CPU Cores" },
  "pricing.memoryLabel": { zh: "内存 (如 64Gi)", en: "Memory (e.g. 64Gi)" },
  "pricing.gpuLabel": { zh: "GPU 卡数", en: "GPU Count" },
  "pricing.gpuTypeLabel": { zh: "GPU 型号", en: "GPU Model" },
  "pricing.priceSection": { zh: "参考定价配置（可选，留空表示暂不定价）", en: "Reference Pricing (optional)" },
  "pricing.wildcardLabel": { zh: "默认通配", en: "default fallback" },
  "pricing.poolOptionalLabel": { zh: "限定资源池（留空表示匹配全部资源池）", en: "Resource Pool (leave empty for all pools)" },
  "pricing.poolPlaceholder": { zh: "留空匹配全部资源池", en: "Leave blank for all pools" },
  "pricing.currencyLabel": { zh: "币种", en: "Currency" },
  "pricing.descPlaceholder": { zh: "例如：公开云市场参考价 · H100 按量计费（元/卡·时）", en: "e.g. Public market reference rate for H100" },
  "pricing.errNameRequired": { zh: "请输入有效的规格名称", en: "Spec name is required" },
  "pricing.errPriceRequired": { zh: "请输入有效的非负单价", en: "Valid non-negative unit price is required" },
  "pricing.savedToast": { zh: "已保存实例规格 {id}", en: "Saved instance spec {id}" },
  "pricing.deletedToast": { zh: "已删除实例规格 {id}", en: "Deleted instance spec {id}" },
  "pricing.confirmDelete": { zh: "确认删除实例规格「{id}」？", en: 'Delete instance spec "{id}"?' },
  "pricing.emptyBody": {
    zh: "集群暂无实例规格。平台管理员可通过底层 Workspace Operator 自动探测节点规格，或点击「新增实例规格」手动添加后再执行「同步主流云参考价」。",
    en: "No instance specs found. The Workspace Operator probes cluster nodes automatically; add an instance spec manually or wait for Operator sync before syncing market reference pricing.",
  },

  // Settings & Platform Capability Matrix (aligned 1:1 with Volcengine MLP Global Config)
  "settings.title": { zh: "全局配置", en: "Global Config" },
  "settings.subtitle": {
    zh: "管理平台身份认证、API Key、SSH 免密公钥、界面偏好与平台分层服务边界",
    en: "Credentials, API keys, SSH public keys, display preferences, and platform service boundaries",
  },
  "settings.globalBanner": {
    zh: "完整体验机器学习平台需要配置网关身份凭证及必要的接入密钥，请根据实际研发与运维需求完成以下配置。",
    en: "Full ML Platform workflows rely on gateway authentication and SSH credentials. Configure each service section below as needed.",
  },
  "settings.configured": { zh: "已配置", en: "Configured" },
  "settings.notConfigured": { zh: "未配置", en: "Not configured" },
  "settings.prefsCard": { zh: "控制台外观与语言", en: "Appearance & Language" },
  "settings.expCard": { zh: "实验性功能", en: "Experimental Features" },
  "settings.expDesc": {
    zh: "实验性功能默认关闭，开启后将在左侧边栏与命令面板（⌘K）中显示对应入口。配置保存在当前浏览器中并即时生效。",
    en: "Experimental features are hidden by default. Enable a feature below to show it in the sidebar and command palette immediately.",
  },
  "settings.expEnabledCount": { zh: "已开启 {n}/2", en: "{n}/2 enabled" },
  "settings.expNoneEnabled": { zh: "默认关闭", en: "All off" },
  "settings.expRlTitle": { zh: "强化学习 (RLJob)", en: "Reinforcement Learning (RLJob)" },
  "settings.expRlDesc": {
    zh: "开启后在侧边栏显示「强化学习」入口，支持 Rollout / Environment / Trainer 三角色协同训练任务。",
    en: "Show Reinforcement Learning in the sidebar for coordinated Rollout, Environment, and Trainer RL jobs.",
  },
  "settings.expSandboxTitle": { zh: "AI 沙箱", en: "AI Sandboxes" },
  "settings.expSandboxDesc": {
    zh: "开启后在侧边栏显示「AI 沙箱」入口，支持预热沙箱池（SandboxPool）、沙箱申请（SandboxClaim）与在线命令调试。",
    en: "Show AI Sandboxes in the sidebar for warm SandboxPools, SandboxClaims, and isolated exec debugging.",
  },
  "settings.expEnabledToast": { zh: "已开启实验性功能：{name}", en: "Enabled experimental feature: {name}" },
  "settings.expDisabledToast": { zh: "已关闭实验性功能：{name}", en: "Disabled experimental feature: {name}" },
  "settings.themeHelp": {
    zh: "跟随系统会自动响应操作系统的浅色 / 深色模式切换。",
    en: "System mode automatically tracks your OS light/dark appearance.",
  },
  "settings.langHelp": {
    zh: "自动模式根据浏览器语言（当前检测：{detected}）自动切换中英文。",
    en: "Auto mode detects your browser locale (currently {detected}).",
  },
  "settings.roleCard": { zh: "当前账号权限与作用域", en: "Identity Role & Scope" },
  "settings.roleLabel": { zh: "当前角色", en: "Role" },
  "settings.wsScope": { zh: "工作空间范围", en: "Workspace scope" },
  "settings.allScope": { zh: "账号全部资源（无限制）", en: "All (unrestricted)" },
  "settings.capCard": { zh: "平台分层与云原生服务边界", en: "Platform Layer & Service Matrix" },
  "settings.capActive": { zh: "已开通", en: "Enabled" },
  "settings.capSignInHelpOldUnused": { zh: "", en: "" },
  "settings.capEdge": { zh: "边缘 STS 直连", en: "Edge STS Direct" },
  "settings.capL3": { zh: "Layer 3 公有云对接", en: "Layer 3 API" },
  "settings.capRow1": { zh: "单集群白名单 CRD 透传与 Workspace 命名空间隔离（平台管理员 / 用户）", en: "Whitelisted CRD passthrough & Workspace namespace isolation (Platform Admin / User)" },
  "settings.capRow2": { zh: "按命名空间聚合的用量统计（/v1/namespaces/{ns}/usage）与只读计量记录", en: "Namespace usage statistics (/v1/namespaces/{ns}/usage) & read-only metering records" },
  "settings.capRow4": { zh: "实时容器日志 (:logs) 与离散可启动库存 (/v1/inventory)", en: "Live Pod Logs (:logs) & Startable Inventory" },
  "settings.capRow5": { zh: "高级监控 Prometheus/VM 与高带宽 SSH/推理数据面", en: "Edge Prometheus/VM & High-BW SSH/Inference Data Plane" },
  "settings.capRow6": { zh: "无头 REST API 与 kpctl CLI / MCP 接入，业务逻辑保持在各 Operator 子项目", en: "Headless REST API with kpctl CLI / MCP; business logic stays in the Operator subprojects" },
  "settings.signInCard": { zh: "当前身份与认证", en: "Identity & Authentication" },
  "settings.signInHelp": {
    zh: "认证完全复用 workspace 子项目的两级 Kubernetes ServiceAccount 令牌体系（Tier-1 workspace-managers 平台管理员与 Tier-2 NamespaceAccess 空间账号，经 TokenReview + UID 实时校验），同时兼容静态 API Key 与企业 OIDC 单点登录。",
    en: "Authentication natively uses the workspace subproject's two-tier Kubernetes ServiceAccount tokens (Tier-1 workspace-managers and Tier-2 NamespaceAccess accounts verified via TokenReview + live SA UID), alongside static API keys and OIDC SSO.",
  },
  "settings.apiKeyCard": { zh: "访问凭证（Workspace Token / Kubeconfig / API Key）", en: "Access Credential (Workspace Token / Kubeconfig / API Key)" },
  "settings.apiKeyLabel": { zh: "Bearer Token 或 Kubeconfig 内容", en: "Bearer token or kubeconfig" },
  "settings.apiKeyHelp": {
    zh: "可直接粘贴或上传 kubectl ws platform/access kubeconfig 生成的文件内容、ServiceAccount JWT 或 kp_sk_ 静态密钥；凭证仅保存在当前浏览器 localStorage 并以 Authorization: Bearer 发送。",
    en: "Paste or upload a kubeconfig from kubectl ws platform/access kubeconfig, a ServiceAccount JWT, or a static kp_sk_ key. Stored only in browser localStorage and sent as Authorization: Bearer.",
  },
  "settings.apiKeyStored": { zh: "凭证已保存至当前浏览器", en: "Credential stored for this browser" },
  "settings.apiKeyCleared": { zh: "凭证已清除", en: "Credential cleared" },
  "settings.sshCard": { zh: "SSH 公钥授权（开发机 / 沙箱免密接入）", en: "SSH Public Keys (DevBox & Sandbox Access)" },
  "settings.sshAddLabel": { zh: "添加 OpenSSH 公钥", en: "Add OpenSSH public key" },
  "settings.sshAddBtn": { zh: "添加公钥", en: "Add Key" },
  "settings.sshRemoveBtn": { zh: "移除", en: "Remove" },
  "settings.sshEmpty": {
    zh: "暂未添加 SSH 公钥。配置后可将公钥同步至工作空间 authorized_keys，免密登录开发机与沙箱。",
    en: "No SSH public keys configured yet. Add your key to enable passwordless SSH into DevBoxes and Sandboxes.",
  },
  "settings.sshFootnote": {
    zh: "当前工作空间：{ws}。公钥保存在本地浏览器，可复制下方片段通过 kpctl apply 写入 Workspace 对象，或在「网络 → SSH 网关 → SSH 密钥」直接创建。",
    en: "Workspace: {ws}. Recorded locally; apply the stanza below via kpctl apply or create an SSHKey resource under Network → SSH Gateway → SSH keys.",
  },
  "settings.cliCard": { zh: "命令行工具 (kpctl) 快速接入", en: "CLI Tool (kpctl) Quick Setup" },
  "settings.gatewayCard": { zh: "API Server 连接状态", en: "API Server Status" },
  "settings.gwMode": { zh: "运行模式", en: "Runtime mode" },
  "settings.gwCluster": { zh: "绑定算力集群", en: "Target cluster" },
  "settings.gwAgents": { zh: "控制面端点", en: "API Server endpoint" },
  "settings.gwVersion": { zh: "API Server 版本", en: "API Server version" },
  "settings.gwSession": { zh: "当前认证主体", en: "Authenticated principal" },
  "settings.gwExpired": { zh: "凭证已过期 / 拒绝", en: "Expired / rejected" },
  "settings.gwSignInReq": { zh: "待登录认证", en: "Sign in required" },
  "settings.gwNotReached": { zh: "尚未连接控制面", en: "No gateway reached yet" },
  "settings.gwNotReachedHelp": {
    zh: "请完成账号登录或配置有效 API Key 以连接集群网关。",
    en: "Sign in or save an API key to contact the gateway.",
  },

  // Command Palette
  "palette.placeholder": {
    zh: "搜索并跳转到任意资源、工作空间或执行快捷命令…",
    en: "Jump to any resource, workspace, or run a command…",
  },
  "palette.empty": { zh: "未找到匹配「{q}」的资源或命令", en: 'No matching commands for "{q}"' },
  "palette.secNavigate": { zh: "控制台导航", en: "Navigate" },
  "palette.secWorkspace": { zh: "切换工作空间", en: "Workspace Scope" },
  "palette.secAccounts": { zh: "切换账号", en: "Switch Account" },
  "palette.secActions": { zh: "快捷动作", en: "Actions" },
  "palette.secAppearance": { zh: "外观与语言", en: "Appearance & Language" },
  "palette.hintNav": { zh: "移动选择", en: "navigate" },
  "palette.hintRun": { zh: "确认跳转", en: "run" },
  "palette.hintClose": { zh: "关闭", en: "close" },
  "palette.refreshNow": { zh: "立即刷新集群数据", en: "Refresh cluster data now" },
  "palette.togglePause": { zh: "暂停 / 恢复后台自动刷新", en: "Pause / Resume auto-refresh" },
} as const;

export type MessageKey = keyof typeof MESSAGES;

const CATEGORY_LABELS: Record<ResourceCategory, { zh: string; en: string }> = {
  compute: { zh: "计算", en: "Compute" },
  assets: { zh: "资源资产", en: "Assets" },
  resources: { zh: "资源", en: "Resources" },
  network: { zh: "网络", en: "Network" },
  management: { zh: "管理", en: "Management" },
};

const RESOURCE_LABELS: Record<string, { zh: string; en: string }> = {
  workspaces: { zh: "工作空间", en: "Workspaces" },
  workspacetemplates: { zh: "工作空间模板", en: "Workspace templates" },
  namespaceaccesses: { zh: "空间成员访问", en: "Namespace access" },
  namespacequotas: { zh: "命名空间配额", en: "Namespace quotas" },
  namespacequeues: { zh: "命名空间队列", en: "Namespace queues" },
  namespacestorages: { zh: "命名空间存储", en: "Namespace storages" },
  namespacenetworks: { zh: "命名空间网络", en: "Namespace networks" },
  namespaceregistries: { zh: "命名空间镜像仓库", en: "Namespace registries" },
  namespaceobservabilities: { zh: "命名空间可观测性", en: "Namespace observability" },
  metricstenants: { zh: "指标租户", en: "Metrics tenants" },
  metricsviews: { zh: "多空间指标视图", en: "Metrics views" },
  tenantalertrules: { zh: "租户告警规则", en: "Tenant alert rules" },
  resourcepools: { zh: "资源组", en: "Resource groups" },
  instancetypes: { zh: "实例规格", en: "Instance types" },
  devboxes: { zh: "开发机", en: "DevBoxes" },
  devboxcommits: { zh: "开发机镜像提交", en: "DevBox commits" },
  devboxoperations: { zh: "开发机运维操作", en: "DevBox operations" },
  devboxtemplates: { zh: "开发机模板", en: "DevBox templates" },
  traintasks: { zh: "训练任务", en: "Train tasks" },
  traintaskgroups: { zh: "训练任务组", en: "Train task groups" },
  benchmarksuites: { zh: "集群评测套件", en: "Benchmarks" },
  inferenceservices: { zh: "推理服务", en: "Inference services" },
  imagebuilds: { zh: "镜像构建", en: "Image builds" },
  imageprewarms: { zh: "镜像预热", en: "Image prewarms" },
  clustermodels: { zh: "集群模型", en: "Cluster models" },
  clustermodelpools: { zh: "集群模型池", en: "Cluster model pools" },
  models: { zh: "私有模型", en: "Models" },
  modelsyncjobs: { zh: "模型同步任务", en: "Model sync jobs" },
  modelwarmups: { zh: "模型预热", en: "Model warmups" },
  clusterdatasets: { zh: "集群数据集", en: "Cluster datasets" },
  clusterdatasetpools: { zh: "集群数据集池", en: "Cluster dataset pools" },
  datasets: { zh: "私有数据集", en: "Datasets" },
  persistentvolumeclaims: { zh: "持久卷 (PVC)", en: "Volumes (PVC)" },
  trashedvolumes: { zh: "卷回收站", en: "Recycle bin" },
  fileservers: { zh: "文件服务", en: "File servers" },
  sshgateways: { zh: "SSH 网关", en: "SSH gateways" },
  sshgatewayclasses: { zh: "SSH 网关类型", en: "SSH gateway classes" },
  sshroutes: { zh: "SSH 路由", en: "SSH routes" },
  sshaccesspolicies: { zh: "SSH 访问策略", en: "SSH access policies" },
  sshreferencegrants: { zh: "SSH 跨空间授权", en: "SSH reference grants" },
  modelroutes: { zh: "模型路由", en: "Model routes" },
  lorabindings: { zh: "LoRA 绑定", en: "LoRA bindings" },
  rolloutchannels: { zh: "发布通道", en: "Rollout channels" },
  tokenratelimitpolicies: { zh: "Token 限流策略", en: "Token rate limits" },
  resourceusages: { zh: "资源用量记录", en: "Resource usages" },
  resourceusagesummaries: { zh: "用量汇总记录", en: "Usage summaries" },
  resourcemeters: { zh: "计量器", en: "Resource meters" },
};

const PHASE_ZH: Record<string, string> = {
  running: "运行中",
  ready: "运行中",
  active: "运行中",
  online: "在线",
  healthy: "健康",
  bound: "已绑定",
  succeeded: "已完成",
  completed: "已完成",
  pending: "排队中",
  queued: "排队中",
  starting: "启动中",
  provisioning: "创建中",
  building: "构建中",
  suspended: "已挂起",
  stopped: "已关机",
  paused: "已暂停",
  disabled: "已停用",
  released: "已释放",
  degraded: "降级",
  draining: "排空中",
  failed: "异常",
  invalid: "配置无效",
  error: "异常",
  unhealthy: "不健康",
  terminated: "已终止",
  canceled: "已取消",
  offline: "离线",
  unknown: "未知",
};

export function translate(
  locale: Locale,
  key: MessageKey,
  vars?: Record<string, string | number>,
): string {
  const entry = MESSAGES[key];
  let out: string = entry ? entry[locale] : key;
  if (vars) {
    for (const [k, v] of Object.entries(vars)) {
      out = out.replaceAll(`{${k}}`, String(v));
    }
  }
  return out;
}

export function translateCategory(locale: Locale, cat: ResourceCategory, fallback?: string): string {
  return CATEGORY_LABELS[cat]?.[locale] ?? fallback ?? cat;
}

export function translateResource(locale: Locale, id: string, fallback?: string): string {
  return RESOURCE_LABELS[id]?.[locale] ?? fallback ?? id;
}

export function translateRole(locale: Locale, role: UserRole): string {
  return translate(locale, `role.${role}` as MessageKey);
}

export function translatePhase(locale: Locale, phase: string): string {
  if (!phase) return "—";
  if (locale === "en") return phase;
  const hit = PHASE_ZH[phase.trim().toLowerCase()];
  return hit ?? phase;
}

export function useI18n() {
  const [langMode, setModeState] = useState<LangMode>(() => {
    const initial = storedLangMode();
    applyDocumentLang(resolveLocale(initial));
    return initial;
  });
  const [systemLocale, setSystemLocale] = useState<Locale>(() => detectSystemLocale());

  useEffect(() => {
    const onLangEvent = (ev: Event) => {
      const next = (ev as CustomEvent<LangMode>).detail ?? storedLangMode();
      setModeState(next);
    };
    const onStorage = (ev: StorageEvent) => {
      if (ev.key === STORAGE_KEY) {
        setModeState(storedLangMode());
      }
    };
    const onBrowserLang = () => {
      setSystemLocale(detectSystemLocale());
    };
    window.addEventListener(EVENT_NAME, onLangEvent);
    window.addEventListener("storage", onStorage);
    window.addEventListener("languagechange", onBrowserLang);
    return () => {
      window.removeEventListener(EVENT_NAME, onLangEvent);
      window.removeEventListener("storage", onStorage);
      window.removeEventListener("languagechange", onBrowserLang);
    };
  }, []);

  const locale: Locale = langMode === "auto" ? systemLocale : langMode;

  useEffect(() => {
    applyDocumentLang(locale);
  }, [locale]);

  const t = (key: MessageKey, vars?: Record<string, string | number>) =>
    translate(locale, key, vars);
  const tCat = (cat: ResourceCategory, fallback?: string) =>
    translateCategory(locale, cat, fallback);
  const tRes = (id: string, fallback?: string) => translateResource(locale, id, fallback);
  const tRole = (role: UserRole) => translateRole(locale, role);
  const tPhase = (phase: string) => translatePhase(locale, phase);

  return {
    langMode,
    locale,
    systemLocale,
    setLangMode,
    t,
    tCat,
    tRes,
    tRole,
    tPhase,
  };
}
