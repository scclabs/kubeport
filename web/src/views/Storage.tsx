/**
 * Storage write controls: shared volumes and object mounts, created and deleted
 * from the tab that already lists them.
 *
 * One component per kind, because the two are different resources with
 * different scopes: a SharedVolume is cluster-scoped and shared by many tenants
 * (`allowedWorkspaces` narrows it), while an ObjectMount belongs to one tenant
 * and lives in that tenant's namespace. Creating one where the console listed
 * the other would be the wrong object in the wrong place.
 *
 * Both follow the same rule: delete is the only removal the kind API has, it
 * asks a second time, and the row disappears only once kp-apiserver confirms.
 */

import { useState } from "react";
import {
  createKind,
  deleteKind,
  type ListResponse,
  type ProjectedObject,
} from "../api";
import { errorLine, useMutation } from "../useMutation";
import { Empty, Notice, Pill, phaseToneForObject, timeAgo } from "../ui";

const BACKENDS = ["Lustre", "GPFS", "NFS", "Local"] as const;
const STORE_TYPES = ["S3", "TOS", "OSS", "MinIO"] as const;

/** NAME_RE is the Kubernetes object-name grammar the cluster will enforce. */
const NAME_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;

function nameError(value: string): string | undefined {
  if (!value) {
    return "a name is required";
  }
  if (!NAME_RE.test(value)) {
    return "lowercase letters, digits and '-', starting and ending with a letter or digit";
  }
  return undefined;
}

function DeleteButton({
  cluster,
  kind,
  name,
  workspace,
  onDone,
}: {
  cluster: string;
  kind: string;
  name: string;
  workspace?: string;
  onDone: () => void;
}) {
  const [confirming, setConfirming] = useState(false);
  const del = useMutation(
    (target: string) => deleteKind(cluster, kind, target, workspace),
    () => {
      setConfirming(false);
      onDone();
    },
  );

  if (!confirming) {
    return (
      <button className="btn" onClick={() => setConfirming(true)} title={`Delete ${name}`}>
        Delete
      </button>
    );
  }
  return (
    <span className="row" style={{ justifyContent: "flex-end" }}>
      <span className="mono muted">delete {name}?</span>
      <button className="btn danger" disabled={del.pending} onClick={() => del.run(`deleted ${name}`, name)}>
        {del.pending ? "Deleting…" : "Confirm"}
      </button>
      <button className="btn" disabled={del.pending} onClick={() => setConfirming(false)}>
        Cancel
      </button>
      {del.error ? <Notice kind="error" message="Delete failed." hint={errorLine(del.error)} /> : null}
    </span>
  );
}

