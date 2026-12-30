/**
 * Dedicated PersistentVolumeClaim creation page.
 *
 * Replaces raw K8s text fields ("100Gi", CSV accessModes) with guided capacity
 * presets, StorageClass capability badges (default, online expansion, binding
 * mode), access mode cards, and workspace quota visibility.
 */

import { useEffect, useMemo, useState } from "react";
import { ChevronLeftIcon, HardDriveIcon } from "lucide-react";
import {
  createKind,
  listStorageClasses,
  type ApplyResult,
  type ManagedCluster,
  type ProjectedObject,
  type StorageClassView,
} from "../api";
import { useI18n } from "../i18n";
import { notify } from "../toast";
import { Notice, Pill } from "../ui";
import { errorLine, useMutation } from "../useMutation";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { NativeSelect } from "@/components/ui/native-select";
import { FormRow, FormSection } from "@/components/console/form";
import {
  Page,
  PageBody,
  PageFooterBar,
  PageHeader,
} from "@/components/console/page";
import {
  STORAGE_UNITS,
  getPath,
  parseStorageQuantityBytes,
  resolveCreateWorkspace,
  validateName,
  type ResourceDef,
  type StorageUnit,
} from "./definitions";

type AccessModeId = "ReadWriteOnce" | "ReadWriteMany" | "ReadOnlyMany";

const ACCESS_MODE_OPTIONS: Array<{
  id: AccessModeId;
  short: string;
  zhTitle: string;
  enTitle: string;
  zhHint: string;
  enHint: string;
}> = [
  {
    id: "ReadWriteOnce",
    short: "RWO",
    zhTitle: "单节点读写",
    enTitle: "Single-Node Read/Write",
    zhHint: "适合开发机个人盘、单机训练与高性能块存储",
    enHint: "Best for single-node DevBox disks and block storage",
  },
  {
    id: "ReadWriteMany",
    short: "RWX",
    zhTitle: "多节点共享读写",
    enTitle: "Multi-Node Shared Read/Write",
    zhHint: "适合多机分布式训练、推理共享模型与文件服务",
    enHint: "Best for distributed training, shared datasets, and FileServer",
  },
  {
    id: "ReadOnlyMany",
    short: "ROX",
    zhTitle: "多节点只读",
    enTitle: "Multi-Node Read-Only",
    zhHint: "适合只读共享数据集或基准权重卷",
    enHint: "Best for read-only reference datasets or weights",
  },
];

const QUICK_SIZES: Array<{ label: string; amount: string; unit: StorageUnit }> = [
  { label: "50Gi", amount: "50", unit: "Gi" },
  { label: "100Gi", amount: "100", unit: "Gi" },
  { label: "200Gi", amount: "200", unit: "Gi" },
  { label: "500Gi", amount: "500", unit: "Gi" },
  { label: "1Ti", amount: "1", unit: "Ti" },
  { label: "2Ti", amount: "2", unit: "Ti" },
];

