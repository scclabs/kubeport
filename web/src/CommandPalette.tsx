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
  workspace,
  setWorkspace,
}: {
  open: boolean;
  onClose: () => void;
  fleet: Fleet;
  activeCluster: string | undefined;
  workspace: string;
  setWorkspace: (ws: string) => void;
}) {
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
    const scopedWs = workspace || undefined;
    const standalone = fleet.version?.mode === "standalone";

    // Top navigation
    if (!standalone) {
      out.push({
        id: "nav:overview",
        section: "Navigate",
        title: "Fleet Overview",
        subtitle: `${fleet.clusters.length} registered clusters`,
        keywords: "home dashboard clusters fleet",
        visualId: "overview",
        run: () => navigate({ view: "overview", workspace: scopedWs }),
      });
    }
    out.push({
      id: "nav:workspaces",
      section: "Navigate",
      title: "Workspaces",
      subtitle: `${fleet.workspaces.length} tenant namespaces`,
      keywords: "namespaces tenancy quota",
      visualId: "workspaces",
      run: () => navigate({ view: "workspace" }),
    });
    out.push({
      id: "nav:metering",
      section: "Navigate",
      title: "Metering",
      subtitle: "Physical resource usage totals",
      keywords: "usage metrics gpu hours consumption",
      visualId: "metering",
      run: () => navigate({ view: "metering", workspace: scopedWs }),
    });
    out.push({
      id: "nav:settings",
      section: "Navigate",
      title: "Settings & Credentials",
      subtitle: "Sign-in, API keys, SSH public keys",
      keywords: "auth login token key ssh",
      visualId: "settings",
      run: () => navigate({ view: "settings" }),
    });

    // All 31 Layer 1 KubePort CRDs
    if (activeCluster) {
      for (const r of RESOURCES) {
        if (r.id === "workspaces") continue;
        const cat = CATEGORIES.find((c) => c.id === r.category);
        out.push({
          id: `res:${r.id}`,
          section: cat?.label ?? "Resources",
          title: r.label,
          subtitle: `${r.kind} · ${r.description}`,
          keywords: `${r.id} ${r.kind} ${r.singular} ${cat?.label ?? ""}`,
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

    // Workspace quick scope switchers
    if (fleet.workspaces.length > 0) {
      if (workspace) {
        out.push({
          id: "ws:all",
          section: "Workspace Scope",
          title: "Scope: All Workspaces",
          subtitle: "Show namespaced resources across all workspaces",
          keywords: "clear workspace filter all namespaces",
          visualId: "workspaces",
          run: () => {
            setWorkspace("");
            notify("Switched scope to all workspaces", "info");
          },
        });
      }
      for (const ws of fleet.workspaces) {
        if (ws === workspace) continue;
        out.push({
          id: `ws:${ws}`,
          section: "Workspace Scope",
          title: `Switch to workspace: ${ws}`,
          subtitle: "Filter namespaced resources to this workspace",
          keywords: `workspace namespace ${ws}`,
          visualId: "workspaces",
          run: () => {
            setWorkspace(ws);
            notify(`Workspace scope: ${ws}`, "info");
          },
        });
      }
    }

    // Cluster quick switchers (fleet mode)
    if (!standalone && fleet.clusters.length > 1) {
      for (const c of fleet.clusters) {
        out.push({
          id: `cluster:${c.name}`,
          section: "Clusters",
          title: c.displayName ? `${c.displayName} (${c.name})` : c.name,
          subtitle: `${c.connectMode} · ${c.phase || "Unknown"}`,
          keywords: `cluster ${c.name} ${c.region ?? ""}`,
          visualId: "resourcepools",
          run: () =>
            navigate({
              view: "cluster",
              cluster: c.name,
              tab: "resourcepools",
              workspace: scopedWs,
            }),
        });
      }
    }

    // Quick actions
    out.push({
      id: "act:terminal",
      section: "Actions",
      title: "Open Web Terminal",
      subtitle: "Connect to a sandbox claim via WebSocket exec",
      keywords: "shell exec console ssh",
      visualId: "devboxes",
      run: () => fleet.shell.openTerminal(),
    });
    out.push({
      id: "act:refresh",
      section: "Actions",
      title: "Refresh Cluster Inventory",
      subtitle: "Reload clusters, workspaces, and live telemetry",
      keywords: "reload sync poll",
      visualId: "resourcepools",
      run: () => {
        fleet.reload();
        notify("Refreshed cluster inventory", "info");
      },
    });
    out.push({
      id: "act:pause",
      section: "Actions",
      title: fleet.telemetry.paused ? "Resume Live Auto-Refresh" : "Pause Live Auto-Refresh",
      subtitle: "Toggle 30s background telemetry polling",
      keywords: "polling live pause resume",
      visualId: "metering",
      run: () => {
        fleet.telemetry.togglePause();
        notify(fleet.telemetry.paused ? "Live auto-refresh resumed" : "Live auto-refresh paused", "info");
      },
    });
    const themes: Array<{ mode: ThemeMode; label: string }> = [
      { mode: "light", label: "Appearance: Light Mode" },
      { mode: "dark", label: "Appearance: Dark Mode" },
      { mode: "system", label: "Appearance: Match System" },
    ];
    for (const t of themes) {
      out.push({
        id: `theme:${t.mode}`,
        section: "Actions",
        title: t.label,
        subtitle: "Switch console visual theme",
        keywords: `theme appearance color ${t.mode}`,
        visualId: "settings",
        run: () => {
          setThemeMode(t.mode);
          notify(t.label, "info");
        },
      });
    }

    return out;
  }, [fleet, activeCluster, workspace, setWorkspace]);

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
        aria-label="Command palette"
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
            placeholder="Jump to resource, workspace, cluster, or action…"
            spellCheck={false}
            autoComplete="off"
            onChange={(ev) => setQuery(ev.target.value)}
          />
          <kbd className="kbd">ESC</kbd>
        </div>

        <div ref={listRef} className="cmd-list" role="listbox">
          {filtered.length === 0 ? (
            <div className="cmd-empty">No matching commands for “{query}”</div>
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
            <kbd className="kbd">↑</kbd> <kbd className="kbd">↓</kbd> navigate
          </span>
          <span>
            <kbd className="kbd">↵</kbd> open
          </span>
          <span>
            <kbd className="kbd">⌘K</kbd> toggle
          </span>
        </div>
      </div>
    </div>
  );
}
