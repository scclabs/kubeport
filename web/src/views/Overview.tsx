/**
 * Fleet overview: macOS-styled summary of all registered compute clusters.
 */

import { useEffect, useMemo, useState } from "react";
import { clusterOverview, type Cluster } from "../api";
import { href } from "../router";
import type { ViewProps } from "../viewprops";
import {
  ClusterPill,
  Empty,
  Metric,
  Notice,
  Pill,
  SearchPill,
  SegmentedControl,
  ViewToolbar,
} from "../ui";
import { RefreshIcon } from "../icons";
import { useI18n } from "../i18n";

const MAX_OVERVIEWS = 8;

interface ClusterLoad {
  name: string;
  podsRunning: number;
  podsTotal: number;
  error?: string;
}

type ClusterFilter = "all" | "ready" | "tunnel" | "direct";

export function OverviewView({ fleet }: ViewProps) {
  const { t } = useI18n();
  const { clusters, error } = fleet;
  const ready = clusters.filter((c) => c.ready);
  const tunneled = clusters.filter((c) => c.connectMode === "Tunnel" && c.agentConnected);
  const [loads, setLoads] = useState<Record<string, ClusterLoad>>({});
  const [search, setSearch] = useState("");
  const [modeFilter, setModeFilter] = useState<ClusterFilter>("all");

  const fingerprint = clusters.map((c) => `${c.name}:${c.ready}`).join(",");
  useEffect(() => {
    let alive = true;
    const candidates = clusters.filter((c) => c.ready).slice(0, MAX_OVERVIEWS);
    void Promise.all(
      candidates.map(async (c): Promise<ClusterLoad> => {
        try {
          const o = await clusterOverview(c.name);
          return { name: c.name, podsRunning: o.pods?.running ?? 0, podsTotal: o.pods?.total ?? 0 };
        } catch (err) {
          return {
            name: c.name,
            podsRunning: 0,
            podsTotal: 0,
            error: err instanceof Error ? err.message : String(err),
          };
        }
      }),
    ).then((results) => {
      if (!alive) {
        return;
      }
      const next: Record<string, ClusterLoad> = {};
      for (const load of results) {
        next[load.name] = load;
      }
      setLoads(next);
    });
    return () => {
      alive = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [fingerprint]);

  const filteredClusters = useMemo(() => {
    const q = search.trim().toLowerCase();
    return [...clusters]
      .sort((a, b) => a.name.localeCompare(b.name))
      .filter((c) => {
        if (modeFilter === "ready" && !c.ready) return false;
        if (modeFilter === "tunnel" && c.connectMode !== "Tunnel") return false;
        if (modeFilter === "direct" && c.connectMode === "Tunnel") return false;
        if (!q) return true;
        return (
          c.name.toLowerCase().includes(q) ||
          (c.displayName ?? "").toLowerCase().includes(q) ||
          (c.region ?? "").toLowerCase().includes(q)
        );
      });
  }, [clusters, search, modeFilter]);

  useEffect(() => {
    fleet.shell.setStatusText(
      `${t("nav.overview")} · ${filteredClusters.length}/${clusters.length} · ${ready.length} ${t("common.ready")}`,
    );
  }, [filteredClusters.length, clusters.length, ready.length, fleet.shell, t]);

  return (
    <>
      <ViewToolbar
        title={t("nav.overview")}
        subtitle={`${clusters.length} ${t("shell.clusters")} · ${ready.length} ${t("common.ready")} · ${tunneled.length} agents`}
        fleet={fleet}
        controls={
          <>
            <SearchPill
              value={search}
              onChange={setSearch}
              placeholder={t("common.search")}
              ariaLabel={t("common.search")}
            />
            <SegmentedControl<ClusterFilter>
              value={modeFilter}
              onChange={setModeFilter}
              ariaLabel={t("shell.clusters")}
              options={[
                { id: "all", label: t("common.all") },
                { id: "ready", label: t("common.ready"), count: ready.length },
                { id: "tunnel", label: "Tunnel" },
                { id: "direct", label: "Direct" },
              ]}
            />
            <button
              type="button"
              className="icon-btn"
              onClick={fleet.reload}
              title={t("common.refresh")}
              aria-label={t("common.refresh")}
            >
              <RefreshIcon />
            </button>
            <a href={href({ view: "workspace" })} className="btn pill-btn">
              {t("nav.workspaces")}
            </a>
          </>
        }
      />

      <div className="pane-scroll">
        <div className="pane-pad stack">
          {error ? (
            <Notice
              kind="error"
              message={`Fleet unavailable: ${error}`}
              hint="The hub may be starting, or your API key may have been rotated."
            />
          ) : null}

          <div className="grid metrics">
            <Metric label={t("shell.clusters")} value={String(clusters.length)} />
            <Metric
              label={t("common.ready")}
              value={String(ready.length)}
              foot={ready.length === clusters.length ? "all reachable" : `${clusters.length - ready.length} not answering`}
            />
            <Metric label="Live agents" value={String(tunneled.length)} foot="outbound mTLS tunnels" />
            <Metric label={t("nav.workspaces")} value={String(fleet.workspaces.length)} foot="isolated namespaces" />
          </div>

          <section>
            {filteredClusters.length === 0 ? (
              <Empty
                title={clusters.length > 0 ? "No matching clusters" : "No clusters registered"}
                body={
                  clusters.length > 0
                    ? "Adjust your search or filter to see other clusters."
                    : "Register one with `kpctl cluster join --name <cluster>` and commit the printed Helm values."
                }
              />
            ) : (
              <div className="grid clusters">
                {filteredClusters.map((c) => (
                  <ClusterCard key={c.name} cluster={c} load={loads[c.name]} />
                ))}
              </div>
            )}
          </section>
        </div>
      </div>
    </>
  );
}

function ClusterCard({ cluster, load }: { cluster: Cluster; load?: ClusterLoad }) {
  const caps = cluster.enabledCapabilities ?? [];
  return (
    <a
      className="card interactive"
      href={href({ view: "cluster", cluster: cluster.name })}
      style={{ display: "block", color: "inherit" }}
    >
      <div className="card-head">
        <div>
          <span className="card-title">{cluster.displayName || cluster.name}</span>
          <div className="card-meta">
            {[cluster.name, cluster.region, cluster.kubernetesVersion].filter(Boolean).join(" · ")}
          </div>
        </div>
        <ClusterPill cluster={cluster} />
      </div>
      <div className="row" style={{ marginBottom: 4, gap: 5 }}>
        <Pill
          label={
            cluster.connectMode === "Tunnel"
              ? "Tunnel"
              : cluster.connectMode === "Local"
                ? "Local"
                : "Direct"
          }
        />
        {caps.slice(0, 3).map((cap) => (
          <Pill key={cap} label={cap} />
        ))}
        {caps.length > 3 ? <Pill label={`+${caps.length - 3}`} /> : null}
      </div>
      {load ? (
        <Capacity load={load} />
      ) : (
        <div className="capacity">
          <div className="skeleton" style={{ marginTop: 12, width: "70%" }} />
        </div>
      )}
    </a>
  );
}

function Capacity({ load }: { load: ClusterLoad }) {
  if (load.error) {
    return (
      <div className="capacity mono" style={{ marginTop: 12, color: "var(--warning-deep)" }}>
        pods unavailable
      </div>
    );
  }
  const pct = load.podsTotal ? Math.round((load.podsRunning / load.podsTotal) * 100) : 0;
  return (
    <div className="capacity">
      <div className="meter-row">
        <span className="label">Running pods</span>
        <span className="value">
          {load.podsRunning}/{load.podsTotal}
        </span>
      </div>
      <div className="meter">
        <span style={{ width: `${pct}%` }} />
      </div>
    </div>
  );
}
