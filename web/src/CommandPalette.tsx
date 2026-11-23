/**
 * Spotlight / Raycast-style Global Command Palette (`⌘K` / `Ctrl+K`).
 *
 * Lets operators jump instantly to any of the 31 Layer 1 KubePort resource
 * kinds, switch cluster or workspace scopes, change appearance theme, open
 * the Web Terminal, or toggle live polling without touching the mouse.
 */

import { useEffect, useMemo, useRef, useState } from "react";
import { navigate } from "./router";
import type { Fleet } from "./viewprops";
import { CATEGORIES, RESOURCES } from "./resources/definitions";
import { NavBadge, SearchIcon, resourceVisual } from "./icons";
import { setThemeMode, type ThemeMode } from "./theme";
import { defaultClusterTab, isSidebarResourceVisible } from "./rbac";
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
  activeCluster,
  tenant,
  setTenant,
  workspace,
  setWorkspace,
}: {
  open: boolean;
  onClose: () => void;
  fleet: Fleet;
  activeCluster: string | undefined;
  tenant: string;
  setTenant: (t: string) => void;
  workspace: string;
  setWorkspace: (ws: string) => void;
}) {
  const { t, tCat, tRes, locale } = useI18n();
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
    const standalone = fleet.version?.mode === "standalone";

    // Top navigation (unified Layer 1 Console Overview & Layer 2 Fleet Overview)
    out.push({
      id: "nav:overview",
      section: t("palette.secNavigate"),
      title: standalone ? t("nav.overviewL1") : t("nav.overview"),
      subtitle: standalone
        ? locale === "zh"
          ? `单集群概览 · 资源组容量与工作负载快照`
          : `Single-cluster resource groups & workload snapshot`
        : locale === "zh"
          ? `${fleet.clusters.length} 个已注册集群 · 全网可启动库存`
          : `${fleet.clusters.length} registered clusters · fleet startable inventory`,
      keywords: "home dashboard clusters fleet overview 概览 控制台 集群 首页",
      visualId: "overview",
      run: () => navigate({ view: "overview", workspace: scopedWs }),
    });
    if (caps.canViewTenants) {
      out.push({
        id: "nav:tenants",
        section: t("palette.secNavigate"),
        title: caps.canManageTenants ? t("nav.tenants") : t("nav.myTenant"),
        subtitle:
          locale === "zh"
            ? `${fleet.tenants.length} 个租户 · 隔离边界与配额管理`
            : `${fleet.tenants.length} tenants · organizational isolation & quotas`,
        keywords: "tenants organization admin quota 租户 超级管理员",
        visualId: "tenants",
        run: () => navigate({ view: "tenants" }),
      });
    }
    if (caps.canManageUsers) {
      out.push({
        id: "nav:users",
        section: t("palette.secNavigate"),
        title: t("nav.users"),
        subtitle:
          locale === "zh"
            ? "管理平台与租户内用户账号、角色与工作空间归属"
            : "Manage user accounts, roles, and workspace assignments",
        keywords: "users accounts rbac roles password 用户 账号 角色 权限",
        visualId: "users",
        run: () => navigate({ view: "users" }),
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
    if (activeCluster && !caps.isRegularUser) {
      out.push({
        id: "res:resourcepools",
        section: t("palette.secNavigate"),
        title: t("nav.resourcepools"),
        subtitle:
          locale === "zh"
            ? "ResourcePool · GPU 与计算节点资源池"
            : "ResourcePool · GPU and compute node pools",
        keywords: "resourcepools pools gpu nodes 资源池 算力池",
        visualId: "resourcepools",
        run: () =>
          navigate({
            view: "cluster",
            cluster: activeCluster,
            tab: "resourcepools",
            workspace: scopedWs,
          }),
      });
    }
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
    out.push({
      id: "nav:pricing",
      section: t("palette.secNavigate"),
      title: t("metering.tabPricing"),
      subtitle:
        locale === "zh"
          ? "配置各实例规格参考单价（用于使用情况统计）"
          : "Configure per-spec reference unit prices for usage statistics",
      keywords: "pricing spec unit price rate cost 规格 定价 单价",
      visualId: "pricing",
      run: () => navigate({ view: "metering", tab: "pricing", workspace: scopedWs }),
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

    // Role-scoped Layer 1 KubePort CRDs
    if (activeCluster) {
      for (const r of RESOURCES) {
        if (!isSidebarResourceVisible(r, caps)) continue;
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
              view: "cluster",
              cluster: activeCluster,
              tab: r.id,
              workspace: scopedWs,
            }),
        });
      }
    }

    // Tenant quick scope switchers (Super Admin or multi-tenant Tenant Admin)
    if (caps.canViewTenants && (caps.canViewAllScopes || fleet.tenants.length > 1)) {
      if (caps.canViewAllScopes && tenant) {
        out.push({
          id: "tenant:all",
          section: t("palette.secTenant"),
          title: t("shell.allTenants", { n: fleet.tenants.length }),
          subtitle:
            locale === "zh"
              ? "查看跨所有租户的工作空间与资源"
              : "View workspaces and resources across all tenants",
          keywords: "clear tenant filter all tenants 全部租户",
          visualId: "tenants",
          run: () => {
            setTenant("");
            notify(t("tenants.allSwitchedToast"), "info");
          },
        });
      }
      for (const ten of fleet.tenants) {
        if (ten.name === tenant) continue;
        out.push({
          id: `tenant:${ten.name}`,
          section: t("palette.secTenant"),
          title:
            locale === "zh"
              ? `切换租户：${ten.displayName || ten.name}`
              : `Switch tenant: ${ten.displayName || ten.name}`,
          subtitle: ten.displayName ? ten.name : undefined,
          keywords: `tenant ${ten.name} ${ten.displayName ?? ""} 租户`,
          visualId: "tenants",
          run: () => {
            setTenant(ten.name);
            notify(t("tenants.switchedToast", { name: ten.name }), "info");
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
              ? "显示当前作用域下全部工作空间的资源"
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

    // Cluster quick switchers (fleet mode)
    if (!standalone && fleet.clusters.length > 1) {
      for (const c of fleet.clusters) {
        out.push({
          id: `cluster:${c.name}`,
          section: t("palette.secClusters"),
          title: c.displayName ? `${c.displayName} (${c.name})` : c.name,
          subtitle: `${c.connectMode} · ${c.phase || "Unknown"}`,
          keywords: `cluster ${c.name} ${c.region ?? ""} 集群`,
          visualId: "resourcepools",
          run: () =>
            navigate({
              view: "cluster",
              cluster: c.name,
              tab: defaultClusterTab(caps),
              workspace: scopedWs,
            }),
        });
      }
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
          ? "重新拉取集群、租户、工作空间与实时遥测"
          : "Reload clusters, tenants, workspaces, and live telemetry",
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
  }, [fleet, activeCluster, tenant, setTenant, workspace, setWorkspace, locale]);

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
