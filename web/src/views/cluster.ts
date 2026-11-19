/**
 * Cluster detail: live state, workloads per kind, and the connection facts an
 * operator needs when a cluster misbehaves.
 *
 * The workload tabs are driven by the hub's own kind table shape — `devboxes`,
 * `trainjobs`, and so on — so this page lists a kind the hub knows about
 * without knowing the CRD itself.
 */

import { clusterOverview, describe, listKind, type Cluster, type ProjectedObject } from "../api";
import { h } from "../dom";
import { href } from "../router";
import type { AppState } from "../main";
import { clusterPill, empty, meter, notice, pageHead, pill, timeAgo, type Tone } from "./shared";

const TABS: Array<{ id: string; kind: string; label: string; namespaced: boolean }> = [
  { id: "devboxes", kind: "devboxes", label: "DevBoxes", namespaced: true },
  { id: "trainjobs", kind: "trainjobs", label: "Train jobs", namespaced: true },
  { id: "inferservices", kind: "inferservices", label: "Inference", namespaced: true },
  { id: "sandboxclaims", kind: "sandboxclaims", label: "Sandboxes", namespaced: true },
  { id: "imagebuilds", kind: "imagebuilds", label: "Image builds", namespaced: true },
  { id: "resourcepools", kind: "resourcepools", label: "Resource pools", namespaced: false },
];

export function clusterView(state: AppState): HTMLElement {
  const cluster = state.clusters.find((c) => c.name === state.route.cluster);
  const main = h("main", { class: "main" });

  if (!cluster) {
    main.append(
      pageHead("Unknown cluster", "This cluster is not registered with the hub."),
      notice(`No ManagedCluster named ${state.route.cluster ?? "—"}.`, "Run `kpctl cluster list` to see what is registered.", "error"),
      h("div", { style: "margin-top:16px" }, h("a", { class: "btn", href: href({ view: "overview" }) }, "Back to fleet")),
    );
    return main;
  }

  const tab = TABS.find((t) => t.id === state.route.tab) ?? TABS[0];

  main.append(
    pageHead(
      `${cluster.displayName || cluster.name} · ${cluster.name}`,
      `${cluster.connectMode} mode${cluster.region ? " · " + cluster.region : ""}. Reads and writes are relayed as your API key's identity.`,
      [clusterPill(cluster)],
    ),
  );

  main.append(
    h(
      "div",
      { class: "detail-grid" },
      h("div", { class: "stack" }, workloadSection(cluster, tab)),
      h(
        "div",
        { class: "stack" },
        factsCard(cluster),
        podsCard(cluster.name),
      ),
    ),
  );

  return main;
}

function workloadSection(cluster: Cluster, tab: (typeof TABS)[number]): HTMLElement {
  const section = h("section", {});
  const tabsEl = h("div", { class: "tabs", role: "tablist", style: "margin-bottom:12px" });
  for (const t of TABS) {
    tabsEl.append(
      h(
        "button",
        {
          role: "tab",
          "aria-selected": String(t.id === tab.id),
          onclick: () => {
            window.location.hash = href({ view: "cluster", cluster: cluster.name, tab: t.id });
          },
        },
        t.label,
      ),
    );
  }

  const body = h("div", { class: "table-wrap" }, h("div", { class: "skeleton", style: "margin:20px" }));
  section.append(
    h("div", { class: "spread" }, h("div", { class: "eyebrow" }, "workloads"), tabsEl),
    body,
  );

  const workspace = tab.namespaced ? new URLSearchParams(window.location.search).get("workspace") ?? undefined : undefined;
  void (async () => {
    try {
      const list = await listKind(cluster.name, tab.kind, workspace);
      body.replaceWith(objectTable(list.items, tab.namespaced));
    } catch (err) {
      const e = describe(err);
      body.replaceWith(
        notice(e.code === "FORBIDDEN" ? "Your key may not read this kind here." : `Could not list ${tab.label.toLowerCase()}.`, e.hint ?? e.message, "error"),
      );
    }
  })();

  return section;
}

function objectTable(items: ProjectedObject[], showNamespace: boolean): HTMLElement {
  if (items.length === 0) {
    return h(
      "div",
      {},
      empty("Nothing here yet", "Objects appear as soon as the modules in this cluster create them."),
    );
  }
  const rows = items.map((o) =>
    h(
      "tr",
      {},
      h("td", {}, h("span", { class: "name" }, o.name)),
      showNamespace ? h("td", { class: "mono faint" }, o.namespace || "—") : null,
      h("td", {}, o.phase ? pill(String(o.phase), phaseClass(String(o.phase))) : h("span", { class: "faint" }, "—")),
      h("td", { class: "mono faint" }, timeAgo(o.createdAt)),
    ),
  );
  return h(
    "table",
    {},
    h(
      "thead",
      {},
      h("tr", {}, h("th", {}, "Name"), showNamespace ? h("th", {}, "Namespace") : null, h("th", {}, "Phase"), h("th", {}, "Age")),
    ),
    h("tbody", {}, ...rows),
  );
}

function phaseClass(phase: string): Tone {
  switch (phase.toLowerCase()) {
    case "running":
    case "ready":
    case "succeeded":
    case "bound":
      return "ready";
    case "pending":
    case "queued":
    case "starting":
      return "degraded";
    case "failed":
    case "error":
      return "failed";
    default:
      return "";
  }
}

function factsCard(c: Cluster): HTMLElement {
  const rows: Array<[string, string]> = [
    ["connect mode", c.connectMode],
    ["phase", c.phase || "Unknown"],
    ["kubernetes", c.kubernetesVersion || "—"],
    ["region", c.region || "—"],
    ["agent", c.connectMode === "Tunnel" ? (c.agentConnected ? "connected" : "disconnected") : "n/a (direct)"],
  ];
  return h(
    "div",
    { class: "card" },
    h("div", { class: "eyebrow", style: "margin-bottom:10px" }, "connection"),
    ...rows.map(([k, v]) =>
      h(
        "div",
        { class: "spread", style: "padding:6px 0;border-bottom:1px solid var(--hairline-soft)" },
        h("span", { class: "muted" }, k),
        h("span", { class: "mono" }, v),
      ),
    ),
    (c.enabledCapabilities?.length ?? 0) > 0
      ? h("div", { class: "row", style: "margin-top:12px" }, ...c.enabledCapabilities!.map((cap) => pill(cap)))
      : null,
  );
}

function podsCard(name: string): HTMLElement {
  const card = h("div", { class: "card" }, h("div", { class: "eyebrow" }, "pods"));
  void (async () => {
    try {
      const o = await clusterOverview(name);
      if (!o.pods) {
        card.append(h("div", { class: "mono muted", style: "margin-top:10px" }, "unavailable"));
        return;
      }
      card.append(meter("running / total", o.pods.running, o.pods.total));
    } catch (err) {
      card.append(h("div", { class: "mono muted", style: "margin-top:10px" }, describe(err).message));
    }
  })();
  return card;
}
