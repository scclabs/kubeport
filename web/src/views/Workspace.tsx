/**
 * Workspace view: what one tenant owns across the whole fleet.
 *
 * This is the question no single cluster can answer — "where did I put my
 * run?" — so the page is a per-cluster column of object counts, with a jump
 * into the cluster page for the details. Opening a workspace here also sets the
 * top-bar selector, so the cluster pages that follow are scoped to it.
 *
 * It is also where membership is managed. Members live on the Workspace CRD and
 * nowhere else, so a change here is a change to that document: the console
 * reads it, edits the `members` list, and server-side applies it back through
 * the same endpoint `kpctl apply` uses. There is no second copy of the policy.
 */

import { useState } from "react";
import { applyManifest, fetchFull, workspaceOverview, type WorkspaceOverview } from "../api";
import { href, navigate } from "../router";
import { useAsync, type AsyncState } from "../useAsync";
import { errorLine, useMutation } from "../useMutation";
import type { ViewProps } from "../viewprops";
import { Empty, Notice, PageHead, Pill } from "../ui";

/** The roles the CRD's enum allows, in descending authority. */
const ROLES = ["owner", "admin", "member", "viewer"] as const;
type Role = (typeof ROLES)[number];

export function WorkspaceView({ route, setWorkspace, workspace: scoped }: ViewProps) {
  // The URL names the workspace this page shows; fall back to the top-bar
  // selection so a link from the selector lands here rather than on the picker.
  const workspace = route.workspace ?? (scoped || undefined);
  const overview = useAsync(
    () => (workspace ? workspaceOverview(workspace) : Promise.resolve(undefined)),
    [workspace],
  );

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
          <button
            className="btn"
            onClick={() => {
              setWorkspace("");
              navigate({ view: "workspace" });
            }}
          >
            Change workspace
          </button>
        }
      />
      <Overview workspace={workspace} overview={overview} />
      <Policy workspace={workspace} candidates={(overview.data?.clusters ?? []).map((c) => c.cluster)} />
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

