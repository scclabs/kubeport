import { useEffect, useMemo, useState } from "react";
import { ChevronLeftIcon } from "lucide-react";
import {
  createKind,
  getInventory,
  listFull,
  listStorageClasses,
  type ApplyResult,
  type ManagedCluster,
  type ProjectedObject,
} from "../api";
import { useI18n } from "../i18n";
import { translateDescription, translateFieldLabel } from "../fieldLabels";
import { notify } from "../toast";
import { Notice } from "../ui";
import { errorLine, useMutation } from "../useMutation";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { NativeSelect } from "@/components/ui/native-select";
import { Textarea } from "@/components/ui/textarea";
import { FormRow, FormSection } from "@/components/console/form";
import {
  Page,
  PageBody,
  PageFooterBar,
  PageHeader,
} from "@/components/console/page";
import {
  buildApiPayload,
  getPath,
  initialFormValues,
  metaOf,
  resolveCreateWorkspace,
  validateName,
  type FieldDef,
  type LookupSource,
  type ResourceDef,
} from "./definitions";

interface LookupOption {
  value: string;
  label: string;
}

const CLUSTER_LOCAL_ASSET_KINDS = new Set([
  "persistentvolumeclaims",
  "trashedvolumes",
  "fileservers",
  "sshgateways",
  "sshroutes",
  "imagebuilds",
  "clustermodels",
  "clusterdatasets",
]);

