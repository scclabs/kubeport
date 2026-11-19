/**
 * Workspace view: what one tenant owns across the whole fleet.
 *
 * This is the question no single cluster can answer — "where did I put my
 * run?" — so the page is a per-cluster column of object counts, with a jump
 * into the cluster page for the details.
 */

import { describe, workspaceOverview, type WorkspaceOverview } from "../api";
import { h } from "../dom";
import { href } from "../router";
import type { AppState } from "../main";
import { empty, notice, pageHead, pill } from "./shared";

export function workspaceView(state: AppState): HTMLElement {
  const workspace = state.route.workspace;
  const main = h("main", { class: "main" });

  if (!workspace) {
    main.append(
      pageHead(
        "Workspaces",
        "Workspaces are namespaces. Pick one to see its objects in every cluster the hub can reach.",
      ),
      picker(),
    );
    return main;
  }

  main.append(
    pageHead(
      workspace,
      "Live object counts per cluster for this tenant. Counts come from the spoke API as your identity, so anything RBAC hides is absent here too.",
      [h("a", { class: "btn", href: "#/workspaces" }, "Change workspace")],
    ),
  );

  const body = h("div", { class: "grid clusters" }, h("div", { class: "card" }, h("div", { class: "skeleton", style: "width:60%" })));
  main.append(body);

  void (async () => {
    try {
      const o = await workspaceOverview(workspace);
      body.replaceChildren(...renderOverview(o));
    } catch (err) {
      const e = describe(err);
      body.replaceChildren(notice(e.message, e.hint ?? e.code, "error"));
    }
  })();

  return main;
}

function picker(): HTMLElement {
  const input = h("input", {
    type: "text",
    placeholder: "workspace name",
    "aria-label": "Workspace name",
    style: "width:260px",
  }) as HTMLInputElement;

  const go = () => {
    const value = input.value.trim();
    if (value) {
      window.location.hash = href({ view: "workspace", workspace: value });
    }
  };
  input.addEventListener("keydown", (ev) => {
    if ((ev as KeyboardEvent).key === "Enter") {
      go();
    }
  });

  return h(
    "div",
    { class: "card", style: "max-width:520px" },
    h("div", { class: "eyebrow", style: "margin-bottom:10px" }, "open a workspace"),
    h(
      "div",
      { class: "row" },
      input,
      h("button", { class: "btn primary", onclick: go }, "Open"),
    ),
    h(
      "p",
      { class: "mono muted", style: "margin:12px 0 0" },
      "Namespaces follow the workspace: `kpctl workspace use <name>` sets the same value for the CLI.",
    ),
  );
}

function renderOverview(o: WorkspaceOverview): HTMLElement[] {
  if (o.clusters.length === 0) {
    return [empty("No clusters registered", "A workspace can only be read once the hub knows at least one cluster.")];
  }
  return o.clusters.map((c) => {
    const entries = Object.entries(c.objects ?? {}).sort(([a], [b]) => a.localeCompare(b));
    const total = entries.reduce((sum, [, n]) => sum + n, 0);
    return h(
      "a",
      {
        class: "card interactive",
        href: href({ view: "cluster", cluster: c.cluster }),
        style: "display:block;color:inherit",
      },
      h(
        "div",
        { class: "card-head" },
        h(
          "div",
          {},
          h("span", { class: "card-title" }, c.cluster),
          h("div", { class: "card-meta" }, `namespace ${o.namespace}`),
        ),
        c.ready ? pill(`${total} objects`, "ready") : pill("not ready", "degraded"),
      ),
      c.error
        ? h("div", { class: "mono", style: "color:var(--warning-deep);margin-top:8px" }, c.error)
        : entries.length === 0
          ? h("div", { class: "mono muted", style: "margin-top:8px" }, "nothing in this workspace here")
          : h(
              "div",
              { class: "grid", style: "grid-template-columns:repeat(2,minmax(0,1fr));gap:8px" },
              ...entries.map(([kind, n]) =>
                h(
                  "div",
                  { class: "spread", style: "padding:6px 0;border-bottom:1px solid var(--hairline-soft)" },
                  h("span", { class: "mono muted" }, kind),
                  h("span", { class: "mono" }, String(n)),
                ),
              ),
            ),
    );
  });
}
