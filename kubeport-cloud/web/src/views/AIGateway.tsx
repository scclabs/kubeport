/**
 * AI Gateway Management Console (`#/aigateway`):
 *   - Models: view routed OpenAI-compatible models, token rate cards (per 1M tokens),
 *     routing strategies, and backend pools; platform_admin can create/update/delete models.
 *   - API Keys: workspace-scoped `kp_ai_*` credential issuance with RPM/TPM/monthly budget
 *     caps, sub-wallet binding, and copyable OpenAI SDK/curl snippets.
 *   - Usage & Settlements: token breakdowns (prompt, cached, completion, reasoning),
 *     6dp accrued request charges, and 2dp batched wallet settlements.
 */

import { useState } from "react";
import {
  createWorkspaceAIKey,
  deleteAIModel,
  getWorkspaceAIUsage,
  listAIModels,
  listGlobalAIUsage,
  listWorkspaceAIKeys,
  revokeWorkspaceAIKey,
  settleAIBilling,
  upsertAIModel,
  type AIAPIKeyRecord,
  type AIModelRecord,
  type CreatedAIAPIKey,
} from "../api";
import { href } from "../router";
import { useAsync } from "../useAsync";
import { errorLine, useMutation } from "../useMutation";
import type { ViewProps } from "../viewprops";
import { useI18n } from "../i18n";
import {
  CardSubTabs,
  Empty,
  Metric,
  Notice,
  PageHeader,
  Pill,
  StatusBadge,
  timeAgo,
} from "../ui";
import { copyText, notify } from "../toast";

type AIGatewayTab = "models" | "keys" | "usage";

function resolveTab(raw?: string): AIGatewayTab {
  if (raw === "keys" || raw === "usage") {
    return raw;
  }
  return "models";
}

function billingModeLabel(zh: boolean, mode: string): string {
  switch (mode) {
    case "token":
      return zh ? "按 Token 计费" : "Token Metered";
    case "dedicated":
      return zh ? "独占包机 (0元)" : "Dedicated (0 Token Cost)";
    case "free":
      return zh ? "免费" : "Free";
    default:
      return mode;
  }
}

export function AIGatewayView({ route, fleet, workspace }: ViewProps) {
  const { locale } = useI18n();
  const zh = locale === "zh";
  const caps = fleet.capabilities;
  const isAdmin = caps.isPlatformAdmin || caps.canManageUsers;
  const activeTab = resolveTab(route.tab);
  const effectiveWs = workspace || fleet.workspaces[0] || fleet.allWorkspaces[0]?.name || "";

  const tabUrl = (tab: AIGatewayTab) =>
    href({
      view: "aigateway",
      tab: tab === "models" ? undefined : tab,
      workspace: workspace || undefined,
    });

  return (
    <div className="pane-scroll">
      <PageHeader
        title={zh ? "AI 模型网关" : "AI Model Gateway"}
        subtitle={
          zh
            ? "OpenAI 兼容推理统一接入 (/ai/v1)、多后端权重/优先级/延迟路由、按百万 Token 计价与钱包异步结算"
            : "OpenAI-compatible /ai/v1 ingress, multi-backend routing, 1M-token rate cards, and async wallet settlement"
        }
      />

      <div className="ve-page-body stack">
        <CardSubTabs
          ariaLabel={zh ? "AI 网关标签页" : "AI Gateway Sections"}
          items={[
            {
              id: "models",
              label: zh ? "模型路由与费率" : "Models & Rates",
              hrefUrl: tabUrl("models"),
              active: activeTab === "models",
            },
            {
              id: "keys",
              label: zh ? "AI API Keys" : "AI API Keys",
              hrefUrl: tabUrl("keys"),
              active: activeTab === "keys",
            },
            {
              id: "usage",
              label: zh ? "Token 用量与结算" : "Token Usage & Settlement",
              hrefUrl: tabUrl("usage"),
              active: activeTab === "usage",
            },
          ]}
        />

        {activeTab === "models" ? (
          <AIModelsPanel isAdmin={isAdmin} workspace={workspace} zh={zh} />
        ) : activeTab === "keys" ? (
          <AIKeysPanel workspace={effectiveWs} zh={zh} />
        ) : (
          <AIUsagePanel isAdmin={isAdmin} workspace={effectiveWs} scopedWorkspace={workspace} zh={zh} />
        )}
      </div>
    </div>
  );
}

