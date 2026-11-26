/**
 * Spotlight / Raycast-style Global Command Palette (`⌘K` / `Ctrl+K`).
 *
 * Lets operators jump instantly to any of the 30 KubePort resource
 * kinds, switch cluster or workspace scopes, change appearance theme, open
 * the Web Terminal, or toggle live polling without touching the mouse.
 */

import { useEffect, useMemo, useRef, useState } from "react";
import { navigate } from "./router";
import type { Fleet } from "./viewprops";
import { CATEGORIES, RESOURCES } from "./resources/definitions";
import { NavBadge, SearchIcon, resourceVisual } from "./icons";
import { setThemeMode, type ThemeMode } from "./theme";
import { isSidebarResourceVisible } from "./rbac";
import { isExperimentalResourceEnabled, useExperimentalFeatures } from "./features";
import { useSavedAccounts, type SavedAccount } from "./accounts";
import { setLangMode, useI18n, type LangMode } from "./i18n";
import { notify } from "./toast";

interface CommandItem {
  id: string;
  section: string;
  title: string;
  subtitle?: string;
  keywords?: string;
  visualId: string;
  shortcut?: string;
  run: () => void;
}

export function CommandPalette({
  open,
  onClose,
  fleet,
  workspace,
  setWorkspace,
  onSwitchAccount,
  onAddAccount,
}: {
  open: boolean;
  onClose: () => void;
  fleet: Fleet;
  workspace: string;
  setWorkspace: (ws: string) => void;
  onSwitchAccount?: (account: SavedAccount) => void;
  onAddAccount?: () => void;
}) {
  const { t, tCat, tRes, tRole, locale } = useI18n();
  const [experimental] = useExperimentalFeatures();
  const savedAccounts = useSavedAccounts();
  const [query, setQuery] = useState("");
  const [index, setIndex] = useState(0);
  const inputRef = useRef<HTMLInputElement | null>(null);
  const listRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    if (open) {
      setQuery("");
      setIndex(0);
      window.setTimeout(() => inputRef.current?.focus(), 0);
    }
  }, [open]);

  const commands = useMemo<CommandItem[]>(() => {
    const out: CommandItem[] = [];
    const caps = fleet.capabilities;
    const scopedWs = workspace || undefined;

    out.push({
      id: "nav:overview",
      section: t("palette.secNavigate"),
      title: t("nav.overviewL1"),
      subtitle:
        locale === "zh"
          ? `集群概览 · 资源组容量与工作负载快照`
          : `Cluster resource groups & workload snapshot`,
      keywords: "home dashboard cluster overview 概览 控制台 集群 首页",
      visualId: "overview",
      run: () => navigate({ view: "overview", workspace: scopedWs }),
    });
    if (caps.canManageUsers) {
      out.push({
        id: "nav:users",
        section: t("palette.secNavigate"),
        title: t("nav.users"),
        subtitle:
          locale === "zh"
            ? "管理平台用户账号、角色与工作空间归属"
            : "Manage user accounts, roles, and workspace assignments",
        keywords: "users accounts rbac roles password 用户 账号 角色 权限",
        visualId: "users",
        run: () => navigate({ view: "users" }),
      });
    }
    if (caps.canManageClusters) {
      out.push({
        id: "nav:clusters",
        section: t("palette.secNavigate"),
        title: t("nav.clusters"),
        subtitle:
          locale === "zh"
            ? "接入与治理下游 KubePort 单集群、地域与健康状态"
            : "Register and monitor downstream KubePort clusters & regions",
        keywords: "clusters region jwks apiserver multi-cluster 集群 多集群 地域",
        visualId: "clusters",
        run: () => navigate({ view: "clusters" }),
      });
    }
    out.push({
      id: "nav:workspaces",
      section: t("palette.secNavigate"),
      title: t("nav.workspaces"),
      subtitle:
        locale === "zh"
          ? `${fleet.workspaces.length} 个工作空间`
          : `${fleet.workspaces.length} workspaces in scope`,
      keywords: "namespaces tenancy quota workspaces 工作空间 命名空间",
      visualId: "workspaces",
      run: () => navigate({ view: "workspace" }),
    });
    out.push({
      id: "res:resourcepools",
      section: t("palette.secNavigate"),
      title: t("nav.resourcepools"),
      subtitle:
        locale === "zh"
          ? "ResourcePool · GPU 与计算节点资源组"
          : "ResourcePool · GPU and compute node resource groups",
      keywords: "resourcepools pools gpu nodes 资源池 资源组 算力池",
      visualId: "resourcepools",
      run: () =>
        navigate({
          view: "resource",
          tab: "resourcepools",
          workspace: scopedWs,
        }),
    });
    out.push({
      id: "nav:aigateway",
      section: t("palette.secNavigate"),
      title: t("nav.aigateway"),
      subtitle:
        locale === "zh"
          ? "管理 OpenAI 模型路由、kp_ai_ 密钥与 Token 账单结算"
          : "Manage OpenAI model routing, AI API keys, and token usage",
      keywords: "ai gateway openai llm token model key 网关 模型 密钥",
      visualId: "aigateway",
      run: () => navigate({ view: "aigateway", workspace: scopedWs }),
    });
    out.push({
      id: "nav:metering",
      section: t("palette.secNavigate"),
      title: t("nav.metering"),
      subtitle:
        locale === "zh"
          ? "按规格统计资源使用量与估算费用"
          : "Per-spec resource usage statistics & estimated cost",
      keywords: "usage metrics gpu hours consumption metering cost 用量 统计 计量 费用",
      visualId: "metering",
      run: () => navigate({ view: "metering", workspace: scopedWs }),
    });
    if (caps.canManagePricing) {
      out.push({
        id: "nav:pricing",
        section: t("palette.secNavigate"),
        title: t("nav.pricing"),
        subtitle:
          locale === "zh"
            ? "统一管理实例规格与计费参考单价"
            : "Manage InstanceTypes and cloud unit-pricing rules",
        keywords: "pricing spec instancetype unit price rate cost 实例规格 定价 单价 资源规格",
        visualId: "pricing",
        run: () => navigate({ view: "pricing" }),
      });
    }
    out.push({
      id: "nav:wallet",
      section: t("palette.secNavigate"),
      title: locale === "zh" ? "空间钱包与账目流水" : "Workspace Wallets & Ledger",
      subtitle:
        locale === "zh"
          ? "在工作空间内管理余额、成员额度划拨与账目流水"
          : "Manage workspace wallet balance, member sub-wallets, and ledger",
      keywords: "wallet balance credit debit transfer workspace 钱包 余额 充值 划拨 账单",
      visualId: "workspaces",
      run: () => navigate({ view: "workspace", workspace: scopedWs }),
    });
    out.push({
      id: "nav:settings",
      section: t("palette.secNavigate"),
      title: t("settings.title"),
      subtitle: t("settings.subtitle"),
      keywords: "auth login token key ssh theme language settings 设置 登录 语言 主题",
      visualId: "settings",
      run: () => navigate({ view: "settings" }),
    });

    // Role-scoped KubePort CRDs (respecting experimental feature flags and sidebar visibility)
    for (const r of RESOURCES) {
      if (!isSidebarResourceVisible(r, caps)) continue;
      if (!isExperimentalResourceEnabled(r.id, experimental)) continue;
      const cat = CATEGORIES.find((c) => c.id === r.category);
      const catTitle = cat ? tCat(cat.id, cat.label) : "Resources";
      const resTitle = tRes(r.id, r.label);
      out.push({
        id: `res:${r.id}`,
        section: catTitle,
        title: resTitle,
        subtitle: `${r.kind} · ${r.description}`,
        keywords: `${r.id} ${r.kind} ${r.singular} ${r.label} ${resTitle} ${cat?.label ?? ""} ${catTitle}`,
        visualId: r.id,
        run: () =>
          navigate({
            view: "resource",
            tab: r.id,
            workspace: scopedWs,
          }),
      });
    }

    // Cluster quick switchers (multi-cluster mode)
    if ((fleet.clusters?.length ?? 0) > 1 && fleet.setActiveCluster) {
      for (const cl of fleet.clusters ?? []) {
        if (cl.name === fleet.activeCluster) continue;
        const label = cl.displayName ? `${cl.displayName} (${cl.name})` : cl.name;
        out.push({
          id: `cluster:${cl.name}`,
          section: t("palette.secWorkspace"),
          title:
            locale === "zh"
              ? `切换默认集群：${label}`
              : `Switch cluster: ${label}`,
          subtitle: cl.region ? `${cl.region} · ${cl.apiUrl}` : cl.apiUrl,
          keywords: `cluster region ${cl.name} ${cl.displayName ?? ""} ${cl.region ?? ""} 集群 切换`,
          visualId: "clusters",
          run: () => {
            fleet.setActiveCluster?.(cl.name);
            notify(
              locale === "zh" ? `已切换默认集群至 ${label}` : `Switched cluster to ${label}`,
              "info",
            );
          },
        });
      }
    }

    // Workspace quick scope switchers
    if (fleet.workspaces.length > 0) {
      if (caps.canViewAllScopes && workspace) {
        out.push({
          id: "ws:all",
          section: t("palette.secWorkspace"),
          title: t("shell.allWorkspaces", { n: fleet.workspaces.length }),
          subtitle:
            locale === "zh"
              ? "显示全部工作空间的资源"
              : "Show namespaced resources across all workspaces",
          keywords: "clear workspace filter all namespaces 全部工作空间",
          visualId: "workspaces",
          run: () => {
            setWorkspace("");
            notify(t("ws.allSwitchedToast"), "info");
          },
        });
      }
      for (const ws of fleet.workspaces) {
        if (ws === workspace) continue;
        out.push({
          id: `ws:${ws}`,
          section: t("palette.secWorkspace"),
          title:
            locale === "zh"
              ? `切换工作空间：${ws}`
              : `Switch workspace: ${ws}`,
          subtitle:
            locale === "zh"
              ? "将命名空间级资源过滤到此工作空间"
              : "Filter namespaced resources to this workspace",
          keywords: `workspace namespace ${ws} 工作空间`,
          visualId: "workspaces",
          run: () => {
            setWorkspace(ws);
            notify(t("ws.switchedToast", { name: ws }), "info");
          },
        });
      }
    }

    // Account switching commands
    const currentPrincipal = (fleet.whoami?.user || fleet.whoami?.principal || "").toLowerCase();
    if (onSwitchAccount) {
      for (const acc of savedAccounts) {
        if (acc.principal.toLowerCase() === currentPrincipal) continue;
        out.push({
          id: `acct:${acc.id}`,
          section: t("palette.secAccounts"),
          title:
            locale === "zh"
              ? `切换账号：${acc.principal}`
              : `Switch account: ${acc.principal}`,
          subtitle: acc.role ? tRole(acc.role) : acc.kind === "apikey" ? "API Key" : "Session",
          keywords: `account user switch role login 账号 切换 登录 权限 ${acc.principal} ${acc.role ?? ""}`,
          visualId: "users",
          run: () => onSwitchAccount(acc),
        });
      }
    }
    if (onAddAccount) {
      out.push({
        id: "acct:add",
        section: t("palette.secAccounts"),
        title: t("auth.addAccount"),
        subtitle: t("auth.addAccountSub"),
        keywords: "account login switch user add 账号 切换 登录",
        visualId: "users",
        run: () => onAddAccount(),
      });
    }

    // Quick actions
    out.push({
      id: "act:terminal",
      section: t("palette.secActions"),
      title: t("shell.openTerminal"),
      subtitle:
        locale === "zh"
          ? "通过 WebSocket exec 连接到沙箱实例"
          : "Connect to a sandbox claim via WebSocket exec",
      keywords: "shell exec console ssh terminal 终端",
      visualId: "devboxes",
      run: () => fleet.shell.openTerminal(),
    });
    out.push({
      id: "act:refresh",
      section: t("palette.secActions"),
      title: t("palette.refreshNow"),
      subtitle:
        locale === "zh"
          ? "重新拉取集群、工作空间与实时遥测"
          : "Reload cluster, workspaces, and live telemetry",
      keywords: "reload sync poll refresh 刷新",
      visualId: "resourcepools",
      run: () => {
        fleet.reload();
        notify(t("palette.refreshNow"), "info");
      },
    });
    out.push({
      id: "act:pause",
      section: t("palette.secActions"),
      title: fleet.telemetry.paused ? t("shell.resumeRefresh") : t("shell.pauseRefresh"),
      subtitle:
        locale === "zh"
          ? "切换 30 秒后台自动轮询"
          : "Toggle 30s background telemetry polling",
      keywords: "polling live pause resume 暂停 恢复 自动刷新",
      visualId: "metering",
      run: () => {
        fleet.telemetry.togglePause();
        notify(
          fleet.telemetry.paused ? t("shell.resumeRefresh") : t("shell.pauseRefresh"),
          "info",
        );
      },
    });

    // Appearance (Theme) commands
    const themes: Array<{ mode: ThemeMode; label: string }> = [
      { mode: "system", label: `${t("theme.label")}: ${t("theme.system")}` },
      { mode: "light", label: `${t("theme.label")}: ${t("theme.light")}` },
      { mode: "dark", label: `${t("theme.label")}: ${t("theme.dark")}` },
    ];
    for (const item of themes) {
      out.push({
        id: `theme:${item.mode}`,
        section: t("palette.secAppearance"),
        title: item.label,
        subtitle: t("settings.themeHelp"),
        keywords: `theme appearance color ${item.mode} dark light system 主题 深色 浅色 黑白 跟随系统`,
        visualId: "settings",
        run: () => {
          setThemeMode(item.mode);
          notify(
            t("theme.toast", {
              mode:
                item.mode === "system"
                  ? t("theme.system")
                  : item.mode === "dark"
                    ? t("theme.dark")
                    : t("theme.light"),
            }),
            "info",
          );
        },
      });
    }

    // Language commands
    const langs: Array<{ mode: LangMode; label: string }> = [
      { mode: "auto", label: `${t("lang.label")}: ${t("lang.autoLong")}` },
      { mode: "zh", label: `${t("lang.label")}: 简体中文` },
      { mode: "en", label: `${t("lang.label")}: English` },
    ];
    for (const item of langs) {
      out.push({
        id: `lang:${item.mode}`,
        section: t("palette.secAppearance"),
        title: item.label,
        subtitle:
          locale === "zh"
            ? "切换控制台界面语言（支持自动跟随本地语言）"
            : "Switch console display language (supports browser auto-detect)",
        keywords: `language locale i18n ${item.mode} chinese english 中文 英文 语言 自动`,
        visualId: "settings",
        run: () => {
          setLangMode(item.mode);
          notify(
            t("lang.toast", {
              mode:
                item.mode === "auto"
                  ? t("lang.autoLong")
                  : item.mode === "zh"
                    ? t("lang.zh")
                    : t("lang.en"),
            }),
            "info",
          );
        },
      });
    }

    return out;
  }, [fleet, workspace, setWorkspace, locale, experimental, savedAccounts, onSwitchAccount, onAddAccount]);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) {
      return commands.slice(0, 40);
    }
    const tokens = q.split(/\s+/).filter(Boolean);
    return commands
      .filter((cmd) => {
        const hay = `${cmd.title} ${cmd.subtitle ?? ""} ${cmd.section} ${cmd.keywords ?? ""}`.toLowerCase();
        return tokens.every((tok) => hay.includes(tok));
      })
      .slice(0, 30);
  }, [commands, query]);

  useEffect(() => {
    setIndex(0);
  }, [query]);

  useEffect(() => {
    if (!open) return;
    const onKey = (ev: KeyboardEvent) => {
      if (ev.key === "Escape") {
        ev.preventDefault();
        onClose();
      } else if (ev.key === "ArrowDown") {
        ev.preventDefault();
        setIndex((i) => (filtered.length > 0 ? (i + 1) % filtered.length : 0));
      } else if (ev.key === "ArrowUp") {
        ev.preventDefault();
        setIndex((i) => (filtered.length > 0 ? (i - 1 + filtered.length) % filtered.length : 0));
      } else if (ev.key === "Enter") {
        ev.preventDefault();
        const picked = filtered[index];
        if (picked) {
          onClose();
          picked.run();
        }
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [open, filtered, index, onClose]);

  useEffect(() => {
    const activeEl = listRef.current?.querySelector<HTMLElement>("[data-active='true']");
    activeEl?.scrollIntoView({ block: "nearest" });
  }, [index]);

  if (!open) {
    return null;
  }

  return (
    <div className="cmd-scrim" role="presentation" onClick={onClose}>
      <div
        className="cmd-dialog"
        role="dialog"
        aria-modal="true"
        aria-label={t("shell.quickJumpTitle")}
        onClick={(ev) => ev.stopPropagation()}
      >
        <div className="cmd-search-row">
          <span className="cmd-search-icon">
            <SearchIcon />
          </span>
          <input
            ref={inputRef}
            type="text"
            className="cmd-input"
            value={query}
            placeholder={t("palette.placeholder")}
            spellCheck={false}
            autoComplete="off"
            onChange={(ev) => setQuery(ev.target.value)}
          />
          <kbd className="kbd">ESC</kbd>
        </div>

        <div ref={listRef} className="cmd-list" role="listbox">
          {filtered.length === 0 ? (
            <div className="cmd-empty">{t("palette.empty", { q: query })}</div>
          ) : (
            filtered.map((item, idx) => {
              const active = idx === index;
              const { color, glyph } = resourceVisual(item.visualId);
              return (
                <button
                  key={item.id}
                  type="button"
                  role="option"
                  aria-selected={active}
                  data-active={active ? "true" : undefined}
                  className={`cmd-item ${active ? "active" : ""}`.trim()}
                  onMouseEnter={() => setIndex(idx)}
                  onClick={() => {
                    onClose();
                    item.run();
                  }}
                >
                  <NavBadge color={color} active={active}>
                    {glyph}
                  </NavBadge>
                  <span className="cmd-item-body">
                    <span className="cmd-item-title">{item.title}</span>
                    {item.subtitle ? <span className="cmd-item-sub">{item.subtitle}</span> : null}
                  </span>
                  <span className="cmd-item-section">{item.section}</span>
                </button>
              );
            })
          )}
        </div>

        <div className="cmd-foot">
          <span>
            <kbd className="kbd">↑</kbd> <kbd className="kbd">↓</kbd> {t("palette.hintNav")}
          </span>
          <span>
            <kbd className="kbd">↵</kbd> {t("palette.hintRun")}
          </span>
          <span>
            <kbd className="kbd">ESC</kbd> {t("palette.hintClose")}
          </span>
        </div>
      </div>
    </div>
  );
}
