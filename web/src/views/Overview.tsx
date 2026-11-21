/**
 * Fleet overview: the page an operator opens first.
 *
 * It answers three questions in order — is the fleet reachable, where is the
 * capacity, and what is running — because a broken hub makes the other two
 * meaningless. Capacity comes from each Ready cluster's overview endpoint; the
 * console asks at most a handful of clusters so a large fleet does not turn one
 * page load into a hundred requests.
 *
 * The cards render before the pod counts resolve: the container is a grid of
 * skeletons, each replaced by its own meter as that one cluster answers. A slow
 * cluster holds up only its own card.
 */

import { useEffect, useState } from "react";
import { clusterOverview, type Cluster } from "../api";
import { href } from "../router";
import type { ViewProps } from "../viewprops";
import { ClusterPill, Empty, Metric, Notice, Pill } from "../ui";

const MAX_OVERVIEWS = 8;

interface ClusterLoad {
  name: string;
  podsRunning: number;
  podsTotal: number;
  error?: string;
}

export function OverviewView({ fleet }: ViewProps) {
  const { clusters, error } = fleet;
  const ready = clusters.filter((c) => c.ready);
  const tunneled = clusters.filter((c) => c.connectMode === "Tunnel" && c.agentConnected);
  const [loads, setLoads] = useState<Record<string, ClusterLoad>>({});

  // Re-ask whenever the fleet itself changes: a cluster that just went Ready
  // should get its capacity meter on the same tick.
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

  return (
    <main className="main">
      <section className="hero">
        <div className="eyebrow">global aggregation plane</div>
        <h1>Every cluster, one surface.</h1>
        <p className="lede">
          kp-hub relays your identity to every registered compute cluster. Writes land in the cluster's own API server as
          you, so what you see here is what the reconcilers see.
        </p>
        <div className="row" style={{ marginTop: 20 }}>
          <Pillar label="Ready clusters" value={`${ready.length}/${clusters.length}`} />
          <Pillar label="Agents live" value={String(tunneled.length)} />
          <Pillar label="Tunnel mode" value={String(clusters.filter((c) => c.connectMode === "Tunnel").length)} />
        </div>
      </section>

      {error ? (
        <div style={{ marginBottom: 24 }}>
          <Notice
            kind="error"
            message={`Fleet unavailable: ${error}`}
            hint="The hub may be starting, or your API key may have been rotated."
          />
        </div>
      ) : null}

      <div className="grid metrics" style={{ marginBottom: 24 }}>
        <Metric label="Registered clusters" value={String(clusters.length)} />
        <Metric
          label="Ready"
          value={String(ready.length)}
          foot={ready.length === clusters.length ? "all reachable" : `${clusters.length - ready.length} not answering`}
        />
        <Metric label="Live agents" value={String(tunneled.length)} foot="outbound mTLS tunnels" />
      </div>

      <section>
        <div className="spread" style={{ marginBottom: 12 }}>
          <h2>Clusters</h2>
          <a href={href({ view: "workspace" })} className="btn">
            Browse workspaces
          </a>
        </div>
        {clusters.length === 0 ? (
          <Empty
            title="No clusters registered"
            body="Register one with `kpctl cluster join --name <cluster>` and commit the printed Helm values."
          />
        ) : (
          <div className="grid clusters">
            {[...clusters]
              .sort((a, b) => a.name.localeCompare(b.name))
              .map((c) => (
                <ClusterCard key={c.name} cluster={c} load={loads[c.name]} />
              ))}
          </div>
        )}
      </section>
    </main>
  );
}

function Pillar({ label, value }: { label: string; value: string }) {
  return (
    <div className="card" style={{ padding: "12px 16px", boxShadow: "none", background: "transparent" }}>
      <div style={{ fontSize: 22, fontWeight: 600, letterSpacing: "-0.03em", fontVariantNumeric: "tabular-nums" }}>{value}</div>
      <div className="eyebrow">{label}</div>
    </div>
  );
}

function ClusterCard({ cluster, load }: { cluster: Cluster; load?: ClusterLoad }) {
  const caps = cluster.enabledCapabilities ?? [];
  return (
    <a className="card interactive" href={href({ view: "cluster", cluster: cluster.name })} style={{ display: "block", color: "inherit" }}>
      <div className="card-head">
        <div>
          <span className="card-title">{cluster.displayName || cluster.name}</span>
          <div className="card-meta">{[cluster.name, cluster.region, cluster.kubernetesVersion].filter(Boolean).join(" · ")}</div>
        </div>
        <ClusterPill cluster={cluster} />
      </div>
      <div className="row" style={{ marginBottom: 4 }}>
        <Pill label={cluster.connectMode === "Tunnel" ? "Tunnel" : cluster.connectMode === "Local" ? "Local" : "Direct"} />
        {caps.slice(0, 3).map((cap) => (
          <Pill key={cap} label={cap} />
        ))}
        {caps.length > 3 ? <Pill label={`+${caps.length - 3}`} /> : null}
      </div>
      {load ? (
        <Capacity load={load} />
      ) : (
        <div className="capacity">
          <div className="skeleton" style={{ marginTop: 14, width: "70%" }} />
        </div>
      )}
    </a>
  );
}

function Capacity({ load }: { load: ClusterLoad }) {
  if (load.error) {
    return (
      <div className="capacity mono" style={{ marginTop: 14, color: "var(--warning-deep)" }}>
        pods unavailable
      </div>
    );
  }
  const pct = load.podsTotal ? Math.round((load.podsRunning / load.podsTotal) * 100) : 0;
  return (
    <div className="capacity">
      <div className="meter-row">
        <span className="label">running pods</span>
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
