/**
 * Workspace view: what one tenant owns across the whole fleet.
 *
 * This is the question no single cluster can answer — "where did I put my
 * run?" — so the page is a per-cluster column of object counts, with a jump
 * into the cluster page for the details. Opening a workspace here also sets the
 * top-bar selector, so the cluster pages that follow are scoped to it.
 */

import { useState } from "react";
import { getKind, workspaceOverview } from "../api";
import { href, navigate } from "../router";
import { useAsync } from "../useAsync";
import type { ViewProps } from "../viewprops";
import { Empty, Notice, PageHead, Pill } from "../ui";

export function WorkspaceView({ route, setWorkspace }: ViewProps) {
  const workspace = route.workspace;

  if (!workspace) {
    return (
      <main className="main">
        <PageHead
          title="Workspaces"
          lede="Workspaces are namespaces. Pick one to see its objects in every cluster the hub can reach."
        />
        <Picker
          onOpen={(value) => {
            setWorkspace(value);
            navigate({ view: "workspace", workspace: value });
          }}
        />
      </main>
    );
  }

  return (
    <main className="main">
      <PageHead
        title={workspace}
        lede="Live object counts per cluster for this tenant. Counts come from the spoke API as your identity, so anything RBAC hides is absent here too."
        actions={
          <a className="btn" href={href({ view: "workspace" })}>
            Change workspace
          </a>
        }
      />
      <Overview workspace={workspace} />
      <Policy workspace={workspace} />
    </main>
  );
}

function Picker({ onOpen }: { onOpen: (workspace: string) => void }) {
  const [value, setValue] = useState("");
  const go = () => {
    const name = value.trim();
    if (name) {
      onOpen(name);
    }
  };
  return (
    <div className="card" style={{ maxWidth: 520 }}>
      <div className="eyebrow" style={{ marginBottom: 10 }}>
        open a workspace
      </div>
      <div className="row">
        <input
          type="text"
          placeholder="workspace name"
          aria-label="Workspace name"
          value={value}
          spellCheck={false}
          autoComplete="off"
          style={{ width: 260 }}
          onChange={(ev) => setValue(ev.target.value)}
          onKeyDown={(ev) => {
            if (ev.key === "Enter") {
              go();
            }
          }}
        />
        <button className="btn primary" onClick={go}>
          Open
        </button>
      </div>
      <p className="mono muted" style={{ margin: "12px 0 0" }}>
        Namespaces follow the workspace: `kpctl workspace use &lt;name&gt;` sets the same value for the CLI.
      </p>
    </div>
  );
}

function Overview({ workspace }: { workspace: string }) {
  const overview = useAsync(() => workspaceOverview(workspace), [workspace]);

  if (overview.pending && !overview.data) {
    return (
      <div className="grid clusters">
        <div className="card">
          <div className="skeleton" style={{ width: "60%" }} />
        </div>
      </div>
    );
  }
  if (overview.error) {
    return <Notice kind="error" message={overview.error.message} hint={overview.error.hint ?? overview.error.code} />;
  }
  const o = overview.data;
  if (!o || o.clusters.length === 0) {
    return <Empty title="No clusters registered" body="A workspace can only be read once the hub knows at least one cluster." />;
  }
  return (
    <div className="grid clusters">
      {o.clusters.map((c) => {
        const entries = Object.entries(c.objects ?? {}).sort(([a], [b]) => a.localeCompare(b));
        const total = entries.reduce((sum, [, n]) => sum + n, 0);
        return (
          <a
            key={c.cluster}
            className="card interactive"
            href={href({ view: "cluster", cluster: c.cluster, workspace })}
            style={{ display: "block", color: "inherit" }}
          >
            <div className="card-head">
              <div>
                <span className="card-title">{c.cluster}</span>
                <div className="card-meta">namespace {o.namespace}</div>
              </div>
              {c.ready ? <Pill label={`${total} objects`} tone="ready" /> : <Pill label="not ready" tone="degraded" />}
            </div>
            {c.error ? (
              <div className="mono" style={{ color: "var(--warning-deep)", marginTop: 8 }}>
                {c.error}
              </div>
            ) : entries.length === 0 ? (
              <div className="mono muted" style={{ marginTop: 8 }}>
                nothing in this workspace here
              </div>
            ) : (
              <div className="grid" style={{ gridTemplateColumns: "repeat(2,minmax(0,1fr))", gap: 8 }}>
                {entries.map(([kind, n]) => (
                  <div key={kind} className="spread" style={{ padding: "6px 0", borderBottom: "1px solid var(--hairline-soft)" }}>
                    <span className="mono muted">{kind}</span>
                    <span className="mono">{n}</span>
                  </div>
                ))}
              </div>
            )}
          </a>
        );
      })}
    </div>
  );
}

