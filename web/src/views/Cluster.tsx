/**
 * Cluster detail: live state, workloads per kind, and the connection facts an
 * operator needs when a cluster misbehaves.
 *
 * The workload tabs are driven by the hub's own kind table shape — `devboxes`,
 * `trainjobs`, and so on — so this page lists a kind the hub knows about
 * without knowing the CRD itself. Namespaced kinds are scoped by the workspace
 * selector in the top bar, which reaches the hub both as a query parameter and
 * as the `X-Kubeport-Workspace` header.
 */

import { clusterOverview, listKind, type Cluster, type ProjectedObject } from "../api";
import { href, navigate } from "../router";
import { useAsync } from "../useAsync";
import type { ViewProps } from "../viewprops";
import { ClusterPill, Empty, Meter, Notice, PageHead, Pill, phaseToneForObject, timeAgo } from "../ui";

const TABS: Array<{ id: string; kind: string; label: string; namespaced: boolean }> = [
  { id: "devboxes", kind: "devboxes", label: "DevBoxes", namespaced: true },
  { id: "trainjobs", kind: "trainjobs", label: "Train jobs", namespaced: true },
  { id: "inferservices", kind: "inferservices", label: "Inference", namespaced: true },
  { id: "sandboxclaims", kind: "sandboxclaims", label: "Sandboxes", namespaced: true },
  { id: "imagebuilds", kind: "imagebuilds", label: "Image builds", namespaced: true },
  { id: "resourcepools", kind: "resourcepools", label: "Resource pools", namespaced: false },
];

export function ClusterView({ route, fleet, workspace }: ViewProps) {
  const cluster = fleet.clusters.find((c) => c.name === route.cluster);

  if (!cluster) {
    return (
      <main className="main">
        <PageHead title="Unknown cluster" lede="This cluster is not registered with the hub." />
        <Notice
          kind="error"
          message={`No ManagedCluster named ${route.cluster ?? "—"}.`}
          hint="Run `kpctl cluster list` to see what is registered."
        />
        <div style={{ marginTop: 16 }}>
          <a className="btn" href={href({ view: "overview" })}>
            Back to fleet
          </a>
        </div>
      </main>
    );
  }

  const tab = TABS.find((t) => t.id === route.tab) ?? TABS[0];

  return (
    <main className="main">
      <PageHead
        title={`${cluster.displayName || cluster.name} · ${cluster.name}`}
        lede={`${cluster.connectMode} mode${cluster.region ? " · " + cluster.region : ""}. Reads and writes are relayed as your API key's identity.`}
        actions={<ClusterPill cluster={cluster} />}
      />
      <div className="detail-grid">
        <div className="stack">
          <Workloads cluster={cluster.name} tab={tab} workspace={workspace} />
        </div>
        <div className="stack">
          <Facts cluster={cluster} />
          <Pods cluster={cluster.name} />
        </div>
      </div>
    </main>
  );
}

function Workloads({
  cluster,
  tab,
  workspace,
}: {
  cluster: string;
  tab: (typeof TABS)[number];
  workspace: string;
}) {
  const scope = tab.namespaced ? workspace || undefined : undefined;
  const list = useAsync(() => listKind(cluster, tab.kind, scope), [cluster, tab.kind, scope]);

  return (
    <section>
      <div className="spread">
        <div className="eyebrow">workloads</div>
        <div className="tabs" role="tablist">
          {TABS.map((t) => (
            <button
              key={t.id}
              role="tab"
              aria-selected={t.id === tab.id}
              onClick={() => navigate({ view: "cluster", cluster, tab: t.id, workspace: workspace || undefined })}
            >
              {t.label}
            </button>
          ))}
        </div>
      </div>
      <div className="table-wrap" style={{ marginTop: 12 }}>
        {list.pending && !list.data ? (
          <div className="skeleton" style={{ margin: 20 }} />
        ) : list.error ? (
          <div style={{ padding: 12 }}>
            <Notice
              kind="error"
              message={
                list.error.code === "FORBIDDEN"
                  ? "Your key may not read this kind here."
                  : `Could not list ${tab.label.toLowerCase()}.`
              }
              hint={list.error.hint ?? list.error.message}
            />
          </div>
        ) : (
          <ObjectTable items={list.data?.items ?? []} showNamespace={tab.namespaced} />
        )}
      </div>
    </section>
  );
}

function ObjectTable({ items, showNamespace }: { items: ProjectedObject[]; showNamespace: boolean }) {
  if (items.length === 0) {
    return (
      <div style={{ padding: 12 }}>
        <Empty title="Nothing here yet" body="Objects appear as soon as the modules in this cluster create them." />
      </div>
    );
  }
  return (
    <table>
      <thead>
        <tr>
          <th>Name</th>
          {showNamespace ? <th>Namespace</th> : null}
          <th>Phase</th>
          <th>Age</th>
        </tr>
      </thead>
      <tbody>
        {items.map((o) => (
          <tr key={`${o.namespace ?? ""}/${o.name}`}>
            <td>
              <span className="name">{o.name}</span>
            </td>
            {showNamespace ? <td className="mono faint">{o.namespace || "—"}</td> : null}
            <td>{o.phase ? <Pill label={String(o.phase)} tone={phaseToneForObject(String(o.phase))} /> : <span className="faint">—</span>}</td>
            <td className="mono faint">{timeAgo(o.createdAt)}</td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}

function Facts({ cluster }: { cluster: Cluster }) {
  const caps = cluster.enabledCapabilities ?? [];
  const rows: Array<[string, string]> = [
    ["connect mode", cluster.connectMode],
    ["phase", cluster.phase || "Unknown"],
    ["kubernetes", cluster.kubernetesVersion || "—"],
    ["region", cluster.region || "—"],
    ["agent", cluster.connectMode === "Tunnel" ? (cluster.agentConnected ? "connected" : "disconnected") : "n/a (direct)"],
  ];
  return (
    <div className="card">
      <div className="eyebrow" style={{ marginBottom: 10 }}>
        connection
      </div>
      {rows.map(([k, v]) => (
        <div key={k} className="spread" style={{ padding: "6px 0", borderBottom: "1px solid var(--hairline-soft)" }}>
          <span className="muted">{k}</span>
          <span className="mono">{v}</span>
        </div>
      ))}
      {caps.length > 0 ? (
        <div className="row" style={{ marginTop: 12 }}>
          {caps.map((cap) => (
            <Pill key={cap} label={cap} />
          ))}
        </div>
      ) : null}
    </div>
  );
}

function Pods({ cluster }: { cluster: string }) {
  const overview = useAsync(() => clusterOverview(cluster), [cluster]);
  return (
    <div className="card">
      <div className="eyebrow">pods</div>
      <div style={{ marginTop: 10 }}>
        {overview.pending && !overview.data ? (
          <div className="skeleton" style={{ width: "60%" }} />
        ) : overview.error ? (
          <div className="mono muted">{overview.error.message}</div>
        ) : overview.data?.pods ? (
          <Meter label="running / total" used={overview.data.pods.running} total={overview.data.pods.total} />
        ) : (
          <div className="mono muted">unavailable</div>
        )}
      </div>
    </div>
  );
}