function AIModelsPanel({
  isAdmin,
  workspace,
  zh,
}: {
  isAdmin: boolean;
  workspace: string;
  zh: boolean;
}) {
  const modelsReq = useAsync(() => listAIModels(workspace || undefined), [workspace]);

  const [showForm, setShowForm] = useState(false);
  const [name, setName] = useState("");
  const [displayName, setDisplayName] = useState("");
  const [ownerWorkspace, setOwnerWorkspace] = useState("");
  const [billingMode, setBillingMode] = useState("token");
  const [routingStrategy, setRoutingStrategy] = useState("weighted");
  const [currency, setCurrency] = useState("CNY");
  const [inputPrice, setInputPrice] = useState("2.00");
  const [cachedPrice, setCachedPrice] = useState("");
  const [outputPrice, setOutputPrice] = useState("6.00");
  const [reasoningPrice, setReasoningPrice] = useState("");
  const [backendId, setBackendId] = useState("primary");
  const [backendProvider, setBackendProvider] = useState("inferservice");
  const [backendUrl, setBackendUrl] = useState("");
  const [upstreamModel, setUpstreamModel] = useState("");
  const [backendKey, setBackendKey] = useState("");
  const [backendWeight, setBackendWeight] = useState("100");
  const [backendPriority, setBackendPriority] = useState("0");

  const saveMut = useMutation(
    async () =>
      upsertAIModel({
        name: name.trim(),
        displayName: displayName.trim() || undefined,
        ownerWorkspace: ownerWorkspace.trim() || undefined,
        billingMode,
        routingStrategy,
        currency: currency.trim() || "CNY",
        inputPricePer1M: inputPrice.trim() || undefined,
        cachedInputPricePer1M: cachedPrice.trim() || undefined,
        outputPricePer1M: outputPrice.trim() || undefined,
        reasoningPricePer1M: reasoningPrice.trim() || undefined,
        enabled: true,
        backends: [
          {
            id: backendId.trim() || "primary",
            provider: backendProvider.trim() || "inferservice",
            baseUrl: backendUrl.trim(),
            upstreamModel: upstreamModel.trim() || undefined,
            apiKey: backendKey.trim() || undefined,
            weight: Number(backendWeight) || 100,
            priority: Number(backendPriority) || 0,
            enabled: true,
          },
        ],
      }),
    (saved) => {
      notify(zh ? `已保存模型 ${saved.name}` : `Saved model ${saved.name}`, "success");
      setShowForm(false);
      setBackendKey("");
      modelsReq.reload();
    },
  );

  const deleteMut = useMutation(
    async (modName: string) => deleteAIModel(modName),
    (res) => {
      notify(zh ? `已删除模型 ${res.name}` : `Deleted model ${res.name}`, "info");
      modelsReq.reload();
    },
  );

  const loadForEdit = (m: AIModelRecord) => {
    setName(m.name);
    setDisplayName(m.displayName ?? "");
    setOwnerWorkspace(m.ownerWorkspace ?? "");
    setBillingMode(m.billingMode || "token");
    setRoutingStrategy(m.routingStrategy || "weighted");
    setCurrency(m.currency || "CNY");
    setInputPrice(m.inputPricePer1M ?? "");
    setCachedPrice(m.cachedInputPricePer1M ?? "");
    setOutputPrice(m.outputPricePer1M ?? "");
    setReasoningPrice(m.reasoningPricePer1M ?? "");
    const first = m.backends?.[0];
    if (first) {
      setBackendId(first.id || "primary");
      setBackendProvider(first.provider || "inferservice");
      setBackendUrl(first.baseUrl || "");
      setUpstreamModel(first.upstreamModel ?? "");
      setBackendWeight(String(first.weight ?? 100));
      setBackendPriority(String(first.priority ?? 0));
    }
    setBackendKey("");
    setShowForm(true);
  };

  const models = modelsReq.data?.items ?? [];

  return (
    <div className="stack">
      <div className="row" style={{ justifyContent: "space-between", alignItems: "center" }}>
        <div className="muted" style={{ fontSize: 13 }}>
          {zh
            ? "平台共享模型（token 计费）或工作空间独占模型（dedicated 自动免二次计费）。"
            : "Shared token-metered models or workspace-dedicated models (zero double-billing)."}
        </div>
        <div className="row" style={{ gap: 8 }}>
          <button type="button" className="btn" onClick={modelsReq.reload}>
            {zh ? "刷新" : "Refresh"}
          </button>
          {isAdmin ? (
            <button type="button" className="btn primary" onClick={() => setShowForm((v) => !v)}>
              {showForm ? (zh ? "收起表单" : "Close") : zh ? "+ 配置模型路由" : "+ Add / Update Model"}
            </button>
          ) : null}
        </div>
      </div>

      {modelsReq.error ? <Notice kind="error" message={errorLine(modelsReq.error)} /> : null}
      {saveMut.error ? <Notice kind="error" message={errorLine(saveMut.error)} /> : null}
      {deleteMut.error ? <Notice kind="error" message={errorLine(deleteMut.error)} /> : null}

      {showForm && isAdmin ? (
        <form
          className="card stack"
          style={{ padding: "14px 16px" }}
          onSubmit={(ev) => {
            ev.preventDefault();
            saveMut.run("save model", undefined);
          }}
        >
          <div style={{ fontWeight: 600 }}>
            {zh ? "创建 / 更新 AI 模型与后端池" : "Create / Update AI Model & Backend"}
          </div>
          <div className="row" style={{ gap: 10, flexWrap: "wrap" }}>
            <div className="field" style={{ minWidth: 160 }}>
              <label>{zh ? "模型 ID" : "Model Name"}</label>
              <input className="mono" required value={name} onChange={(e) => setName(e.target.value)} placeholder="qwen-72b" />
            </div>
            <div className="field" style={{ minWidth: 160 }}>
              <label>{zh ? "显示名称" : "Display Name"}</label>
              <input value={displayName} onChange={(e) => setDisplayName(e.target.value)} placeholder="Qwen 2.5 72B" />
            </div>
            <div className="field" style={{ minWidth: 140 }}>
              <label>{zh ? "计费模式" : "Billing Mode"}</label>
              <select value={billingMode} onChange={(e) => setBillingMode(e.target.value)}>
                <option value="token">token</option>
                <option value="dedicated">dedicated</option>
                <option value="free">free</option>
              </select>
            </div>
            <div className="field" style={{ minWidth: 150 }}>
              <label>{zh ? "路由策略" : "Routing Strategy"}</label>
              <select value={routingStrategy} onChange={(e) => setRoutingStrategy(e.target.value)}>
                <option value="weighted">weighted</option>
                <option value="priority">priority</option>
                <option value="least-latency">least-latency</option>
              </select>
            </div>
            <div className="field" style={{ minWidth: 140 }}>
              <label>{zh ? "独占工作空间" : "Owner Workspace"}</label>
              <input className="mono" value={ownerWorkspace} onChange={(e) => setOwnerWorkspace(e.target.value)} placeholder={zh ? "留空=全平台共享" : "empty = global"} />
            </div>
          </div>

          <div className="row" style={{ gap: 10, flexWrap: "wrap" }}>
            <div className="field" style={{ minWidth: 100 }}>
              <label>{zh ? "币种" : "Currency"}</label>
              <input className="mono" value={currency} onChange={(e) => setCurrency(e.target.value)} placeholder="CNY" />
            </div>
            <div className="field" style={{ minWidth: 140 }}>
              <label>{zh ? "输入单价 (/1M)" : "Input / 1M"}</label>
              <input className="mono" value={inputPrice} onChange={(e) => setInputPrice(e.target.value)} placeholder="2.00" />
            </div>
            <div className="field" style={{ minWidth: 140 }}>
              <label>{zh ? "缓存输入 (/1M)" : "Cached Input / 1M"}</label>
              <input className="mono" value={cachedPrice} onChange={(e) => setCachedPrice(e.target.value)} placeholder="0.50" />
            </div>
            <div className="field" style={{ minWidth: 140 }}>
              <label>{zh ? "输出单价 (/1M)" : "Output / 1M"}</label>
              <input className="mono" value={outputPrice} onChange={(e) => setOutputPrice(e.target.value)} placeholder="6.00" />
            </div>
            <div className="field" style={{ minWidth: 140 }}>
              <label>{zh ? "推理单价 (/1M)" : "Reasoning / 1M"}</label>
              <input className="mono" value={reasoningPrice} onChange={(e) => setReasoningPrice(e.target.value)} placeholder="8.00" />
            </div>
          </div>

          <div className="row" style={{ gap: 10, flexWrap: "wrap" }}>
            <div className="field" style={{ minWidth: 120 }}>
              <label>{zh ? "主后端 ID" : "Backend ID"}</label>
              <input className="mono" value={backendId} onChange={(e) => setBackendId(e.target.value)} />
            </div>
            <div className="field" style={{ minWidth: 130 }}>
              <label>{zh ? "Provider" : "Provider"}</label>
              <select value={backendProvider} onChange={(e) => setBackendProvider(e.target.value)}>
                <option value="inferservice">inferservice</option>
                <option value="cluster">cluster</option>
                <option value="openai">openai</option>
                <option value="anthropic">anthropic</option>
              </select>
            </div>
            <div className="field" style={{ minWidth: 260, flex: 1 }}>
              <label>{zh ? "后端 Base URL" : "Backend Base URL"}</label>
              <input className="mono" required value={backendUrl} onChange={(e) => setBackendUrl(e.target.value)} placeholder="https://qwen.infer.kubeport.internal" />
            </div>
            <div className="field" style={{ minWidth: 180 }}>
              <label>{zh ? "上游模型名映射" : "Upstream Model"}</label>
              <input className="mono" value={upstreamModel} onChange={(e) => setUpstreamModel(e.target.value)} placeholder="Qwen/Qwen2.5-72B-Instruct" />
            </div>
            <div className="field" style={{ minWidth: 160 }}>
              <label>{zh ? "上游凭证 (可选)" : "Upstream API Key"}</label>
              <input type="password" value={backendKey} onChange={(e) => setBackendKey(e.target.value)} placeholder={zh ? "留空保持现有密钥" : "keep existing if blank"} />
            </div>
            <div className="field" style={{ width: 90 }}>
              <label>{zh ? "权重" : "Weight"}</label>
              <input className="mono" value={backendWeight} onChange={(e) => setBackendWeight(e.target.value)} />
            </div>
            <div className="field" style={{ width: 90 }}>
              <label>{zh ? "优先级" : "Priority"}</label>
              <input className="mono" value={backendPriority} onChange={(e) => setBackendPriority(e.target.value)} />
            </div>
          </div>

          <div className="row" style={{ gap: 8, justifyContent: "flex-end" }}>
            <button type="submit" className="btn primary" disabled={saveMut.pending}>
              {saveMut.pending ? (zh ? "保存中..." : "Saving...") : zh ? "保存模型" : "Save Model"}
            </button>
          </div>
        </form>
      ) : null}

      {modelsReq.pending && !modelsReq.data ? (
        <div className="card" style={{ padding: 20 }}>
          <div className="skeleton" style={{ width: "60%" }} />
        </div>
      ) : models.length === 0 ? (
        <Empty
          title={zh ? "暂无已配置模型" : "No AI models configured"}
          body={
            isAdmin
              ? zh
                ? "点击右上角「+ 配置模型路由」注册首个 InferService 或上游 LLM 后端。"
                : "Click Add / Update Model to expose an InferService or external LLM upstream."
              : zh
                ? "请联系平台管理员配置可访问的 AI 模型。"
                : "Ask a platform administrator to publish AI models."
          }
        />
      ) : (
        <div className="card table-wrap">
          <table>
            <thead>
              <tr>
                <th>{zh ? "模型" : "Model"}</th>
                <th>{zh ? "计费 / 路由" : "Billing / Routing"}</th>
                <th>{zh ? "费率 (/ 1M Token)" : "Rates (/ 1M Tokens)"}</th>
                <th>{zh ? "后端节点" : "Backends"}</th>
                <th>{zh ? "状态" : "Status"}</th>
                {isAdmin ? <th>{zh ? "操作" : "Actions"}</th> : null}
              </tr>
            </thead>
            <tbody>
              {models.map((m) => (
                <tr key={m.name}>
                  <td>
                    <div className="mono" style={{ fontWeight: 600 }}>{m.name}</div>
                    {m.displayName ? <div className="muted" style={{ fontSize: 12 }}>{m.displayName}</div> : null}
                    {m.ownerWorkspace ? <Pill label={`ws:${m.ownerWorkspace}`} /> : null}
                  </td>
                  <td>
                    <div className="row" style={{ gap: 6, flexWrap: "wrap" }}>
                      <Pill label={billingModeLabel(zh, m.billingMode)} tone={m.billingMode === "token" ? "ready" : "degraded"} />
                      <Pill label={m.routingStrategy} />
                    </div>
                  </td>
                  <td className="mono" style={{ fontSize: 12 }}>
                    {m.billingMode !== "token" ? (
                      <span className="muted">0</span>
                    ) : (
                      <div>
                        <div>In: {m.inputPricePer1M || "0"} {m.currency}</div>
                        {m.cachedInputPricePer1M ? <div>Cache: {m.cachedInputPricePer1M} {m.currency}</div> : null}
                        <div>Out: {m.outputPricePer1M || "0"} {m.currency}</div>
                        {m.reasoningPricePer1M ? <div>Reason: {m.reasoningPricePer1M} {m.currency}</div> : null}
                      </div>
                    )}
                  </td>
                  <td style={{ fontSize: 12 }}>
                    {(m.backends ?? []).map((b) => (
                      <div key={b.id} className="mono">
                        {b.id} ({b.provider || "http"}) · w={b.weight ?? 100} p={b.priority ?? 0}
                        {b.upstreamModel ? ` → ${b.upstreamModel}` : ""}
                      </div>
                    ))}
                  </td>
                  <td>
                    <StatusBadge phase={m.enabled ? "Ready" : "Disabled"} />
                  </td>
                  {isAdmin ? (
                    <td>
                      <div className="row" style={{ gap: 6 }}>
                        <button type="button" className="btn" onClick={() => loadForEdit(m)}>
                          {zh ? "编辑" : "Edit"}
                        </button>
                        <button
                          type="button"
                          className="btn"
                          disabled={deleteMut.pending}
                          onClick={() => deleteMut.run("delete model", m.name)}
                        >
                          {zh ? "删除" : "Delete"}
                        </button>
                      </div>
                    </td>
                  ) : null}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}

function AIKeysPanel({ workspace, zh }: { workspace: string; zh: boolean }) {
  const keysReq = useAsync(
    () => (workspace ? listWorkspaceAIKeys(workspace) : Promise.resolve({ items: [], total: 0 })),
    [workspace],
  );
  const [name, setName] = useState("");
  const [walletOwner, setWalletOwner] = useState("");
  const [allowedModels, setAllowedModels] = useState("");
  const [rpmLimit, setRpmLimit] = useState("60");
  const [tpmLimit, setTpmLimit] = useState("100000");
  const [monthlyBudget, setMonthlyBudget] = useState("");
  const [createdKey, setCreatedKey] = useState<CreatedAIAPIKey | null>(null);

  const createMut = useMutation(
    async () =>
      createWorkspaceAIKey(workspace, {
        name: name.trim() || undefined,
        walletOwner: walletOwner.trim() || undefined,
        allowedModels: allowedModels
          .split(",")
          .map((s) => s.trim())
          .filter(Boolean),
        rpmLimit: Number(rpmLimit) || undefined,
        tpmLimit: Number(tpmLimit) || undefined,
        monthlyBudget: monthlyBudget.trim() || undefined,
      }),
    (created) => {
      setCreatedKey(created);
      setName("");
      notify(zh ? `已签发密钥 ${created.prefix}...` : `Issued AI key ${created.prefix}...`, "success");
      keysReq.reload();
    },
  );

  const revokeMut = useMutation(
    async (k: AIAPIKeyRecord) => revokeWorkspaceAIKey(workspace, k.keyId),
    (res) => {
      notify(zh ? `已吊销 ${res.keyId}` : `Revoked ${res.keyId}`, "info");
      keysReq.reload();
    },
  );

  if (!workspace) {
    return (
      <Notice
        kind="warning"
        message={zh ? "请先在左侧边栏选择一个工作空间。" : "Select a workspace in the sidebar first."}
      />
    );
  }

  const origin = typeof window !== "undefined" ? window.location.origin : "https://cloud.kubeport.local";
  const curlSnippet = createdKey
    ? `curl ${origin}/ai/v1/chat/completions \\\n  -H "Authorization: Bearer ${createdKey.token}" \\\n  -H "Content-Type: application/json" \\\n  -d '{"model":"${createdKey.allowedModels?.[0] || "qwen-72b"}","messages":[{"role":"user","content":"Hello"}]}'`
    : "";

  const keys = keysReq.data?.items ?? [];

  return (
    <div className="stack">
      {keysReq.error ? <Notice kind="error" message={errorLine(keysReq.error)} /> : null}
      {createMut.error ? <Notice kind="error" message={errorLine(createMut.error)} /> : null}
      {revokeMut.error ? <Notice kind="error" message={errorLine(revokeMut.error)} /> : null}

      <form
        className="card stack"
        style={{ padding: "14px 16px" }}
        onSubmit={(ev) => {
          ev.preventDefault();
          createMut.run("create ai key", undefined);
        }}
      >
        <div style={{ fontWeight: 600 }}>
          {zh ? `签发工作空间 AI Key (${workspace})` : `Issue Workspace AI Key (${workspace})`}
        </div>
        <div className="row" style={{ gap: 10, flexWrap: "wrap", alignItems: "flex-end" }}>
          <div className="field" style={{ minWidth: 150 }}>
            <label>{zh ? "密钥名称" : "Key Name"}</label>
            <input value={name} onChange={(e) => setName(e.target.value)} placeholder="prod-app" />
          </div>
          <div className="field" style={{ minWidth: 150 }}>
            <label>{zh ? "子钱包用户 (可选)" : "Sub-Wallet Owner"}</label>
            <input className="mono" value={walletOwner} onChange={(e) => setWalletOwner(e.target.value)} placeholder={zh ? "留空扣空间主钱包" : "empty = workspace wallet"} />
          </div>
          <div className="field" style={{ minWidth: 180 }}>
            <label>{zh ? "允许模型 (逗号分隔)" : "Allowed Models (CSV)"}</label>
            <input className="mono" value={allowedModels} onChange={(e) => setAllowedModels(e.target.value)} placeholder="qwen-72b,deepseek-r1" />
          </div>
          <div className="field" style={{ width: 95 }}>
            <label>RPM</label>
            <input className="mono" value={rpmLimit} onChange={(e) => setRpmLimit(e.target.value)} />
          </div>
          <div className="field" style={{ width: 110 }}>
            <label>TPM</label>
            <input className="mono" value={tpmLimit} onChange={(e) => setTpmLimit(e.target.value)} />
          </div>
          <div className="field" style={{ width: 120 }}>
            <label>{zh ? "月预算限额" : "Monthly Budget"}</label>
            <input className="mono" value={monthlyBudget} onChange={(e) => setMonthlyBudget(e.target.value)} placeholder="200.00" />
          </div>
          <button type="submit" className="btn primary" disabled={createMut.pending}>
            {createMut.pending ? (zh ? "签发中..." : "Issuing...") : zh ? "签发 Key" : "Issue Key"}
          </button>
        </div>
      </form>

      {createdKey ? (
        <div className="card stack" style={{ padding: "14px 16px" }}>
          <Notice
            kind="info"
            message={zh ? "新签发的 AI API Key 仅在此显示一次，请立即保存：" : "Save this AI API key now — it will not be shown again:"}
          />
          <div className="row" style={{ gap: 8, alignItems: "center" }}>
            <code className="mono" style={{ padding: "6px 10px", background: "var(--surface-2, #f5f7fa)", borderRadius: 4, flex: 1 }}>
              {createdKey.token}
            </code>
            <button type="button" className="btn" onClick={() => copyText(createdKey.token)}>
              {zh ? "复制 Key" : "Copy Key"}
            </button>
          </div>
          <pre className="mono" style={{ margin: 0, padding: "10px 12px", borderRadius: 6, background: "var(--surface-2, #f5f7fa)", overflowX: "auto", fontSize: 12 }}>
            {curlSnippet}
          </pre>
          <div>
            <button type="button" className="btn" onClick={() => copyText(curlSnippet)}>
              {zh ? "复制 OpenAI curl 示例" : "Copy OpenAI curl Snippet"}
            </button>
          </div>
        </div>
      ) : null}

      {keys.length === 0 ? (
        <Empty
          title={zh ? "暂无 AI API Keys" : "No AI API keys yet"}
          body={zh ? "签发 `kp_ai_...` 凭证即可直接对接任意 OpenAI SDK。" : "Issue a kp_ai_... key to call /ai/v1 with any OpenAI SDK."}
        />
      ) : (
        <div className="card table-wrap">
          <table>
            <thead>
              <tr>
                <th>{zh ? "名称 / 前缀" : "Name / Prefix"}</th>
                <th>{zh ? "扣费钱包" : "Wallet Binding"}</th>
                <th>{zh ? "模型限制" : "Models"}</th>
                <th>{zh ? "限流 / 月预算" : "Limits / Budget"}</th>
                <th>{zh ? "状态" : "Status"}</th>
                <th>{zh ? "操作" : "Actions"}</th>
              </tr>
            </thead>
            <tbody>
              {keys.map((k) => (
                <tr key={k.keyId}>
                  <td>
                    <div style={{ fontWeight: 600 }}>{k.name || k.keyId}</div>
                    <div className="mono muted" style={{ fontSize: 12 }}>{k.prefix}…</div>
                  </td>
                  <td className="mono" style={{ fontSize: 12 }}>
                    {k.walletOwner ? `owner:${k.walletOwner}` : zh ? "空间主钱包" : "workspace wallet"}
                  </td>
                  <td className="mono" style={{ fontSize: 12 }}>
                    {k.allowedModels?.length ? k.allowedModels.join(", ") : zh ? "全部已配置模型" : "all models"}
                  </td>
                  <td className="mono" style={{ fontSize: 12 }}>
                    RPM: {k.rpmLimit || "∞"} · TPM: {k.tpmLimit || "∞"}
                    {k.monthlyBudget ? ` · Cap: ${k.monthlyBudget}` : ""}
                  </td>
                  <td>
                    <StatusBadge phase={k.revoked ? "Disabled" : "Active"} />
                  </td>
                  <td>
                    {!k.revoked ? (
                      <button
                        type="button"
                        className="btn"
                        disabled={revokeMut.pending}
                        onClick={() => revokeMut.run("revoke key", k)}
                      >
                        {zh ? "吊销" : "Revoke"}
                      </button>
                    ) : (
                      <span className="muted" style={{ fontSize: 12 }}>{timeAgo(k.updatedAt)}</span>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}

function AIUsagePanel({
  isAdmin,
  workspace,
  scopedWorkspace,
  zh,
}: {
  isAdmin: boolean;
  workspace: string;
  scopedWorkspace: string;
  zh: boolean;
}) {
  const usageReq = useAsync(
    () => {
      if (scopedWorkspace) {
        return getWorkspaceAIUsage(scopedWorkspace, { limit: 100 });
      }
      if (isAdmin) {
        return listGlobalAIUsage({ limit: 100 });
      }
      if (workspace) {
        return getWorkspaceAIUsage(workspace, { limit: 100 });
      }
      return Promise.resolve(undefined);
    },
    [scopedWorkspace, workspace, isAdmin],
  );

  const settleMut = useMutation(
    async () => settleAIBilling(true),
    (res) => {
      notify(
        zh ? `已完成 ${res.total} 笔 Token 钱包批结算` : `Settled ${res.total} wallet batch(es)`,
        "success",
      );
      usageReq.reload();
    },
  );

  const data = usageReq.data;
  const summary = data?.summary;
  const items = data?.items ?? [];
  const settlements = data?.settlements ?? [];

  return (
    <div className="stack">
      <div className="row" style={{ justifyContent: "space-between", alignItems: "center" }}>
        <div className="muted" style={{ fontSize: 13 }}>
          {scopedWorkspace
            ? zh
              ? `工作空间 ${scopedWorkspace} 的实时 Token 消耗明细（6 位小数精度）`
              : `Real-time 6dp token usage for workspace ${scopedWorkspace}`
            : isAdmin
              ? zh
                ? "全平台汇总 Token 消耗明细"
                : "Platform-wide token usage"
              : `${zh ? "工作空间" : "Workspace"}: ${workspace || "—"}`}
        </div>
        <div className="row" style={{ gap: 8 }}>
          <button type="button" className="btn" onClick={usageReq.reload}>
            {zh ? "刷新" : "Refresh"}
          </button>
          {isAdmin ? (
            <button
              type="button"
              className="btn primary"
              disabled={settleMut.pending}
              onClick={() => settleMut.run("settle ai billing", undefined)}
            >
              {settleMut.pending ? (zh ? "结算中..." : "Settling...") : zh ? "立即结算到钱包" : "Settle Now"}
            </button>
          ) : null}
        </div>
      </div>

      {usageReq.error ? <Notice kind="error" message={errorLine(usageReq.error)} /> : null}
      {settleMut.error ? <Notice kind="error" message={errorLine(settleMut.error)} /> : null}

      {summary ? (
        <div className="grid-4">
          <Metric label={zh ? "总请求数" : "Requests"} value={String(summary.totalRequests)} accent="blue" />
          <Metric
            label={zh ? "输入 / 缓存 Token" : "Prompt / Cached"}
            value={`${summary.promptTokens.toLocaleString()} / ${summary.cachedInputTokens.toLocaleString()}`}
          />
          <Metric
            label={zh ? "输出 / 推理 Token" : "Completion / Reasoning"}
            value={`${summary.completionTokens.toLocaleString()} / ${summary.reasoningTokens.toLocaleString()}`}
          />
          <Metric
            label={zh ? "累计应付费用" : "Total Cost"}
            value={`${summary.totalCost} ${summary.currency}`}
            accent="teal"
          />
        </div>
      ) : null}

      {items.length === 0 ? (
        <Empty
          title={zh ? "暂无 Token 调用流水" : "No token usage records"}
          body={zh ? "通过 /ai/v1 发起对话或补全请求后，这里会展示精确 Token 消耗与 TTFT。" : "Call /ai/v1 with an AI API key to inspect token usage and latency."}
        />
      ) : (
        <div className="card table-wrap">
          <table>
            <thead>
              <tr>
                <th>{zh ? "时间 / 请求" : "Time / Request"}</th>
                <th>{zh ? "空间 / 模型" : "Workspace / Model"}</th>
                <th>{zh ? "Prompt / Cache" : "Prompt / Cache"}</th>
                <th>{zh ? "Completion / Reason" : "Completion / Reason"}</th>
                <th>{zh ? "费用 (6dp)" : "Cost (6dp)"}</th>
                <th>{zh ? "延迟 / 状态" : "Latency / Status"}</th>
              </tr>
            </thead>
            <tbody>
              {items.map((r) => (
                <tr key={r.requestId}>
                  <td className="mono" style={{ fontSize: 12 }}>
                    <div>{timeAgo(r.createdAt)}</div>
                    <div className="muted">{r.requestId}</div>
                  </td>
                  <td style={{ fontSize: 12 }}>
                    <div className="mono" style={{ fontWeight: 600 }}>{r.model}</div>
                    <div className="muted mono">{r.workspace}{r.walletOwner ? `/${r.walletOwner}` : ""}</div>
                  </td>
                  <td className="mono" style={{ fontSize: 12 }}>
                    {r.promptTokens} / {r.cachedInputTokens}
                  </td>
                  <td className="mono" style={{ fontSize: 12 }}>
                    {r.completionTokens} / {r.reasoningTokens}
                    {r.estimated ? <Pill label="est" /> : null}
                  </td>
                  <td className="mono" style={{ fontWeight: 600 }}>
                    {r.costAmount} {r.currency}
                    {r.settlementBatchId ? <div className="muted" style={{ fontSize: 11 }}>{r.settlementBatchId}</div> : null}
                  </td>
                  <td className="mono" style={{ fontSize: 12 }}>
                    {r.latencyMs}ms{r.ttftMs ? ` (TTFT ${r.ttftMs}ms)` : ""} · HTTP {r.statusCode}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {settlements.length > 0 ? (
        <div className="card table-wrap">
          <div style={{ padding: "10px 14px", fontWeight: 600 }}>
            {zh ? "钱包批结算流水" : "Wallet Settlement Batches"}
          </div>
          <table>
            <thead>
              <tr>
                <th>{zh ? "批次 ID" : "Batch ID"}</th>
                <th>{zh ? "空间 / 钱包" : "Workspace / Owner"}</th>
                <th>{zh ? "请求数 / Total Tokens" : "Requests / Tokens"}</th>
                <th>{zh ? "扣费金额" : "Amount"}</th>
                <th>{zh ? "时间" : "Settled"}</th>
              </tr>
            </thead>
            <tbody>
              {settlements.map((s) => (
                <tr key={s.batchId}>
                  <td className="mono" style={{ fontSize: 12 }}>{s.batchId}</td>
                  <td className="mono" style={{ fontSize: 12 }}>{s.workspace}{s.walletOwner ? `/${s.walletOwner}` : ""}</td>
                  <td className="mono" style={{ fontSize: 12 }}>{s.requestCount} · {s.totalTokens.toLocaleString()}</td>
                  <td className="mono" style={{ fontWeight: 600 }}>{s.amount} {s.currency}</td>
                  <td className="mono muted" style={{ fontSize: 12 }}>{timeAgo(s.settledAt)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : null}
    </div>
  );
}