export function ResourceCreatePage({
  def,
  workspace,
  workspaces,
  clusters,
  initialCluster,
  isPlatformAdmin = true,
  defaultValues,
  lockedFields,
  onCancel,
  onCreated,
}: {
  def: ResourceDef;
  workspace: string;
  workspaces: string[];
  clusters?: ManagedCluster[];
  initialCluster?: string;
  isPlatformAdmin?: boolean;
  defaultValues?: Record<string, string | boolean>;
  lockedFields?: string[];
  onCancel: () => void;
  onCreated: (created?: ProjectedObject | ApplyResult, targetCluster?: string) => void;
}) {
  const { t, tRes, locale } = useI18n();
  const zh = locale === "zh";
  const resTitle = tRes(def.id, def.kind);
  const clusterOptions = useMemo(() => clusters ?? [], [clusters]);
  const isMultiClusterWs = def.id === "workspaces" && clusterOptions.length > 1;
  const singletonName = def.singletonName;
  const [name, setName] = useState(() => singletonName ?? "");
  const [manualWs, setManualWs] = useState(() => workspace || workspaces[0] || "");
  const { workspace: targetWs, showPicker: showWorkspacePicker } = resolveCreateWorkspace(
    def.namespaced,
    workspace,
    manualWs,
  );
  const [targetCluster, setTargetCluster] = useState(
    () => initialCluster || clusterOptions[0]?.name || "",
  );
  const [selectedClusters, setSelectedClusters] = useState<string[]>(() =>
    initialCluster ? [initialCluster] : clusterOptions.map((c) => c.name),
  );
  const [values, setValues] = useState<Record<string, string | boolean>>(() => ({
    ...initialFormValues(def),
    ...(defaultValues ?? {}),
  }));
  const [formError, setFormError] = useState("");
  const [nameTouched, setNameTouched] = useState(false);
  const [lookups, setLookups] = useState<Partial<Record<LookupSource, LookupOption[]>>>({});
  const [loadingLookups, setLoadingLookups] = useState(false);
  const defaultsKey = JSON.stringify(defaultValues ?? {});

  useEffect(() => {
    setName(singletonName ?? "");
    setManualWs(workspace || workspaces[0] || "");
    setTargetCluster(initialCluster || clusterOptions[0]?.name || "");
    setSelectedClusters(initialCluster ? [initialCluster] : clusterOptions.map((c) => c.name));
    setValues({
      ...initialFormValues(def),
      ...(defaultValues ?? {}),
    });
    setFormError("");
    setNameTouched(false);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [def.id, singletonName, initialCluster, defaultsKey]);

  useEffect(() => {
    const trimmed = workspace.trim();
    if (trimmed) {
      setManualWs(trimmed);
    } else if (!manualWs && workspaces.length > 0) {
      setManualWs(workspaces[0] ?? "");
    }
  }, [workspace, workspaces, manualWs]);

  useEffect(() => {
    if (!targetCluster && clusterOptions.length > 0) {
      setTargetCluster(initialCluster || clusterOptions[0].name);
    }
    if (def.id === "workspaces" && clusterOptions.length > 1 && selectedClusters.length === 0) {
      setSelectedClusters(initialCluster ? [initialCluster] : clusterOptions.map((c) => c.name));
    }
  }, [clusterOptions, initialCluster, targetCluster, def.id, selectedClusters.length]);

  const effectiveCluster = (isMultiClusterWs ? selectedClusters[0] : targetCluster)?.trim() || undefined;

  const neededLookups = useMemo(() => {
    const set = new Set<LookupSource>();
    for (const f of def.fields) {
      if (f.lookup) set.add(f.lookup);
    }
    return [...set];
  }, [def]);

  useEffect(() => {
    if (neededLookups.length === 0) {
      setLookups({});
      setLoadingLookups(false);
      return;
    }
    let live = true;
    setLoadingLookups(true);
    Promise.all(
      neededLookups.map(async (src): Promise<[LookupSource, LookupOption[]]> => {
        try {
          if (src === "storageclasses") {
            const scs = await listStorageClasses(def.namespaced ? targetWs || undefined : undefined);
            return [
              src,
              scs.map((sc) => {
                const tags = [
                  sc.displayName,
                  sc.isDefault ? (zh ? "默认块存储" : "default") : undefined,
                  sc.isDefaultShared ? (zh ? "默认共享" : "default-shared") : undefined,
                  sc.supportedAccessModes?.length ? sc.supportedAccessModes.join("/") : undefined,
                ].filter(Boolean);
                return {
                  value: sc.name,
                  label: tags.length > 0 ? `${sc.name} · ${tags.join(" · ")}` : sc.name,
                };
              }),
            ];
          }
          if (src === "instancetypes" && !isPlatformAdmin) {
            const inv = await getInventory({ workspace: targetWs || undefined });
            return [
              src,
              (inv.instanceTypes ?? []).map((it) => ({
                value: it.flavor,
                label: it.displayName ? `${it.flavor} · ${it.displayName}` : it.flavor,
              })),
            ];
          }
          if (!isPlatformAdmin) {
            // Cluster-scoped CRDs are forbidden for non-cluster-admins; fall back to free-text input cleanly.
            return [src, []];
          }
          const items = await listFull(src, undefined, undefined, effectiveCluster);
          return [
            src,
            items.map((item) => {
              const m = metaOf(item);
              const disp = getPath(item, "spec.displayName");
              return {
                value: m.name,
                label: disp ? `${m.name} · ${String(disp)}` : m.name,
              };
            }),
          ];
        } catch {
          return [src, []];
        }
      }),
    )
      .then((entries) => {
        if (!live) return;
        const next: Partial<Record<LookupSource, LookupOption[]>> = {};
        for (const [src, opts] of entries) {
          next[src] = opts;
        }
        setLookups(next);
      })
      .finally(() => {
        if (live) setLoadingLookups(false);
      });
    return () => {
      live = false;
    };
  }, [neededLookups, effectiveCluster, targetWs, def.namespaced, isPlatformAdmin, zh]);

  const submitForm = useMutation(
    async (payload: { body: Record<string, unknown>; ws?: string; clusters: string[] }) => {
      if (isMultiClusterWs && payload.clusters.length > 0) {
        const results = await Promise.allSettled(
          payload.clusters.map((cl) => createKind(def.id, payload.body, undefined, cl)),
        );
        let firstCreated: (ProjectedObject & Record<string, unknown>) | undefined;
        let firstCluster: string | undefined;
        const failures: string[] = [];
        results.forEach((res, idx) => {
          const cl = payload.clusters[idx];
          if (res.status === "fulfilled") {
            if (!firstCreated) {
              firstCreated = res.value;
              firstCluster = cl;
            }
          } else {
            failures.push(`${cl}: ${errorLine(res.reason)}`);
          }
        });
        if (!firstCreated) {
          throw new Error(failures.join(" · ") || "Workspace creation failed");
        }
        return { created: firstCreated, targetCluster: firstCluster, failures };
      }
      const cl = payload.clusters[0] || undefined;
      const created = await createKind(def.id, payload.body, payload.ws, cl);
      return { created, targetCluster: cl, failures: [] as string[] };
    },
    (res) => {
      if (res.failures.length > 0) {
        setFormError(
          zh
            ? `部分集群创建失败：${res.failures.join(" · ")}`
            : `Failed on some clusters: ${res.failures.join(" · ")}`,
        );
        notify(
          zh ? `已创建于部分集群 (${name.trim()})` : `Partially created ${def.kind} ${name.trim()}`,
          "info",
        );
        onCreated(res.created, res.targetCluster);
        return;
      }
      notify(t("drawer.createdToast", { kind: def.kind, name: name.trim() }), "success");
      onCreated(res.created, res.targetCluster);
      onCancel();
    },
  );

  const nameError = nameTouched ? validateName(name, locale, def) : undefined;

  const handleSubmit = () => {
    setFormError("");
    setNameTouched(true);
    if (isMultiClusterWs && selectedClusters.length === 0) {
      setFormError(zh ? "请至少选择一个目标集群。" : "Select at least one target cluster.");
      return;
    }
    if (!isMultiClusterWs && clusterOptions.length > 0 && !targetCluster.trim()) {
      setFormError(zh ? "请选择目标集群。" : "Target cluster is required.");
      return;
    }
    const ws = def.namespaced ? targetWs.trim() : undefined;
    const { payload, error } = buildApiPayload(def, name, ws ?? "", values, locale);
    if (error || !payload) {
      setFormError(error ?? (zh ? "表单配置无效" : "Invalid form"));
      return;
    }
    const targetClusters = isMultiClusterWs
      ? selectedClusters
      : targetCluster.trim()
        ? [targetCluster.trim()]
        : [];
    submitForm.run(`created ${name.trim()}`, { body: payload, ws, clusters: targetClusters });
  };

  const busy = submitForm.pending;
  const apiErr = submitForm.error;

  const visibleFields = def.fields.filter((f) => !f.showWhen || f.showWhen(values));
  const displayNameField = visibleFields.find((f) => f.path === "displayName");
  const configFields = visibleFields.filter((f) => f.path !== "displayName");

  const renderFieldRow = (field: FieldDef) => {
    const val = values[field.path];
    const locked = Boolean(lockedFields?.includes(field.path));
    const opts = field.lookup ? lookups[field.lookup] ?? [] : [];
    const labelText = translateFieldLabel(locale, field.label);
    const isRequired = Boolean(field.required);
    const setVal = (next: string | boolean) =>
      setValues((prev) => ({ ...prev, [field.path]: next }));

    return (
      <FormRow
        key={field.path}
        label={labelText}
        required={isRequired}
        hint={
          field.type === "lookup" && opts.length === 0
            ? field.help
              ? `${t("drawer.lookupEmpty")} · ${field.help}`
              : t("drawer.lookupEmpty")
            : field.type !== "boolean"
              ? field.help
              : undefined
        }
      >
        {field.type === "boolean" ? (
          <label className="inline-flex cursor-pointer items-center gap-2 pt-1 text-[13px] text-foreground">
            <Checkbox
              checked={Boolean(val)}
              disabled={busy || locked}
              onCheckedChange={(checked) => setVal(Boolean(checked))}
            />
            <span>{field.help ?? labelText}</span>
          </label>
        ) : field.type === "select" ? (
          (field.options?.length ?? 0) > 0 && (field.options?.length ?? 0) <= 4 ? (
            <div className="ve-pill-group">
              {(field.options ?? []).map((opt) => (
                <button
                  key={opt || "__empty"}
                  type="button"
                  disabled={busy || locked}
                  className={`ve-pill-btn ${String(val ?? "") === opt ? "active" : ""}`.trim()}
                  onClick={() => setVal(opt)}
                >
                  <span>{opt || t("drawer.optionNone")}</span>
                </button>
              ))}
            </div>
          ) : (
            <NativeSelect
              aria-label={labelText}
              className="w-full max-w-[420px]"
              value={String(val ?? "")}
              disabled={busy || locked}
              onChange={(ev) => setVal(ev.target.value)}
            >
              {!field.required && !(field.options ?? []).includes("") ? (
                <option value="">{t("drawer.optionNone")}</option>
              ) : null}
              {(field.options ?? []).map((opt) => (
                <option key={opt} value={opt}>
                  {opt || t("drawer.optionNone")}
                </option>
              ))}
            </NativeSelect>
          )
        ) : field.type === "lookup" ? (
          opts.length > 0 ? (
            <NativeSelect
              aria-label={labelText}
              className="w-full max-w-[420px]"
              value={String(val ?? "")}
              disabled={busy || locked}
              onChange={(ev) => setVal(ev.target.value)}
            >
              <option value="">
                {field.required ? t("drawer.optionSelect") : t("drawer.optionNone")}
              </option>
              {opts.map((o) => (
                <option key={o.value} value={o.value}>
                  {o.label}
                </option>
              ))}
              {String(val ?? "") && !opts.some((o) => o.value === String(val)) ? (
                <option value={String(val)}>{String(val)}</option>
              ) : null}
            </NativeSelect>
          ) : (
            <Input
              aria-label={labelText}
              className="max-w-[420px] font-mono"
              value={String(val ?? "")}
              placeholder={field.placeholder ?? ""}
              disabled={busy || locked}
              onChange={(ev) => setVal(ev.target.value)}
            />
          )
        ) : field.type === "textarea" || field.type === "json" ? (
          <Textarea
            aria-label={labelText}
            className="max-w-[560px] font-mono text-xs"
            rows={field.type === "json" ? 5 : 4}
            spellCheck={false}
            value={String(val ?? "")}
            placeholder={field.placeholder ?? ""}
            disabled={busy || locked}
            onChange={(ev) => setVal(ev.target.value)}
          />
        ) : (
          <Input
            aria-label={labelText}
            type={field.type === "number" ? "number" : "text"}
            className={field.type === "number" ? "max-w-[200px]" : "max-w-[420px]"}
            min={field.type === "number" ? field.min : undefined}
            max={field.type === "number" ? field.max : undefined}
            step={field.type === "number" && field.integer ? 1 : undefined}
            value={String(val ?? "")}
            placeholder={field.placeholder ?? ""}
            disabled={busy || locked}
            onChange={(ev) => setVal(ev.target.value)}
          />
        )}
      </FormRow>
    );
  };

  return (
    <Page>
      <PageHeader
        breadcrumb={
          <button
            type="button"
            onClick={onCancel}
            className="inline-flex cursor-pointer items-center gap-1 text-xs font-medium text-muted-foreground transition-colors hover:text-foreground"
          >
            <ChevronLeftIcon className="h-3.5 w-3.5" aria-hidden="true" />
            <span>{resTitle}</span>
          </button>
        }
        title={t("cluster.newResource", { label: resTitle, kind: def.kind })}
        badges={
          <>
            {def.namespaced ? (
              targetWs ? (
                <Badge variant="secondary" className="font-mono text-[11px]">
                  {zh ? "工作空间：" : "Workspace: "}
                  {targetWs}
                </Badge>
              ) : null
            ) : (
              <Badge variant="secondary" className="text-[11px]">
                {t("cluster.scopeCluster")}
              </Badge>
            )}
            {loadingLookups ? (
              <span className="text-xs text-muted-foreground">
                {zh ? "正在同步集群选项…" : "Loading cluster options…"}
              </span>
            ) : null}
          </>
        }
      />

      <PageBody className="mx-auto w-full max-w-5xl">
        <Notice
          kind="info"
          message={translateDescription(locale, def.id, def.description)}
        />
        {formError ? <Notice kind="error" message={formError} /> : null}
        {apiErr ? (
          <Notice
            kind="error"
            message={t("drawer.createFailed", { kind: def.kind })}
            hint={errorLine(apiErr)}
          />
        ) : null}

        <FormSection title={t("drawer.basicInfo")}>
          {clusterOptions.length > 0 ? (
            <FormRow
              label={
                isMultiClusterWs
                  ? zh
                    ? "开通集群"
                    : "Target Clusters"
                  : zh
                    ? "目标集群"
                    : "Target Cluster"
              }
              required
              hint={
                isMultiClusterWs
                  ? zh
                    ? "工作空间为全局租户概念，将同时开通至所选集群的 Kubernetes 命名空间。"
                    : "Workspaces will be provisioned onto every selected cluster."
                  : CLUSTER_LOCAL_ASSET_KINDS.has(def.id)
                    ? zh
                      ? "该资源创建于所选集群，仅可被同一集群的工作负载引用或挂载。"
                      : "Created on the selected cluster; only workloads in the same cluster can reference or mount it."
                    : undefined
              }
            >
              {isMultiClusterWs ? (
                <div className="flex flex-wrap gap-2">
                  {clusterOptions.map((c) => {
                    const checked = selectedClusters.includes(c.name);
                    return (
                      <button
                        key={c.name}
                        type="button"
                        disabled={busy}
                        className={`ve-pill-btn ${checked ? "active" : ""}`.trim()}
                        onClick={() =>
                          setSelectedClusters((prev) =>
                            prev.includes(c.name)
                              ? prev.filter((x) => x !== c.name)
                              : [...prev, c.name],
                          )
                        }
                      >
                        <span>
                          {c.region ? `[${c.region}] ` : ""}
                          {c.displayName ? `${c.displayName} (${c.name})` : c.name}
                        </span>
                      </button>
                    );
                  })}
                </div>
              ) : clusterOptions.length > 1 ? (
                <NativeSelect
                  aria-label={zh ? "目标集群" : "Target Cluster"}
                  className="w-full max-w-[420px]"
                  value={targetCluster}
                  disabled={busy}
                  onChange={(ev) => setTargetCluster(ev.target.value)}
                >
                  {!targetCluster ? <option value="">{t("drawer.optionSelect")}</option> : null}
                  {clusterOptions.map((c) => (
                    <option key={c.name} value={c.name}>
                      {c.region ? `[${c.region}] ` : ""}
                      {c.displayName ? `${c.displayName} (${c.name})` : c.name}
                    </option>
                  ))}
                </NativeSelect>
              ) : (
                <div>
                  <Badge variant="secondary" className="font-mono">
                    {clusterOptions[0].region ? `[${clusterOptions[0].region}] ` : ""}
                    {clusterOptions[0].displayName
                      ? `${clusterOptions[0].displayName} (${clusterOptions[0].name})`
                      : clusterOptions[0].name}
                  </Badge>
                </div>
              )}
            </FormRow>
          ) : null}

          <FormRow
            label={t("common.name")}
            required
            htmlFor="res-create-name"
            error={nameError}
            hint={
              singletonName
                ? zh
                  ? `该资源在每个命名空间为单例对象，名称固定为 "${singletonName}"。`
                  : `Per-namespace singleton resource; name must be "${singletonName}".`
                : t("drawer.nameInvalid")
            }
          >
            <Input
              id="res-create-name"
              className="max-w-[420px] font-mono"
              placeholder={singletonName ?? `my-${def.singular}`}
              value={name}
              disabled={busy || Boolean(singletonName)}
              onChange={(ev) => {
                setName(ev.target.value);
                if (!nameTouched) setNameTouched(true);
              }}
            />
          </FormRow>

          {showWorkspacePicker ? (
            <FormRow
              label={zh ? "目标工作空间" : "Target Workspace"}
              required
              htmlFor="res-create-ns"
              hint={
                zh
                  ? "当前左上角为「全部工作空间」，请指定本次创建的目标空间"
                  : 'Top-left scope is "All workspaces"; select the target workspace for this resource'
              }
            >
              {workspaces.length > 0 ? (
                <NativeSelect
                  id="res-create-ns"
                  className="w-full max-w-[420px]"
                  value={targetWs}
                  disabled={busy}
                  onChange={(ev) => setManualWs(ev.target.value)}
                >
                  {!targetWs ? <option value="">{t("drawer.optionSelect")}</option> : null}
                  {workspaces.map((ws) => (
                    <option key={ws} value={ws}>
                      {ws}
                    </option>
                  ))}
                </NativeSelect>
              ) : (
                <Input
                  id="res-create-ns"
                  className="max-w-[260px] font-mono"
                  placeholder="demo"
                  value={targetWs}
                  disabled={busy}
                  onChange={(ev) => setManualWs(ev.target.value)}
                />
              )}
            </FormRow>
          ) : null}

          {displayNameField ? renderFieldRow(displayNameField) : null}
        </FormSection>

        {configFields.length > 0 ? (
          <FormSection title={t("drawer.configInfo")}>
            {configFields.map(renderFieldRow)}
          </FormSection>
        ) : null}
      </PageBody>

      <PageFooterBar>
        <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
          <Badge variant="secondary" className="font-normal">
            <strong className="font-medium text-foreground">{zh ? "资源类型：" : "Resource: "}</strong>
            {resTitle} ({def.kind})
          </Badge>
          <Badge variant="secondary" className="font-mono font-normal">
            <strong className="font-sans font-medium text-foreground">{zh ? "作用域：" : "Scope: "}</strong>
            {def.namespaced ? targetWs || "—" : t("cluster.scopeCluster")}
          </Badge>
          {(isMultiClusterWs ? selectedClusters.length > 0 : Boolean(effectiveCluster)) ? (
            <Badge variant="secondary" className="font-mono font-normal">
              <strong className="font-sans font-medium text-foreground">{zh ? "集群：" : "Cluster: "}</strong>
              {isMultiClusterWs ? selectedClusters.join(", ") : effectiveCluster}
            </Badge>
          ) : null}
        </div>
        <div className="flex items-center gap-2.5">
          <Button variant="outline" disabled={busy} onClick={onCancel}>
            {t("common.cancel")}
          </Button>
          <Button disabled={busy} onClick={handleSubmit}>
            {busy ? t("drawer.submitting") : t("drawer.submitCreate")}
          </Button>
        </div>
      </PageFooterBar>
    </Page>
  );
}
