import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  apiFetch,
  apiJSON,
  APIError,
  type AuthConfig,
  type Capabilities,
  type DiagnosisResponse,
  type ExecResponse,
  type FileSessionResponse,
  type InstanceTypeView,
  type K8sList,
  type K8sObject,
  type OpenAPIDocument,
  type Overview,
  type StorageClassListResponse,
  type UsageQueryResponse,
  type VersionInfo,
  type Whoami,
} from "./api";
import { currentAccount } from "./auth";
import {
  collectionPath,
  itemPath,
  type ResourceMeta,
} from "./catalog";

export const queryKeys = {
  version: ["version"] as const,
  authConfig: ["auth-config"] as const,
  whoami: (accountId: string | undefined) => ["whoami", accountId ?? "anonymous"] as const,
  capabilities: ["capabilities"] as const,
  openapi: ["openapi"] as const,
  overview: (namespace?: string) => ["overview", namespace ?? "cluster"] as const,
  workspaces: ["resources", "workspaces"] as const,
  instanceTypes: (namespace?: string) => ["instance-types", namespace ?? "cluster"] as const,
  storageClasses: ["storage-classes"] as const,
  usage: (namespace: string, from?: string, to?: string, groupBy?: string) =>
    ["usage", namespace, from ?? "", to ?? "", groupBy ?? ""] as const,
  list: (plural: string, namespace?: string) => ["resource-list", plural, namespace ?? "all"] as const,
  item: (plural: string, name: string, namespace?: string) =>
    ["resource-item", plural, namespace ?? "all", name] as const,
};

async function rawJSON<T>(path: string): Promise<T> {
  const res = await apiFetch(path);
  if (!res.ok) {
    let body = null;
    try {
      body = await res.json();
    } catch {
      body = null;
    }
    throw new APIError(res.status, body);
  }
  return (await res.json()) as T;
}

export function useVersion() {
  return useQuery({
    queryKey: queryKeys.version,
    queryFn: () => rawJSON<VersionInfo>("/v1/version"),
    staleTime: 5 * 60_000,
    retry: false,
  });
}

export function useAuthConfig() {
  return useQuery({
    queryKey: queryKeys.authConfig,
    queryFn: () => rawJSON<AuthConfig>("/v1/auth/config"),
    staleTime: 5 * 60_000,
    retry: false,
  });
}

export function useWhoami(enabled = true) {
  const account = currentAccount();
  return useQuery({
    queryKey: queryKeys.whoami(account?.id),
    queryFn: () => rawJSON<Whoami>("/v1/whoami"),
    enabled,
    retry: false,
    staleTime: 60_000,
  });
}

export function useCapabilities(enabled = true) {
  return useQuery({
    queryKey: queryKeys.capabilities,
    queryFn: () => rawJSON<Capabilities>("/v1/capabilities"),
    enabled,
    staleTime: 60_000,
    retry: false,
  });
}

export function useOpenAPI(enabled = true) {
  return useQuery({
    queryKey: queryKeys.openapi,
    queryFn: () => rawJSON<OpenAPIDocument>("/v1/openapi.json?installed=true"),
    enabled,
    staleTime: 5 * 60_000,
    retry: false,
  });
}

export function useOverview(namespace?: string, enabled = true) {
  const path = namespace
    ? `/v1/namespaces/${encodeURIComponent(namespace)}/overview`
    : "/v1/overview";
  return useQuery({
    queryKey: queryKeys.overview(namespace),
    queryFn: () => rawJSON<Overview>(path),
    enabled,
    refetchInterval: 30_000,
  });
}

export function useWorkspaces(enabled = true) {
  return useQuery({
    queryKey: queryKeys.workspaces,
    queryFn: () => rawJSON<K8sList>("/v1/workspaces"),
    enabled,
    staleTime: 30_000,
  });
}

export function useInstanceTypes(namespace?: string, enabled = true) {
  const path = namespace
    ? `/v1/namespaces/${encodeURIComponent(namespace)}/instancetypes`
    : "/v1/instancetypes";
  return useQuery({
    queryKey: queryKeys.instanceTypes(namespace),
    queryFn: () => rawJSON<{ items: InstanceTypeView[]; total: number }>(path),
    enabled,
    staleTime: 15_000,
  });
}

export function useStorageClasses(enabled = true) {
  return useQuery({
    queryKey: queryKeys.storageClasses,
    queryFn: () => rawJSON<StorageClassListResponse>("/v1/storageclasses"),
    enabled,
    staleTime: 60_000,
  });
}