function Overview({ workspace, overview }: { workspace: string; overview: AsyncState<WorkspaceOverview | undefined> }) {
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

/** The subset of WorkspaceSpec the console renders and edits. */
interface WorkspaceMember {
  name: string;
  role: string;
  sshPublicKeys?: string[];
}

interface WorkspaceSpec {
  displayName?: string;
  members?: WorkspaceMember[];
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

/** WorkspaceDoc is one cluster's copy, plus what an apply needs to write it. */
interface WorkspaceDoc {
  cluster: string;
  /**
   * The full manifest, kept intact: an apply replaces every field it is given,
   * so stripping spec to the fields this page renders would drop policy the
   * console does not know about.
   */
  manifest: Record<string, unknown>;
  spec: WorkspaceSpec;
}

/**
 * Policy is the tenant's membership and limits, and the write path for both.
 *
 * The CRD is the one copy of this answer — the console shows it rather than
 * owning a second one. It is cluster-scoped and lives on the cluster that
 * administers the tenant, so the page probes the clusters that report the
 * workspace and uses the first one that answers; a workspace that exists on
 * several clusters shows the first one's document, because they are expected
 * to agree.
 *
 * Every edit is "read, change one list, apply the whole manifest". That is one
 * round trip more than a PATCH would be, but the kind API has no PATCH and the
 * apply is what keeps a concurrent edit from silently reverting fields this
 * page never showed.
 */
function Policy({ workspace, candidates }: { workspace: string; candidates: string[] }) {
  const [version, setVersion] = useState(0);
  const doc = useAsync(async (): Promise<WorkspaceDoc | undefined> => {
    void version;
    for (const cluster of candidates) {
      try {
        // The workspace is cluster-scoped and lives on the cluster that
        // administers the tenant, so the first candidate that returns it wins.
        // The full manifest is what an apply needs; the list view is not.
        const manifest = await fetchFull(cluster, "workspaces", workspace, workspace);
        return { cluster, manifest, spec: (manifest.spec ?? {}) as WorkspaceSpec };
      } catch {
        continue;
      }
    }
    return undefined;
  }, [candidates.join(","), workspace, version]);

  const [name, setName] = useState("");
  const [role, setRole] = useState<Role>("member");
  const [formError, setFormError] = useState("");

  const members = doc.data?.spec.members ?? [];
  const owners = members.filter((m) => m.role === "owner").length;

  const save = useMutation(
    async (manifest: Record<string, unknown>) =>
      applyManifest(doc.data?.cluster ?? "", manifest, workspace),
    () => {
      setVersion((v) => v + 1);
    },
  );

  /** applyMembers rewrites just the members list and sends the document back. */
  const applyMembers = (next: WorkspaceMember[], label: string) => {
    const base = doc.data;
    if (!base) {
      return;
    }
    // The whole manifest goes back, with only `spec.members` changed: an apply
    // replaces every field it is given, so this page must not send a document
    // it trimmed to the fields it happened to render.
    const updated: Record<string, unknown> = {
      ...base.manifest,
      spec: { ...(base.manifest.spec as Record<string, unknown> | undefined), members: next },
    };
    save.run(label, updated);
  };

  if (doc.pending && !doc.data) {
    return (
      <div className="stack" style={{ marginTop: 24 }}>
        <div className="card">
          <div className="skeleton" style={{ width: "50%" }} />
        </div>
      </div>
    );
  }
  if (!doc.data) {
    return (
      <div className="stack" style={{ marginTop: 24 }}>
        <Notice
          kind="error"
          message={doc.error?.message ?? `No cluster returned a Workspace named ${workspace}.`}
          hint={doc.error?.hint ?? "the Workspace CRD lives on the cluster that administers this tenant; switch workspace or check `kpctl workspace list`"}
        />
      </div>
    );
  }

  const { cluster, spec } = doc.data;
  const quota = spec.quota ?? {};
  const limits: Array<[string, string]> = [
    ["GPU hours / month", quota.maxGPUHoursPerMonth ? String(quota.maxGPUHoursPerMonth) : "unlimited"],
    ["Storage GiB", quota.maxStorageGiB ? String(quota.maxStorageGiB) : "unlimited"],
    ["Concurrent jobs", quota.maxConcurrentJobs ? String(quota.maxConcurrentJobs) : "unlimited"],
    ["Sandboxes", quota.maxSandboxConcurrency ? String(quota.maxSandboxConcurrency) : "unlimited"],
  ];

  const busy = save.pending;

  const invite = () => {
    const who = name.trim();
    if (!who) {
      setFormError("enter the member's login identity (name@tenant)");
      return;
    }
    if (!/^[a-z0-9][a-z0-9._@-]*$/i.test(who)) {
      setFormError("a member name is a login identity: letters, digits and . _ @ - only");
      return;
    }
    if (members.some((m) => m.name === who)) {
      setFormError(`${who} is already a member; change their role below`);
      return;
    }
    setFormError("");
    // New members start with no SSH keys: the member adds their own, and a
    // pre-existing key list would be this console vouching for a key it has
    // not seen.
    applyMembers([...members, { name: who, role }], `added ${who} as ${role}`);
  };

  const changeRole = (member: WorkspaceMember, next: Role) => {
    if (member.role === next) {
      return;
    }
    setFormError("");
    applyMembers(
      members.map((m) => (m.name === member.name ? { ...m, role: next } : m)),
      `set ${member.name} to ${next}`,
    );
  };

  const remove = (member: WorkspaceMember) => {
    if (member.role === "owner" && owners <= 1) {
      setFormError("the last owner cannot be removed: promote another member first");
      return;
    }
    setFormError("");
    applyMembers(
      members.filter((m) => m.name !== member.name),
      `removed ${member.name}`,
    );
  };

  return (
    <div className="stack" style={{ marginTop: 24 }}>
      <div>
        <PageHead
          title="Members & policy"
          lede={`The Workspace CRD as ${cluster} holds it. Changes here are server-side applies of that document, as your identity, so the cluster's RBAC decides whether they land.`}
        />
      </div>
      <div className="grid" style={{ gridTemplateColumns: "repeat(2,minmax(0,1fr))", gap: 16 }}>
        <div className="card">
          <div className="spread" style={{ marginBottom: 10 }}>
            <div className="eyebrow">members</div>
            {busy ? <Pill label="applying…" tone="degraded" /> : null}
          </div>
          {members.length === 0 ? (
            <p className="mono muted">No members declared: only the platform operators can act here.</p>
          ) : (
            <div className="table-wrap">
              <table>
                <thead>
                  <tr>
                    <th>Identity</th>
                    <th>Role</th>
                    <th>SSH keys</th>
                    <th>
                      <span className="a11y-only">Actions</span>
                    </th>
                  </tr>
                </thead>
                <tbody>
                  {members.map((m) => {
                    const ownerLocked = m.role === "owner" && owners <= 1;
                    return (
                      <tr key={m.name}>
                        <td className="mono">{m.name}</td>
                        <td>
                          <select
                            aria-label={`Role for ${m.name}`}
                            value={m.role}
                            disabled={busy || ownerLocked}
                            title={ownerLocked ? "the last owner cannot be demoted" : undefined}
                            onChange={(ev) => changeRole(m, ev.target.value as Role)}
                          >
                            {ROLES.map((r) => (
                              <option key={r} value={r}>
                                {r}
                              </option>
                            ))}
                          </select>
                        </td>
                        <td className="mono muted">{(m.sshPublicKeys ?? []).length || "—"}</td>
                        <td style={{ textAlign: "right" }}>
                          <button
                            className="btn"
                            disabled={busy || ownerLocked}
                            title={ownerLocked ? "the last owner cannot be removed" : `Remove ${m.name}`}
                            onClick={() => remove(m)}
                          >
                            Remove
                          </button>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}

          <div className="form-grid" style={{ marginTop: 14 }}>
            <div className="field">
              <label htmlFor="member-name">Add a member</label>
              <input
                id="member-name"
                type="text"
                placeholder="name@tenant"
                autoComplete="off"
                spellCheck={false}
                value={name}
                disabled={busy}
                onChange={(ev) => setName(ev.target.value)}
                onKeyDown={(ev) => {
                  if (ev.key === "Enter") {
                    invite();
                  }
                }}
              />
            </div>
            <div className="field">
              <label htmlFor="member-role">Role</label>
              <select
                id="member-role"
                value={role}
                disabled={busy}
                onChange={(ev) => setRole(ev.target.value as Role)}
              >
                {ROLES.map((r) => (
                  <option key={r} value={r}>
                    {r}
                  </option>
                ))}
              </select>
            </div>
            <div className="form-action">
              <button className="btn primary" disabled={busy} onClick={invite}>
                {busy ? "Applying…" : "Invite"}
              </button>
            </div>
          </div>

          {formError ? (
            <div className="mono" style={{ color: "var(--warning-deep)", marginTop: 10 }}>
              {formError}
            </div>
          ) : null}
          {save.error ? (
            <div style={{ marginTop: 12 }}>
              <Notice kind="error" message="The change was not applied." hint={errorLine(save.error)} />
            </div>
          ) : null}
          {save.success ? <div className="mutation-ok mono">confirmed by {cluster}: {save.success}</div> : null}

          <p className="mono muted" style={{ margin: "12px 0 0" }}>
            Roles are owner, admin, member, viewer. The identity must match the login the member signs in with
            (`name@tenant`); the cluster binds it as that user.
          </p>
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
          <p className="mono muted" style={{ margin: "14px 0 0", maxWidth: "52ch" }}>
            Quotas and pools are set on the same document with `kpctl apply`; this page edits membership only, so an
            apply never rewrites limits it did not show you.
          </p>
        </div>
      </div>
    </div>
  );
}