/** The subset of WorkspaceSpec the console renders. */
interface WorkspaceDoc {
  displayName?: string;
  members?: Array<{ name: string; role: string; sshPublicKeys?: string[] }>;
  resourcePools?: string[];
  storagePools?: string[];
  imageRegistry?: string;
  quota?: {
    maxGPUHoursPerMonth?: number;
    maxStorageGiB?: number;
    maxConcurrentJobs?: number;
    maxSandboxConcurrency?: number;
  };
}

/**
 * Policy is the tenant's membership and limits, read from the Workspace CRD.
 *
 * The CRD is the one copy of this answer — the console shows it rather than
 * owning a second one. It is cluster-scoped and lives on the cluster that
 * administers the tenant, so the page reads it from the first spoke that has
 * it and says which cluster answered; a workspace that exists on several
 * clusters shows the first one's document, because they are expected to agree.
 */
function Policy({ workspace }: { workspace: string }) {
  const overview = useAsync(() => workspaceOverview(workspace), [workspace]);
  const candidates = (overview.data?.clusters ?? []).map((c) => c.cluster);
  const doc = useAsync(async () => {
    for (const cluster of candidates as string[]) {
      try {
        const obj = await getKind(cluster, "workspaces", workspace);
        return { cluster, spec: (obj.spec ?? {}) as WorkspaceDoc };
      } catch {
        continue;
      }
    }
    return undefined;
  }, [candidates.join(","), workspace]);

  if (!doc.data) {
    return null;
  }
  const { cluster, spec } = doc.data;
  const quota = spec.quota ?? {};
  const limits: Array<[string, string]> = [
    ["GPU hours / month", quota.maxGPUHoursPerMonth ? String(quota.maxGPUHoursPerMonth) : "unlimited"],
    ["Storage GiB", quota.maxStorageGiB ? String(quota.maxStorageGiB) : "unlimited"],
    ["Concurrent jobs", quota.maxConcurrentJobs ? String(quota.maxConcurrentJobs) : "unlimited"],
    ["Sandboxes", quota.maxSandboxConcurrency ? String(quota.maxSandboxConcurrency) : "unlimited"],
  ];

  return (
    <div className="stack" style={{ marginTop: 24 }}>
      <div>
        <PageHead
          title="Members & policy"
          lede={`The Workspace CRD as ${cluster} holds it. This page is a view of that document, not a second copy: edit it with kpctl apply.`}
        />
      </div>
      <div className="grid" style={{ gridTemplateColumns: "repeat(2,minmax(0,1fr))", gap: 16 }}>
        <div className="card">
          <div className="eyebrow" style={{ marginBottom: 10 }}>
            members
          </div>
          {(spec.members ?? []).length === 0 ? (
            <p className="mono muted">No members declared: only the platform operators can act here.</p>
          ) : (
            <div className="table-wrap">
              <table>
                <thead>
                  <tr>
                    <th>Identity</th>
                    <th>Role</th>
                    <th>SSH keys</th>
                  </tr>
                </thead>
                <tbody>
                  {(spec.members ?? []).map((m) => (
                    <tr key={m.name}>
                      <td className="mono">{m.name}</td>
                      <td>
                        <Pill label={m.role} tone={m.role === "owner" ? "ready" : ""} />
                      </td>
                      <td className="mono muted">{(m.sshPublicKeys ?? []).length || "—"}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
        <div className="card">
          <div className="eyebrow" style={{ marginBottom: 10 }}>
            limits
          </div>
          {limits.map(([label, value]) => (
            <div key={label} className="spread" style={{ padding: "6px 0", borderBottom: "1px solid var(--hairline-soft)" }}>
              <span className="mono muted">{label}</span>
              <span className="mono">{value}</span>
            </div>
          ))}
          <div className="mono muted" style={{ marginTop: 12 }}>
            pools: {(spec.resourcePools ?? []).join(", ") || "none declared"}
          </div>
          <div className="mono muted">
            storage: {(spec.storagePools ?? []).join(", ") || "none declared"}
          </div>
          {spec.imageRegistry ? <div className="mono muted">registry: {spec.imageRegistry}</div> : null}
        </div>
      </div>
    </div>
  );
}