export function useUsage(namespace: string | undefined, from?: string, to?: string, groupBy?: string) {
  const params = new URLSearchParams();
  if (from) {
    params.set("from", from);
  }
  if (to) {
    params.set("to", to);
  }
  if (groupBy) {
    params.set("groupBy", groupBy);
  }
  const query = params.toString();
  return useQuery({
    queryKey: queryKeys.usage(namespace ?? "", from, to, groupBy),
    queryFn: () =>
      rawJSON<UsageQueryResponse>(
        `/v1/namespaces/${encodeURIComponent(namespace ?? "")}/usage${query ? `?${query}` : ""}`,
      ),
    enabled: Boolean(namespace),
    refetchInterval: 60_000,
  });
}

export function useResourceList(meta: ResourceMeta | undefined, namespace: string | undefined, enabled = true) {
  const path = meta ? collectionPath(meta, namespace) : "";
  return useQuery({
    queryKey: queryKeys.list(meta?.plural ?? "", namespace),
    queryFn: () => rawJSON<K8sList>(path),
    enabled: Boolean(meta) && enabled,
    staleTime: 10_000,
    refetchInterval: 30_000,
  });
}

export function useResource(meta: ResourceMeta | undefined, name: string | undefined, namespace: string | undefined, enabled = true) {
  const path = meta && name ? itemPath(meta, name, namespace) : "";
  return useQuery({
    queryKey: queryKeys.item(meta?.plural ?? "", name ?? "", namespace),
    queryFn: () => rawJSON<K8sObject>(path),
    enabled: Boolean(meta) && Boolean(name) && enabled,
    refetchInterval: 20_000,
  });
}

export function useDiagnosis(
  meta: ResourceMeta | undefined,
  name: string | undefined,
  namespace: string | undefined,
  enabled: boolean,
) {
  const path =
    meta && name && namespace
      ? `${collectionPath(meta, namespace)}/${encodeURIComponent(name)}:diagnose`
      : "";
  return useQuery({
    queryKey: ["diagnose", meta?.plural ?? "", namespace ?? "", name ?? ""],
    queryFn: () => rawJSON<DiagnosisResponse>(path),
    enabled: Boolean(path) && enabled,
    retry: false,
  });
}

export async function runExec(
  meta: ResourceMeta,
  namespace: string,
  name: string,
  body: {
    command: string[];
    container?: string;
    pod?: string;
    role?: string;
    rank?: number;
    replica?: number;
  },
): Promise<ExecResponse> {
  return apiJSON<ExecResponse>(
    `${collectionPath(meta, namespace)}/${encodeURIComponent(name)}:exec`,
    { method: "POST", body: JSON.stringify(body) },
  );
}

export async function openFileSession(
  namespace: string,
  scope = "files:rw",
  ttlSeconds = 900,
): Promise<FileSessionResponse> {
  return apiJSON<FileSessionResponse>(
    `/v1/namespaces/${encodeURIComponent(namespace)}/volumes:file-session`,
    { method: "POST", body: JSON.stringify({ scope, ttlSeconds }) },
  );
}

export function useApplyResource(meta: ResourceMeta, namespace: string | undefined) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: async ({ name, object, method }: { name?: string; object: unknown; method: "POST" | "PUT" }) => {
      const path = name ? itemPath(meta, name, namespace) : collectionPath(meta, namespace);
      return apiJSON<K8sObject>(path, {
        method,
        body: JSON.stringify(object),
      });
    },
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: queryKeys.list(meta.plural, namespace) });
      void client.invalidateQueries({ queryKey: ["resource-item", meta.plural] });
    },
  });
}

export function usePatchResource(meta: ResourceMeta, namespace: string | undefined) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: async ({ name, patch }: { name: string; patch: Record<string, unknown> }) =>
      apiJSON<K8sObject>(itemPath(meta, name, namespace), {
        method: "PATCH",
        headers: { "Content-Type": "application/merge-patch+json" },
        body: JSON.stringify(patch),
      }),
    onSuccess: (_data, vars) => {
      void client.invalidateQueries({ queryKey: queryKeys.list(meta.plural, namespace) });
      void client.invalidateQueries({ queryKey: queryKeys.item(meta.plural, vars.name, namespace) });
    },
  });
}

export function useDeleteResource(meta: ResourceMeta, namespace: string | undefined) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: async (name: string) => {
      const res = await apiFetch(itemPath(meta, name, namespace), { method: "DELETE" });
      if (!res.ok && res.status !== 404) {
        let body = null;
        try {
          body = await res.json();
        } catch {
          body = null;
        }
        throw new APIError(res.status, body);
      }
    },
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: queryKeys.list(meta.plural, namespace) });
    },
  });
}