/** Rows are the section's read state; callers pass their own list. */
function Rows({
  cluster,
  kind,
  workspace,
  items,
  showNamespace,
  onDeleted,
}: {
  cluster: string;
  kind: string;
  workspace?: string;
  items: ProjectedObject[];
  showNamespace: boolean;
  onDeleted: () => void;
}) {
  if (items.length === 0) {
    return (
      <div style={{ padding: 12 }}>
        <Empty title="Nothing here yet" body="Create one above; it appears once kp-apiserver confirms it exists." />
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
          <th>
            <span className="a11y-only">Actions</span>
          </th>
        </tr>
      </thead>
      <tbody>
        {items.map((o) => (
          <tr key={`${o.namespace ?? ""}/${o.name}`}>
            <td>
              <span className="name">{o.name}</span>
            </td>
            {showNamespace ? <td className="mono faint">{o.namespace || "—"}</td> : null}
            <td>
              {o.phase ? (
                <Pill label={String(o.phase)} tone={phaseToneForObject(String(o.phase))} />
              ) : (
                <span className="faint">—</span>
              )}
            </td>
            <td className="mono faint">{timeAgo(o.createdAt)}</td>
            <td style={{ textAlign: "right" }}>
              <DeleteButton cluster={cluster} kind={kind} name={o.name} workspace={workspace} onDone={onDeleted} />
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}

/**
 * SharedVolumes is the parallel-filesystem tab: create an advertised export,
 * delete one that is no longer offered.
 *
 * The form asks only for what the CRD requires plus the fields an operator sets
 * on day one. Everything else defaults in the chart, and a field this page did
 * not ask for keeps its default rather than being sent as empty.
 */
export function SharedVolumes({
  cluster,
  list,
  onChanged,
}: {
  cluster: string;
  list: ListResponse<ProjectedObject> | undefined;
  onChanged: () => void;
}) {
  const [name, setName] = useState("");
  const [displayName, setDisplayName] = useState("");
  const [backend, setBackend] = useState<(typeof BACKENDS)[number]>("Lustre");
  const [storageClassName, setStorageClassName] = useState("");
  const [mountPath, setMountPath] = useState("/mnt/shared");
  const [capacity, setCapacity] = useState("");
  const [readOnly, setReadOnly] = useState(false);
  const [allowed, setAllowed] = useState("");
  const [formError, setFormError] = useState("");

  const create = useMutation(
    (body: Record<string, unknown>) => createKind(cluster, "sharedvolumes", body),
    () => {
      setName("");
      setDisplayName("");
      setCapacity("");
      onChanged();
    },
  );

  const submit = () => {
    const bad = nameError(name);
    if (bad) {
      setFormError(`name: ${bad}`);
      return;
    }
    if (!displayName.trim()) {
      setFormError("display name is the label operators see in workload pickers; it is required");
      return;
    }
    if (!storageClassName.trim()) {
      setFormError("storage class names the CSI class that backs the volume; it is required");
      return;
    }
    setFormError("");
    const spec: Record<string, unknown> = {
      displayName: displayName.trim(),
      backend,
      storageClassName: storageClassName.trim(),
    };
    if (mountPath.trim()) {
      spec.mountPath = mountPath.trim();
    }
    if (capacity.trim()) {
      spec.capacity = capacity.trim();
    }
    if (readOnly) {
      spec.readOnly = true;
    }
    const allowedList = allowed
      .split(",")
      .map((w) => w.trim())
      .filter(Boolean);
    if (allowedList.length > 0) {
      spec.allowedWorkspaces = allowedList;
    }
    create.run(`created ${name}`, { metadata: { name }, spec });
  };

  const busy = create.pending;

  return (
    <div className="stack">
      <div className="card">
        <div className="eyebrow" style={{ marginBottom: 10 }}>
          create shared volume · cluster-scoped
        </div>
        <div className="form-grid">
          <div className="field">
            <label htmlFor="sv-name">Name</label>
            <input
              id="sv-name"
              type="text"
              value={name}
              disabled={busy}
              spellCheck={false}
              autoComplete="off"
              placeholder="lustre-fast"
              onChange={(ev) => setName(ev.target.value)}
            />
          </div>
          <div className="field">
            <label htmlFor="sv-display">Display name</label>
            <input
              id="sv-display"
              type="text"
              value={displayName}
              disabled={busy}
              placeholder="All-flash parallel storage (Lustre)"
              onChange={(ev) => setDisplayName(ev.target.value)}
            />
          </div>
          <div className="field">
            <label htmlFor="sv-backend">Backend</label>
            <select
              id="sv-backend"
              value={backend}
              disabled={busy}
              onChange={(ev) => setBackend(ev.target.value as (typeof BACKENDS)[number])}
            >
              {BACKENDS.map((b) => (
                <option key={b} value={b}>
                  {b}
                </option>
              ))}
            </select>
          </div>
          <div className="field">
            <label htmlFor="sv-class">Storage class</label>
            <input
              id="sv-class"
              type="text"
              value={storageClassName}
              disabled={busy}
              spellCheck={false}
              placeholder="lustre-sc"
              onChange={(ev) => setStorageClassName(ev.target.value)}
            />
          </div>
          <div className="field">
            <label htmlFor="sv-mount">Mount path</label>
            <input
              id="sv-mount"
              type="text"
              value={mountPath}
              disabled={busy}
              spellCheck={false}
              onChange={(ev) => setMountPath(ev.target.value)}
            />
          </div>
          <div className="field">
            <label htmlFor="sv-capacity">Capacity</label>
            <input
              id="sv-capacity"
              type="text"
              value={capacity}
              disabled={busy}
              spellCheck={false}
              placeholder="500Ti"
              onChange={(ev) => setCapacity(ev.target.value)}
            />
          </div>
          <div className="field">
            <label htmlFor="sv-allowed">Allowed workspaces</label>
            <input
              id="sv-allowed"
              type="text"
              value={allowed}
              disabled={busy}
              spellCheck={false}
              placeholder="team-a, team-b (empty = every tenant)"
              onChange={(ev) => setAllowed(ev.target.value)}
            />
          </div>
          <label className="field check">
            <input
              type="checkbox"
              checked={readOnly}
              disabled={busy}
              onChange={(ev) => setReadOnly(ev.target.checked)}
            />
            <span className="mono">mount read-only for every consumer</span>
          </label>
          <div className="form-action">
            <button className="btn primary" disabled={busy} onClick={submit}>
              {busy ? "Creating…" : "Create volume"}
            </button>
          </div>
        </div>
        {formError ? (
          <div className="mono" style={{ color: "var(--warning-deep)", marginTop: 10 }}>
            {formError}
          </div>
        ) : null}
        {create.error ? (
          <div style={{ marginTop: 12 }}>
            <Notice kind="error" message="The volume was not created." hint={errorLine(create.error)} />
          </div>
        ) : null}
        {create.success ? <div className="mutation-ok mono">confirmed by {cluster}: {create.success}</div> : null}
      </div>

      <div className="table-wrap">
        {list === undefined ? (
          <div className="skeleton" style={{ margin: 20 }} />
        ) : (
          <Rows
            cluster={cluster}
            kind="sharedvolumes"
            items={list.items}
            showNamespace={false}
            onDeleted={onChanged}
          />
        )}
      </div>
    </div>
  );
}

/**
 * ObjectMounts is the bucket tab: mount a tenant bucket through the FUSE cache.
 *
 * Everything here is namespaced, so the workspace selector is required — a
 * mount with no tenant has no namespace to live in and kp-apiserver refuses it.
 */
export function ObjectMounts({
  cluster,
  workspace,
  list,
  onChanged,
}: {
  cluster: string;
  workspace: string;
  list: ListResponse<ProjectedObject> | undefined;
  onChanged: () => void;
}) {
  const [name, setName] = useState("");
  const [type, setType] = useState<(typeof STORE_TYPES)[number]>("S3");
  const [endpoint, setEndpoint] = useState("");
  const [bucket, setBucket] = useState("");
  const [secret, setSecret] = useState("");
  const [mountPath, setMountPath] = useState("/mnt/object");
  const [readOnly, setReadOnly] = useState(false);
  const [formError, setFormError] = useState("");

  const create = useMutation(
    (body: Record<string, unknown>) => createKind(cluster, "objectmounts", body, workspace),
    () => {
      setName("");
      setBucket("");
      setEndpoint("");
      setSecret("");
      onChanged();
    },
  );

  const submit = () => {
    if (!workspace) {
      setFormError("select a workspace in the top bar first: an object mount lives in that tenant's namespace");
      return;
    }
    const bad = nameError(name);
    if (bad) {
      setFormError(`name: ${bad}`);
      return;
    }
    if (!endpoint.trim() || !bucket.trim()) {
      setFormError("endpoint and bucket identify the store; both are required");
      return;
    }
    if (!secret.trim()) {
      setFormError("credential secret names the tenant secret holding the access key; it is required");
      return;
    }
    setFormError("");
    const spec: Record<string, unknown> = {
      workspace,
      type,
      endpoint: endpoint.trim(),
      bucket: bucket.trim(),
      credentialSecretRef: secret.trim(),
    };
    if (mountPath.trim()) {
      spec.mountPath = mountPath.trim();
    }
    if (readOnly) {
      spec.readOnly = true;
    }
    create.run(`mounted ${bucket}`, { metadata: { name }, spec });
  };

  const busy = create.pending;

  return (
    <div className="stack">
      <div className="card">
        <div className="eyebrow" style={{ marginBottom: 10 }}>
          mount a bucket · tenant {workspace || "— none selected"}
        </div>
        <div className="form-grid">
          <div className="field">
            <label htmlFor="om-name">Name</label>
            <input
              id="om-name"
              type="text"
              value={name}
              disabled={busy}
              spellCheck={false}
              autoComplete="off"
              placeholder="datasets"
              onChange={(ev) => setName(ev.target.value)}
            />
          </div>
          <div className="field">
            <label htmlFor="om-type">Store type</label>
            <select
              id="om-type"
              value={type}
              disabled={busy}
              onChange={(ev) => setType(ev.target.value as (typeof STORE_TYPES)[number])}
            >
              {STORE_TYPES.map((t) => (
                <option key={t} value={t}>
                  {t}
                </option>
              ))}
            </select>
          </div>
          <div className="field">
            <label htmlFor="om-endpoint">Endpoint</label>
            <input
              id="om-endpoint"
              type="text"
              value={endpoint}
              disabled={busy}
              spellCheck={false}
              placeholder="s3.cn-north-1.amazonaws.com.cn"
              onChange={(ev) => setEndpoint(ev.target.value)}
            />
          </div>
          <div className="field">
            <label htmlFor="om-bucket">Bucket</label>
            <input
              id="om-bucket"
              type="text"
              value={bucket}
              disabled={busy}
              spellCheck={false}
              placeholder="acme-datasets"
              onChange={(ev) => setBucket(ev.target.value)}
            />
          </div>
          <div className="field">
            <label htmlFor="om-secret">Credential secret</label>
            <input
              id="om-secret"
              type="text"
              value={secret}
              disabled={busy}
              spellCheck={false}
              placeholder="acme-s3-readonly"
              onChange={(ev) => setSecret(ev.target.value)}
            />
          </div>
          <div className="field">
            <label htmlFor="om-mount">Mount path</label>
            <input
              id="om-mount"
              type="text"
              value={mountPath}
              disabled={busy}
              spellCheck={false}
              onChange={(ev) => setMountPath(ev.target.value)}
            />
          </div>
          <label className="field check">
            <input
              type="checkbox"
              checked={readOnly}
              disabled={busy}
              onChange={(ev) => setReadOnly(ev.target.checked)}
            />
            <span className="mono">mount read-only</span>
          </label>
          <div className="form-action">
            <button className="btn primary" disabled={busy} onClick={submit}>
              {busy ? "Mounting…" : "Mount bucket"}
            </button>
          </div>
        </div>
        {formError ? (
          <div className="mono" style={{ color: "var(--warning-deep)", marginTop: 10 }}>
            {formError}
          </div>
        ) : null}
        {create.error ? (
          <div style={{ marginTop: 12 }}>
            <Notice kind="error" message="The bucket was not mounted." hint={errorLine(create.error)} />
          </div>
        ) : null}
        {create.success ? <div className="mutation-ok mono">confirmed by {cluster}: {create.success}</div> : null}
      </div>

      <div className="table-wrap">
        {list === undefined ? (
          <div className="skeleton" style={{ margin: 20 }} />
        ) : (
          <Rows
            cluster={cluster}
            kind="objectmounts"
            workspace={workspace || undefined}
            items={list.items}
            showNamespace
            onDeleted={onChanged}
          />
        )}
      </div>
    </div>
  );
}