export function PvcCreatePage({
  def,
  workspace,
  workspaces,
  clusters,
  initialCluster,
  workspaceSummary,
  onCancel,
  onCreated,
}: {
  def: ResourceDef;
  workspace: string;
  workspaces: string[];
  clusters?: ManagedCluster[];
  initialCluster?: string;
  workspaceSummary?: Record<string, unknown>;
  onCancel: () => void;
  onCreated: (created?: ProjectedObject | ApplyResult, targetCluster?: string) => void;
}) {
  const { t, tRes, locale } = useI18n();
  const zh = locale === "zh";
  const resTitle = tRes(def.id, def.label);

  const [name, setName] = useState("");
  const [nameTouched, setNameTouched] = useState(false);

  const [manualWs, setManualWs] = useState(() => (workspace || workspaces[0] || "").trim());
  const { workspace: targetWs, showPicker: showWorkspacePicker } = resolveCreateWorkspace(
    true,
    workspace,
    manualWs,
  );

  const [targetCluster, setTargetCluster] = useState(
    () => initialCluster || clusters?.[0]?.name || "",
  );
  const [storageClasses, setStorageClasses] = useState<StorageClassView[]>([]);
  const [loadingSc, setLoadingSc] = useState(false);
  const [storageClassName, setStorageClassName] = useState("");
  const [accessMode, setAccessMode] = useState<AccessModeId>("ReadWriteOnce");
  const [amount, setAmount] = useState("100");
  const [unit, setUnit] = useState<StorageUnit>("Gi");
  const [formError, setFormError] = useState("");

  useEffect(() => {
    const trimmed = workspace.trim();
    if (trimmed) {
      setManualWs(trimmed);
    } else if (!manualWs && workspaces.length > 0) {
      setManualWs(workspaces[0] ?? "");
    }
  }, [workspace, workspaces, manualWs]);

  useEffect(() => {
    let live = true;
    setLoadingSc(true);
    listStorageClasses(targetWs || undefined)
      .then((list) => {
        if (!live) return;
        setStorageClasses(list);
        if (!storageClassName && list.length > 0) {
          const defSc =
            list.find((sc) => sc.isDefault) ??
            list.find((sc) => sc.isDefaultShared) ??
            list[0];
          if (defSc) {
            setStorageClassName(defSc.name);
            if (
              defSc.defaultAccessMode === "ReadWriteOnce" ||
              defSc.defaultAccessMode === "ReadWriteMany" ||
              defSc.defaultAccessMode === "ReadOnlyMany"
            ) {
              setAccessMode(defSc.defaultAccessMode);
            }
          }
        }
      })
      .catch(() => {
        if (live) setStorageClasses([]);
      })
      .finally(() => {
        if (live) setLoadingSc(false);
      });
    return () => {
      live = false;
    };
  }, [targetWs]);

  const selectedSc = useMemo(
    () => storageClasses.find((sc) => sc.name === storageClassName),
    [storageClasses, storageClassName],
  );

  const maxStorageQuota = useMemo(() => {
    const raw = workspaceSummary ? getPath(workspaceSummary, "spec.quota.maxStorage") : undefined;
    return typeof raw === "string" && raw.trim() ? raw.trim() : "";
  }, [workspaceSummary]);

  const sizeValidation = useMemo(() => {
    const trimmed = amount.trim();
    if (!trimmed || !/^\d+$/.test(trimmed)) {
      return {
        ok: false as const,
        error: zh ? "请输入正整数容量。" : "Enter a positive integer capacity.",
      };
    }
    const n = Number(trimmed);
    if (!Number.isSafeInteger(n) || n <= 0) {
      return {
        ok: false as const,
        error: zh ? "容量必须大于 0。" : "Capacity must be greater than 0.",
      };
    }
    const quantity = `${n}${unit}`;
    const bytes = parseStorageQuantityBytes(quantity);
    if (bytes === null || bytes > 1024 ** 5) {
      return {
        ok: false as const,
        error: zh ? "容量超出允许范围（最大 1Pi）。" : "Capacity exceeds 1Pi limit.",
      };
    }
    return { ok: true as const, quantity, bytes };
  }, [amount, unit, zh]);

  const nameError = nameTouched ? validateName(name, locale, def) : undefined;

  const submit = useMutation(
    async (req: { body: Record<string, unknown>; ws: string; cluster?: string }) =>
      createKind(def.id, req.body, req.ws, req.cluster),
    (created, req) => {
      notify(t("drawer.createdToast", { kind: def.kind, name: name.trim() }), "success");
      onCreated(created, req.cluster);
      onCancel();
    },
  );

  const handleSubmit = () => {
    setFormError("");
    setNameTouched(true);
    const nErr = validateName(name, locale, def);
    if (nErr) {
      setFormError(nErr);
      return;
    }
    if (!targetWs.trim()) {
      setFormError(zh ? "请选择目标工作空间。" : "Select a target workspace.");
      return;
    }
    if (!sizeValidation.ok) {
      setFormError(sizeValidation.error);
      return;
    }
    const body: Record<string, unknown> = {
      name: name.trim(),
      accessModes: [accessMode],
      resources: {
        requests: {
          storage: sizeValidation.quantity,
        },
      },
    };
    if (storageClassName.trim()) {
      body.storageClassName = storageClassName.trim();
    }
    submit.run(`create-pvc ${name.trim()}`, {
      body,
      ws: targetWs.trim(),
      cluster: targetCluster.trim() || undefined,
    });
  };

  const supportedModes = selectedSc?.supportedAccessModes ?? [];
  const accessModeUnlisted =
    supportedModes.length > 0 && !supportedModes.includes(accessMode);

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
            {targetWs ? (
              <Badge variant="secondary" className="font-mono text-[11px]">
                {zh ? "工作空间：" : "Workspace: "}
                {targetWs}
              </Badge>
            ) : null}
            {loadingSc ? (
              <span className="text-xs text-muted-foreground">
                {zh ? "正在同步存储类…" : "Loading StorageClasses…"}
              </span>
            ) : null}
          </>
        }
      />

      <PageBody className="mx-auto w-full max-w-5xl">
        {formError ? <Notice kind="error" message={formError} /> : null}
        {submit.error ? (
          <Notice
            kind="error"
            message={zh ? "创建持久卷失败" : "Failed to create volume"}
            hint={errorLine(submit.error)}
          />
        ) : null}

        <FormSection
          title={zh ? "基础信息" : "Identity"}
          description={
            zh
              ? "指定数据卷名称，可在同一工作空间的开发机、训练与推理任务中挂载。"
              : "Name this volume so workloads in the same workspace can mount it."
          }
        >
          <FormRow
            label={t("common.name")}
            required
            htmlFor="pvc-name"
            error={nameError}
            hint={zh ? "仅支持小写字母、数字和连字符（1–63 字符）。" : "Lowercase DNS-1123 label (1–63 chars)."}
          >
            <Input
              id="pvc-name"
              className="font-mono"
              value={name}
              onChange={(ev) => {
                setName(ev.target.value);
                if (!nameTouched) setNameTouched(true);
              }}
              placeholder="dataset-shared"
              autoComplete="off"
              spellCheck={false}
              aria-invalid={Boolean(nameError)}
            />
          </FormRow>

          {showWorkspacePicker ? (
            <FormRow
              label={zh ? "目标工作空间" : "Target Workspace"}
              required
              htmlFor="pvc-workspace"
            >
              {workspaces.length > 0 ? (
                <NativeSelect
                  id="pvc-workspace"
                  value={manualWs}
                  onChange={(ev) => setManualWs(ev.target.value)}
                >
                  <option value="">{zh ? "请选择工作空间" : "Select workspace"}</option>
                  {workspaces.map((ws) => (
                    <option key={ws} value={ws}>
                      {ws}
                    </option>
                  ))}
                </NativeSelect>
              ) : (
                <Input
                  id="pvc-workspace"
                  className="font-mono"
                  value={manualWs}
                  onChange={(ev) => setManualWs(ev.target.value)}
                  placeholder="team-a"
                />
              )}
            </FormRow>
          ) : null}

          {(clusters?.length ?? 0) > 1 ? (
            <FormRow label={zh ? "目标集群" : "Target Cluster"} htmlFor="pvc-cluster">
              <NativeSelect
                id="pvc-cluster"
                value={targetCluster}
                onChange={(ev) => setTargetCluster(ev.target.value)}
              >
                {(clusters ?? []).map((c) => (
                  <option key={c.name} value={c.name}>
                    {c.displayName ? `${c.displayName} (${c.name})` : c.name}
                  </option>
                ))}
              </NativeSelect>
            </FormRow>
          ) : null}
        </FormSection>

        <FormSection
          title={zh ? "存储类与容量规格" : "Storage Class & Capacity"}
          description={
            zh
              ? "根据业务需要选择存储类、目标容量与访问模式。支持在线扩容的存储类后续可随时扩容。"
              : "Pick a StorageClass, capacity, and access mode. Expandable classes can be grown online later."
          }
        >
          <FormRow label={zh ? "存储类 (StorageClass)" : "Storage Class"} htmlFor="pvc-sc">
            <div className="flex flex-col gap-2">
              {storageClasses.length > 0 ? (
                <NativeSelect
                  id="pvc-sc"
                  value={storageClassName}
                  onChange={(ev) => {
                    const nextName = ev.target.value;
                    setStorageClassName(nextName);
                    const sc = storageClasses.find((item) => item.name === nextName);
                    if (
                      sc &&
                      (sc.defaultAccessMode === "ReadWriteOnce" ||
                        sc.defaultAccessMode === "ReadWriteMany" ||
                        sc.defaultAccessMode === "ReadOnlyMany")
                    ) {
                      setAccessMode(sc.defaultAccessMode);
                    }
                  }}
                >
                  <option value="">
                    {zh ? "使用集群默认存储类" : "Cluster default StorageClass"}
                  </option>
                  {storageClasses.map((sc) => {
                    const tags = [
                      sc.displayName && sc.displayName !== sc.name ? sc.displayName : undefined,
                      sc.isDefault ? (zh ? "默认" : "default") : undefined,
                      sc.isDefaultShared ? (zh ? "默认共享" : "default-shared") : undefined,
                      sc.allowVolumeExpansion
                        ? zh
                          ? "支持在线扩容"
                          : "expandable"
                        : zh
                          ? "不支持扩容"
                          : "fixed-size",
                      sc.volumeBindingMode === "WaitForFirstConsumer"
                        ? zh
                          ? "延迟绑定"
                          : "WaitForFirstConsumer"
                        : undefined,
                    ].filter(Boolean);
                    return (
                      <option key={sc.name} value={sc.name}>
                        {tags.length > 0 ? `${sc.name} · ${tags.join(" · ")}` : sc.name}
                      </option>
                    );
                  })}
                </NativeSelect>
              ) : (
                <Input
                  id="pvc-sc"
                  className="font-mono"
                  value={storageClassName}
                  onChange={(ev) => setStorageClassName(ev.target.value)}
                  placeholder="block-nvme"
                />
              )}

              {selectedSc ? (
                <div className="flex flex-wrap items-center gap-1.5">
                  {selectedSc.isDefault ? (
                    <Pill label={zh ? "集群默认" : "Default"} tone="live" />
                  ) : null}
                  {selectedSc.isDefaultShared ? (
                    <Pill label={zh ? "默认共享存储" : "Default Shared"} tone="live" />
                  ) : null}
                  <Pill
                    label={
                      selectedSc.allowVolumeExpansion
                        ? zh
                          ? "支持在线扩容"
                          : "Online Expansion"
                        : zh
                          ? "不支持在线扩容"
                          : "No Expansion"
                    }
                    tone={selectedSc.allowVolumeExpansion ? "ready" : "degraded"}
                  />
                  {selectedSc.volumeBindingMode ? (
                    <Badge variant="outline" className="font-mono text-[11px]">
                      {selectedSc.volumeBindingMode === "WaitForFirstConsumer"
                        ? zh
                          ? "延迟绑定 (WaitForFirstConsumer)"
                          : "WaitForFirstConsumer"
                        : selectedSc.volumeBindingMode}
                    </Badge>
                  ) : null}
                  {selectedSc.reclaimPolicy ? (
                    <Badge variant="secondary" className="font-mono text-[11px]">
                      {zh ? `回收策略：${selectedSc.reclaimPolicy}` : `Reclaim: ${selectedSc.reclaimPolicy}`}
                    </Badge>
                  ) : null}
                </div>
              ) : null}

              {selectedSc?.volumeBindingMode === "WaitForFirstConsumer" ? (
                <p className="text-xs text-muted-foreground">
                  {zh
                    ? "提示：该存储类采用延迟绑定，PVC 创建后会先处于 Pending 状态，首次被开发机或任务挂载调度时自动完成绑定。"
                    : "Note: WaitForFirstConsumer keeps the PVC Pending until the first workload mounts and schedules it."}
                </p>
              ) : null}
            </div>
          </FormRow>

          <FormRow
            label={zh ? "申请容量" : "Capacity"}
            required
            htmlFor="pvc-size-amount"
            error={!sizeValidation.ok ? sizeValidation.error : undefined}
            hint={
              maxStorageQuota
                ? zh
                  ? `当前工作空间总存储配额上限：${maxStorageQuota}。`
                  : `Workspace total storage quota cap: ${maxStorageQuota}.`
                : undefined
            }
          >
            <div className="flex flex-wrap items-center gap-2">
              <Input
                id="pvc-size-amount"
                type="number"
                min={1}
                step={1}
                className="w-[150px] font-mono"
                value={amount}
                onChange={(ev) => setAmount(ev.target.value)}
              />
              <NativeSelect
                aria-label={zh ? "容量单位" : "Capacity Unit"}
                className="w-[88px] font-mono"
                value={unit}
                onChange={(ev) => setUnit(ev.target.value as StorageUnit)}
              >
                {STORAGE_UNITS.map((u) => (
                  <option key={u} value={u}>
                    {u}
                  </option>
                ))}
              </NativeSelect>
              <div className="flex flex-wrap items-center gap-1.5">
                {QUICK_SIZES.map((preset) => {
                  const active = amount.trim() === preset.amount && unit === preset.unit;
                  return (
                    <Button
                      key={preset.label}
                      type="button"
                      variant={active ? "secondary" : "outline"}
                      size="sm"
                      className="h-9 font-mono text-xs"
                      onClick={() => {
                        setAmount(preset.amount);
                        setUnit(preset.unit);
                      }}
                    >
                      {preset.label}
                    </Button>
                  );
                })}
              </div>
            </div>
          </FormRow>

          <FormRow label={zh ? "访问模式" : "Access Mode"} required>
            <div className="flex flex-col gap-2">
              <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
                {ACCESS_MODE_OPTIONS.map((opt) => {
                  const selected = accessMode === opt.id;
                  const recommended = supportedModes.includes(opt.id);
                  return (
                    <button
                      key={opt.id}
                      type="button"
                      onClick={() => setAccessMode(opt.id)}
                      className={`flex cursor-pointer flex-col gap-1 rounded-lg border p-3 text-left transition-colors ${
                        selected
                          ? "border-primary bg-primary/8 ring-1 ring-primary/25"
                          : "border-border bg-card hover:bg-muted/50"
                      }`.trim()}
                    >
                      <div className="flex items-center justify-between gap-2">
                        <span className="text-xs font-semibold text-foreground">
                          {zh ? opt.zhTitle : opt.enTitle}
                        </span>
                        <div className="flex items-center gap-1">
                          {recommended ? (
                            <Badge variant="outline" className="px-1.5 text-[10px]">
                              {zh ? "推荐" : "Rec"}
                            </Badge>
                          ) : null}
                          <Badge
                            variant={selected ? "default" : "secondary"}
                            className="font-mono text-[10px]"
                          >
                            {opt.short}
                          </Badge>
                        </div>
                      </div>
                      <span className="text-[11px] leading-snug text-muted-foreground">
                        {zh ? opt.zhHint : opt.enHint}
                      </span>
                    </button>
                  );
                })}
              </div>
              {accessModeUnlisted ? (
                <p className="text-xs text-muted-foreground">
                  {zh
                    ? `提示：存储类「${selectedSc?.name}」默认识别模式为 ${supportedModes.join(" / ")}，若底层存储驱动实际支持 ${accessMode} 可直接提交（也可在 StorageClass 上添加 kubeport.scclabs.dev/access-modes 注解声明）。`
                    : `Note: StorageClass "${selectedSc?.name}" defaults to ${supportedModes.join(" / ")}; you can still submit ${accessMode} if the CSI driver supports it (or declare kubeport.scclabs.dev/access-modes on the StorageClass).`}
                </p>
              ) : null}
            </div>
          </FormRow>
        </FormSection>
      </PageBody>

      <PageFooterBar>
        <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
          <Badge variant="secondary" className="gap-1 font-normal">
            <HardDriveIcon className="h-3 w-3" aria-hidden="true" />
            <strong className="font-medium text-foreground">
              {sizeValidation.ok ? sizeValidation.quantity : "—"}
            </strong>
            <span>· {accessMode === "ReadWriteMany" ? "RWX" : accessMode === "ReadOnlyMany" ? "ROX" : "RWO"}</span>
          </Badge>
          {storageClassName ? (
            <Badge variant="outline" className="font-mono font-normal">
              {storageClassName}
            </Badge>
          ) : null}
          {targetWs ? (
            <Badge variant="secondary" className="font-mono font-normal">
              {targetWs}
            </Badge>
          ) : null}
        </div>
        <div className="flex items-center gap-2.5">
          <Button variant="outline" disabled={submit.pending} onClick={onCancel}>
            {t("common.cancel")}
          </Button>
          <Button
            disabled={submit.pending || !sizeValidation.ok || !targetWs.trim()}
            onClick={handleSubmit}
          >
            {submit.pending ? t("drawer.submitting") : t("drawer.submitCreate")}
          </Button>
        </div>
      </PageFooterBar>
    </Page>
  );
}
