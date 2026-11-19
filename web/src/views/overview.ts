/**
 * Fleet overview: the page an operator opens first.
 *
 * It answers three questions in order — is the fleet reachable, where is the
 * capacity, and what is running — because a broken hub makes the other two
 * meaningless. Capacity comes from each Ready cluster's overview endpoint; the
 * console asks at most a handful of clusters so a large fleet does not turn one
 * page load into a hundred requests.
 */

import { clusterOverview, type Cluster } from "../api";
import { h } from "../dom";
import { href } from "../router";
import type { AppState } from "../main";
import { clusterPill, empty, metric, notice, pill } from "./shared";

const MAX_OVERVIEWS = 8;

interface ClusterLoad {
  name: string;
  podsRunning: number;
  podsTotal: number;
  error?: string;
}

export function overviewView(state: AppState): HTMLElement {
  const main = h("main", { class: "main" });
  const ready = state.clusters.filter((c) => c.ready);
  const tunneled = state.clusters.filter((c) => c.connectMode === "Tunnel" && c.agentConnected);

  main.append(
    h(
      "section",
      { class: "hero" },
      h("div", { class: "eyebrow" }, "global aggregation plane"),
      h("h1", {}, "Every cluster, one surface."),
      h(
        "p",
        { class: "lede" },
        "kp-hub relays your identity to every registered compute cluster. Writes land in the cluster's own API server as you, so what you see here is what the reconcilers see.",
      ),
      h(
        "div",
        { class: "row", style: "margin-top:20px" },
        pillar("Ready clusters", `${ready.length}/${state.clusters.length}`),
        pillar("Agents live", String(tunneled.length)),
        pillar("Tunnel mode", String(state.clusters.filter((c) => c.connectMode === "Tunnel").length)),
      ),
    ),
  );

  if (state.error) {
    main.append(notice(`Fleet unavailable: ${state.error}`, "The hub may be starting, or your API key may have been rotated.", "error"));
  }

  main.append(
    h(
      "div",
      { class: "grid metrics", style: "margin-bottom:24px" },
      metric("Registered clusters", String(state.clusters.length)),
      metric("Ready", String(ready.length), ready.length === state.clusters.length ? "all reachable" : `${state.clusters.length - ready.length} not answering`),
      metric("Live agents", String(tunneled.length), "outbound mTLS tunnels"),
    ),
  );

  const clusterGrid = h("div", { class: "grid clusters" });
  const loads = new Map<string, ClusterLoad>();
  main.append(
    h(
      "section",
      {},
      h(
        "div",
        { class: "spread", style: "margin-bottom:12px" },
        h("h2", {}, "Clusters"),
        h("a", { href: "#/workspaces", class: "btn" }, "Browse workspaces"),
      ),
      state.clusters.length === 0 ? empty("No clusters registered", "Register one with `kpctl cluster join --name <cluster>` and commit the printed Helm values.") : clusterGrid,
    ),
  );

  for (const c of [...state.clusters].sort((a, b) => a.name.localeCompare(b.name))) {
    clusterGrid.append(clusterCard(c, loads.get(c.name)));
  }

  // Fill the pod counts after first paint: the cards are useful before this
  // resolves, and a slow cluster must not hold up the rest of the page.
  void (async () => {
    const candidates = state.clusters.filter((c) => c.ready).slice(0, MAX_OVERVIEWS);
    const results = await Promise.all(
      candidates.map(async (c) => {
        try {
          const o = await clusterOverview(c.name);
          return { name: c.name, podsRunning: o.pods?.running ?? 0, podsTotal: o.pods?.total ?? 0 } satisfies ClusterLoad;
        } catch (err) {
          return { name: c.name, podsRunning: 0, podsTotal: 0, error: err instanceof Error ? err.message : String(err) } satisfies ClusterLoad;
        }
      }),
    );
    for (const load of results) {
      loads.set(load.name, load);
    }
    for (const c of state.clusters) {
      const existing = clusterGrid.querySelector(`[data-cluster="${CSS.escape(c.name)}"] .capacity`);
      const load = loads.get(c.name);
      if (!existing || !load) {
        continue;
      }
      existing.replaceWith(capacityBlock(load));
    }
  })();

  return main;
}

function pillar(label: string, value: string): HTMLElement {
  return h(
    "div",
    { class: "card", style: "padding:12px 16px;box-shadow:none;background:transparent" },
    h("div", { style: "font-size:22px;font-weight:600;letter-spacing:-0.03em;font-variant-numeric:tabular-nums" }, value),
    h("div", { class: "eyebrow" }, label),
  );
}

function clusterCard(c: Cluster, load?: ClusterLoad): HTMLElement {
  const card = h(
    "a",
    {
      class: "card interactive",
      href: href({ view: "cluster", cluster: c.name }),
      "data-cluster": c.name,
      style: "display:block;color:inherit",
    },
    h(
      "div",
      { class: "card-head" },
      h(
        "div",
        {},
        h("span", { class: "card-title" }, c.displayName || c.name),
        h("div", { class: "card-meta" }, [c.name, c.region, c.kubernetesVersion].filter(Boolean).join(" · ")),
      ),
      clusterPill(c),
    ),
    h(
      "div",
      { class: "row", style: "margin-bottom:4px" },
      pill(c.connectMode === "Tunnel" ? "Tunnel" : "Direct"),
      ...(c.enabledCapabilities ?? []).slice(0, 3).map((cap) => pill(cap)),
      (c.enabledCapabilities?.length ?? 0) > 3 ? pill(`+${c.enabledCapabilities!.length - 3}`) : null,
    ),
    load ? capacityBlock(load) : h("div", { class: "capacity" }, h("div", { class: "skeleton", style: "margin-top:14px;width:70%" })),
  );
  return card;
}

function capacityBlock(load: ClusterLoad): HTMLElement {
  if (load.error) {
    return h("div", { class: "capacity mono", style: "margin-top:14px;color:var(--warning-deep)" }, "pods unavailable");
  }
  return h(
    "div",
    { class: "capacity" },
    h(
      "div",
      { class: "meter-row" },
      h("span", { class: "label" }, "running pods"),
      h("span", { class: "value" }, `${load.podsRunning}/${load.podsTotal}`),
    ),
    h("div", { class: "meter" }, h("span", { style: `width:${load.podsTotal ? Math.round((load.podsRunning / load.podsTotal) * 100) : 0}%` })),
  );
}
