import { useEffect, useMemo, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import YAML from "yaml";
import { BracesIcon, ListChecksIcon, LoaderCircleIcon } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { NativeSelect } from "@/components/ui/native-select";
import { Textarea } from "@/components/ui/textarea";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { ErrorNotice } from "@/components/common";
import { useI18n } from "@/i18n";
import { useApplyResource } from "@/queries";
import { useSession } from "@/session";
import { collectionPath, itemPath, type ResourceMeta } from "@/catalog";
import { editableCopy, starter } from "@/lib/templates";
import type { JSONSchema } from "@/api";
import { queryKeys } from "@/queries";
import { cn } from "@/lib/utils";

export function ManifestEditor({
  meta,
  mode,
  initial,
  namespace,
  onSaved,
}: {
  meta: ResourceMeta;
  mode: "create" | "edit";
  initial?: Record<string, unknown>;
  namespace?: string;
  onSaved?: (name: string) => void;
}) {
  const { t } = useI18n();
  const session = useSession();
  const navigate = useNavigate();
  const client = useQueryClient();
  const apply = useApplyResource(meta, namespace);
  const [tab, setTab] = useState<"form" | "manifest">("form");
  const [object, setObject] = useState<Record<string, unknown>>(() =>
    initial ? editableCopy(initial) : starter(meta.plural, meta.kind, meta.namespaced, namespace ?? session.workspace),
  );
  const [text, setText] = useState(() => YAML.stringify(object));
  const [error, setError] = useState<unknown>();
  const [parseError, setParseError] = useState<string>();

  const specSchema = useMemo(() => {
    const schema = session.openapi?.components?.schemas?.[meta.kind];
    const spec = schema?.properties?.spec;
    return spec ?? schema;
  }, [session.openapi, meta.kind]);

  const name = String((object.metadata as Record<string, unknown> | undefined)?.name ?? "");
  const title = mode === "create" ? t("workloads.create", { kind: meta.kind }) : t("workloads.edit", { kind: meta.kind });

  function switchTab(next: "form" | "manifest") {
    if (next === tab) {
      return;
    }
    if (next === "manifest") {
      setText(YAML.stringify(object));
      setParseError(undefined);
    } else {
      try {
        const parsed = YAML.parse(text) as Record<string, unknown>;
        if (!parsed || typeof parsed !== "object") {
          throw new Error("manifest is not an object");
        }
        setObject(parsed);
        setParseError(undefined);
      } catch (err) {
        setParseError(err instanceof Error ? err.message : String(err));
        return;
      }
    }
    setTab(next);
  }

  function submit() {
    let payload = object;
    if (tab === "manifest") {
      try {
        payload = YAML.parse(text) as Record<string, unknown>;
      } catch (err) {
        setParseError(err instanceof Error ? err.message : String(err));
        return;
      }
    }
    const payloadName = String((payload.metadata as Record<string, unknown> | undefined)?.name ?? "");
    if (!payloadName) {
      setParseError("metadata.name is required");
      return;
    }
    setParseError(undefined);
    setError(undefined);
    apply.mutate(
      { object: payload, method: mode === "create" ? "POST" : "PUT", name: mode === "create" ? undefined : payloadName },
      {
        onSuccess: () => {
          void client.invalidateQueries({ queryKey: queryKeys.item(meta.plural, payloadName, namespace) });
          if (onSaved) {
            onSaved(payloadName);
            return;
          }
          void navigate({
            to: meta.namespaced ? "/r/$plural/$namespace/$name" : "/r/$plural/$name",
            params: meta.namespaced
              ? { plural: meta.plural, namespace: namespace ?? "", name: payloadName }
              : { plural: meta.plural, name: payloadName },
            search: { workspace: session.workspace },
          });
        },
        onError: (err) => setError(err),
      },
    );
  }

  const metadata = (object.metadata as Record<string, unknown> | undefined) ?? {};

  return (
    <div className="flex flex-col gap-4">
      <Tabs value={tab} onValueChange={(value) => switchTab(value as "form" | "manifest")}>
        <TabsList>
          <TabsTrigger value="form">
            <ListChecksIcon className="h-3.5 w-3.5" />
            {t("resources.form")}
          </TabsTrigger>
          <TabsTrigger value="manifest">
            <BracesIcon className="h-3.5 w-3.5" />
            {t("resources.yaml")}
          </TabsTrigger>
        </TabsList>

        <TabsContent value="form" className="mt-4">
          <div className="flex flex-col gap-4">
            <section className="rounded-xl border border-border/70 bg-card">
              <div className="border-b border-border/60 px-5 py-3">
                <h3 className="text-[13px] font-semibold text-foreground">metadata</h3>
              </div>
              <div className="flex flex-col gap-3 px-5 py-4">
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <div className="flex flex-col gap-1.5">
                    <Label htmlFor="kp-manifest-name">
                      {t("common.name")} <span className="text-destructive">*</span>
                    </Label>
                    <Input
                      id="kp-manifest-name"
                      className="font-mono"
                      value={name}
                      disabled={mode === "edit"}
                      onChange={(event) => {
                        const next = structuredClone(object);
                        next.metadata = { ...metadata, name: event.target.value };
                        setObject(next);
                      }}
                      placeholder="example"
                    />
                  </div>
                  {meta.namespaced ? (
                    <div className="flex flex-col gap-1.5">
                      <Label htmlFor="kp-manifest-namespace">{t("common.namespace")}</Label>
                      <Input
                        id="kp-manifest-namespace"
                        className="font-mono"
                        value={String(metadata.namespace ?? namespace ?? session.workspace ?? "")}
                        disabled={mode === "edit"}
                        onChange={(event) => {
                          const next = structuredClone(object);
                          next.metadata = { ...metadata, namespace: event.target.value };
                          setObject(next);
                        }}
                      />
                    </div>
                  ) : null}
                </div>
              </div>
            </section>

            <section className="rounded-xl border border-border/70 bg-card">
              <div className="flex items-center justify-between gap-3 border-b border-border/60 px-5 py-3">
                <h3 className="text-[13px] font-semibold text-foreground">spec</h3>
                <span className="text-[11px] text-muted-foreground">{t("resources.schemaHint")}</span>
              </div>
              <div className="flex flex-col gap-3 px-5 py-4">
                {specSchema?.properties ? (
                  Object.entries(specSchema.properties)
                    .filter(([, schema]) => !schema["x-kubernetes-preserve-unknown-fields"] || schema.type)
                    .sort(([a], [b]) => a.localeCompare(b))
                    .map(([key, schema]) => (
                      <SchemaField
                        key={key}
                        property={key}
                        schema={schema}
                        required={(specSchema.required ?? []).includes(key)}
                        value={(object.spec as Record<string, unknown> | undefined)?.[key]}
                        onChange={(value) => {
                          const next = structuredClone(object);
                          const spec = (next.spec as Record<string, unknown> | undefined) ?? {};
                          if (value === undefined) {
                            delete spec[key];
                          } else {
                            spec[key] = value;
                          }
                          next.spec = spec;
                          setObject(next);
                        }}
                      />
                    ))
                ) : (
                  <p className="text-xs text-muted-foreground">{t("resources.schemaHint")}</p>
                )}
              </div>
            </section>
          </div>
        </TabsContent>

        <TabsContent value="manifest" className="mt-4">
          <Textarea
            className="min-h-[520px] font-mono text-[12px] leading-relaxed"
            spellCheck={false}
            value={text}
            onChange={(event) => setText(event.target.value)}
          />
          <p className="mt-1.5 text-[11.5px] text-muted-foreground">{t("workloads.manifestHint")}</p>
        </TabsContent>
      </Tabs>

      {parseError ? <ErrorNotice error={new Error(parseError)} /> : null}
      <ErrorNotice error={error} />

      <div className="flex items-center justify-end gap-2">
        <Button
          variant="outline"
          onClick={() => {
            void navigate({
              to: "/r/$plural",
              params: { plural: meta.plural },
              search: { workspace: session.workspace },
            });
          }}
        >
          {t("common.cancel")}
        </Button>
        <Button onClick={submit} disabled={apply.isPending || !name}>
          {apply.isPending ? <LoaderCircleIcon className="h-3.5 w-3.5 animate-spin" /> : null}
          {title}
        </Button>
      </div>

      <p className="text-[11px] text-muted-foreground">
        {mode === "create" ? "POST " : "PUT "}
        <span className="font-mono">
          {mode === "create" ? collectionPath(meta, namespace) : itemPath(meta, name, namespace)}
        </span>
      </p>
    </div>
  );
}

function SchemaField({
  property,
  schema,
  required,
  value,
  onChange,
}: {
  property: string;
  schema: JSONSchema;
  required: boolean;
  value: unknown;
  onChange: (value: unknown) => void;
}) {
  const type = Array.isArray(schema.type) ? schema.type[0] : schema.type;
  const description = schema.description ? schema.description.split("\n")[0].slice(0, 140) : undefined;
  const id = `kp-field-${property}`;

  return (
    <div className="grid grid-cols-1 gap-1.5 md:grid-cols-[190px_minmax(0,1fr)] md:items-start md:gap-4">
      <div className="flex flex-col gap-0.5 pt-1">
        <Label htmlFor={id} className="font-mono text-[12px]">
          {property}
          {required ? <span className="ml-0.5 text-destructive">*</span> : null}
        </Label>
        {description ? (
          <span className="text-[10.5px] leading-snug text-muted-foreground">{description}</span>
        ) : null}
      </div>
      <div className="min-w-0">
        {schema.enum && schema.enum.length > 0 ? (
          <NativeSelect
            id={id}
            className="w-full"
            value={value === undefined ? "" : String(value)}
            onChange={(event) => onChange(event.target.value || undefined)}
          >
            <option value="">—</option>
            {schema.enum.map((item) => (
              <option key={String(item)} value={String(item)}>
                {String(item)}
              </option>
            ))}
          </NativeSelect>
        ) : type === "boolean" ? (
          <NativeSelect
            id={id}
            className="w-full"
            value={value === undefined ? "" : String(value)}
            onChange={(event) =>
              onChange(event.target.value === "" ? undefined : event.target.value === "true")
            }
          >
            <option value="">—</option>
            <option value="true">true</option>
            <option value="false">false</option>
          </NativeSelect>
        ) : type === "integer" || type === "number" ? (
          <Input
            id={id}
            type="number"
            className="font-mono"
            value={value === undefined ? "" : String(value)}
            onChange={(event) => onChange(event.target.value === "" ? undefined : Number(event.target.value))}
          />
        ) : type === "array" && schema.items?.type === "string" ? (
          <Input
            id={id}
            className="font-mono"
            placeholder="comma,separated,values"
            value={Array.isArray(value) ? value.map(String).join(", ") : ""}
            onChange={(event) =>
              onChange(
                event.target.value.trim() === ""
                  ? undefined
                  : event.target.value.split(",").map((item) => item.trim()),
              )
            }
          />
        ) : type === "object" || type === "array" ? (
          <JsonField id={id} value={value} onChange={onChange} />
        ) : (
          <Input
            id={id}
            className="font-mono"
            value={value === undefined ? "" : String(value)}
            onChange={(event) => onChange(event.target.value === "" ? undefined : event.target.value)}
          />
        )}
      </div>
    </div>
  );
}

function JsonField({
  id,
  value,
  onChange,
}: {
  id: string;
  value: unknown;
  onChange: (value: unknown) => void;
}) {
  const [text, setText] = useState(() => (value === undefined ? "" : JSON.stringify(value, null, 2)));
  const [invalid, setInvalid] = useState(false);

  useEffect(() => {
    setText(value === undefined ? "" : JSON.stringify(value, null, 2));
    setInvalid(false);
  }, [value]);

  return (
    <div className="flex flex-col gap-1">
      <Textarea
        id={id}
        className={cn("min-h-[96px] font-mono text-[11.5px]", invalid && "border-destructive")}
        spellCheck={false}
        value={text}
        onChange={(event) => {
          const next = event.target.value;
          setText(next);
          if (next.trim() === "") {
            setInvalid(false);
            onChange(undefined);
            return;
          }
          try {
            onChange(JSON.parse(next));
            setInvalid(false);
          } catch {
            setInvalid(true);
          }
        }}
      />
      {invalid ? <span className="text-[11px] text-destructive">invalid JSON</span> : null}
    </div>
  );
}
