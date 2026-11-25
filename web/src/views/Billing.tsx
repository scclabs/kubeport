/**
 * 钱包与资源组 (`billing`): prepaid balances and paid dedicated capacity.
 *
 * Two authorities, mirrored from the server:
 *   - a platform administrator funds a wallet (`充值`, `调整余额`), and
 *   - a workspace owner/administrator spends the workspace wallet on a
 *     `ResourcePoolOrder`; a member may spend their own wallet.
 *
 * The purchase form sends only flavor, node count, duration and payer. It never
 * sends a nodeSelector or a taint: node selection is the controller's job, and
 * the order CRD has no field for it.
 */

import { useEffect, useMemo, useState } from "react";
import {
  cancelPoolOrder,
  createPoolOrder,
  describe,
  listFull,
  listPoolOrders,
  listWalletTransactions,
  listWallets,
  mutateWallet,
  newIdempotencyKey,
  quotePoolOrder,
  type Money,
  type PoolOrderQuoteResponse,
  type PoolOrderRequest,
  type ResourcePoolOrder,
  type WalletTransaction,
  type WorkspaceWallet,
} from "../api";

import { getPath } from "../resources/definitions";
import { Empty, Notice, PageHeader, Pill, StatusBadge, timeAgo, type Tone } from "../ui";
import { errorLine, useMutation } from "../useMutation";
import { useAsync } from "../useAsync";
import { useI18n } from "../i18n";
import { notify } from "../toast";
import type { ViewProps } from "../viewprops";

type Payer = "workspace" | "member";

interface FlavorOption {
  name: string;
  displayName: string;
  gpu: number;
  gpuType: string;
  metric: string;
  unitPrice: string;
  currency: string;
}

function flavorOptions(items: Array<Record<string, unknown>>): FlavorOption[] {
  const out: FlavorOption[] = [];
  for (const obj of items) {
    if (getPath(obj, "spec.isResourceSpec") !== true) {
      continue;
    }
    const ref = (getPath(obj, "spec.referencePrice") ?? {}) as Record<string, unknown>;
    const unitPrice = String(ref.unitPrice ?? "").trim();
    if (!unitPrice) {
      // An unpriced flavor cannot be bought; showing it would only produce a
      // price error after the buyer had committed to it.
      continue;
    }
    const gpuRaw = getPath(obj, "spec.gpu");
    out.push({
      name: String(getPath(obj, "metadata.name") ?? ""),
      displayName: String(getPath(obj, "spec.displayName") ?? getPath(obj, "metadata.name") ?? ""),
      gpu: typeof gpuRaw === "number" ? gpuRaw : Number(gpuRaw ?? 0) || 0,
      gpuType: String(getPath(obj, "spec.gpuType") ?? ""),
      metric: String(ref.metric ?? ""),
      unitPrice,
      currency: String(ref.currency ?? "CNY"),
    });
  }
  return out.sort((a, b) => a.name.localeCompare(b.name));
}

function walletPhaseTone(phase?: string): Tone {
  switch (phase) {
    case "Active":
      return "ready";
    case "LowBalance":
      return "degraded";
    case "Empty":
      return "failed";
    case "Suspended":
      return "failed";
    default:
      return "";
  }
}

/**
 * BillingView is the page shell: a title, the workspace badge, and the tab.
 * Kept separate from BillingTab so the shell's route table can mount it the
 * same way it mounts every other view.
 */
export function BillingView(props: ViewProps) {
  const { workspace } = props;
  const { t } = useI18n();
  return (
    <div className="pane-scroll">
      <PageHeader
        title={t("nav.billing")}
        badges={
          <Pill
            label={workspace ? `${t("shell.workspaceFull")}: ${workspace}` : t("cluster.allWsTag")}
          />
        }
      />
      <BillingTab {...props} />
    </div>
  );
}

export function BillingTab({ fleet, workspace }: ViewProps) {
  const { locale } = useI18n();
  const zh = locale === "zh";
  const isPlatformAdmin = fleet.capabilities.canFundWallets;

  const wallets = useAsync(() => listWallets(workspace), [workspace]);
  const ledger = useAsync(() => listWalletTransactions(workspace), [workspace]);
  const orders = useAsync(() => listPoolOrders(workspace), [workspace]);
  const flavors = useAsync(() => listFull("instancetypes"), [workspace]);

  const [purchaseOpen, setPurchaseOpen] = useState(false);
  const [fundTarget, setFundTarget] = useState<WorkspaceWallet | null>(null);

  const reload = () => {
    wallets.reload();
    ledger.reload();
    orders.reload();
  };

  if (!workspace) {
    return (
      <Empty
        title={zh ? "先选择一个空间" : "Choose a workspace"}
        body={zh ? "钱包和资源组按空间结算。" : "Wallets and resource groups settle per workspace."}
      />
    );
  }

  const walletItems = wallets.data?.items ?? [];
  const workspaceWallet = walletItems.find((w) => !w.spec.owner);
  const myWallet = walletItems.find((w) => w.spec.owner && w.spec.owner !== "" && !isPlatformAdmin);
  const orderItems = orders.data?.items ?? [];
  const options = flavorOptions((flavors.data ?? []) as Array<Record<string, unknown>>);

  return (
    <div className="ve-page-body stack">
      {wallets.error ? <Notice kind="error" message={wallets.error.message} hint={wallets.error.hint} /> : null}
      {orders.error ? <Notice kind="error" message={orders.error.message} hint={orders.error.hint} /> : null}

      <div className="ve-toolbar">
        <div className="row">
          <button type="button" className="btn primary" onClick={() => setPurchaseOpen(true)}>
            {zh ? "+ 购买资源组" : "+ Buy resource group"}
          </button>
          <button type="button" className="btn" onClick={reload}>
            {zh ? "刷新" : "Refresh"}
          </button>
        </div>
      </div>

      <div className="grid metrics">
        {walletItems.length === 0 ? (
          <div className="metric">
            <div className="eyebrow">{zh ? "余额" : "Balance"}</div>
            <div className="metric-value">{workspaceWallet?.status?.balance ?? workspaceWallet?.spec.balance ?? "0.00"}</div>
            <div className="metric-foot">
              {zh ? "尚未充值，请联系平台管理员。" : "Not funded yet; ask a platform administrator."}
            </div>
          </div>
        ) : (
          walletItems.map((w) => (
            <WalletCard
              key={w.metadata.name}
              wallet={w}
              canFund={isPlatformAdmin}
              onFund={() => setFundTarget(w)}
              zh={zh}
            />
          ))
        )}
      </div>

      {myWallet && myWallet.spec.suspended ? (
        <Notice
          kind="warning"
          message={zh ? "你的钱包已被暂停消费。" : "Your wallet is suspended from spending."}
          hint={zh ? "暂停期间不能下单，已有资源组不受影响。" : "Purchases are blocked; existing reservations are unaffected."}
        />
      ) : null}

      <section>
        <div className="eyebrow">{zh ? "资源组订单" : "Resource group orders"}</div>
        <div className="ve-table-box">
          <table className="mac-table">
            <thead>
              <tr>
                <th>{zh ? "订单" : "Order"}</th>
                <th>{zh ? "规格" : "Flavor"}</th>
                <th>{zh ? "节点" : "Nodes"}</th>
                <th>{zh ? "时长" : "Duration"}</th>
                <th>{zh ? "金额" : "Amount"}</th>
                <th>{zh ? "状态" : "Phase"}</th>
                <th>{zh ? "到期" : "Expires"}</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {orders.pending && orderItems.length === 0 ? (
                <tr>
                  <td colSpan={8} className="ve-empty-cell">
                    <div className="skeleton" />
                  </td>
                </tr>
              ) : orderItems.length === 0 ? (
                <tr>
                  <td colSpan={8} className="ve-empty-cell">
                    <div className="ve-empty-row">{zh ? "还没有资源组订单。" : "No resource group orders yet."}</div>
                  </td>
                </tr>
              ) : (
                orderItems.map((o) => <OrderRow key={o.metadata.name} order={o} zh={zh} onChanged={reload} workspace={workspace} />)
              )}
            </tbody>
          </table>
        </div>
      </section>

      <section>
        <div className="eyebrow">{zh ? "收支流水" : "Ledger"}</div>
        <div className="ve-table-box">
          <table className="mac-table">
            <thead>
              <tr>
                <th>{zh ? "时间" : "Time"}</th>
                <th>{zh ? "类型" : "Type"}</th>
                <th>{zh ? "金额" : "Amount"}</th>
                <th>{zh ? "余额" : "Balance"}</th>
                <th>{zh ? "说明" : "Reason"}</th>
                <th>{zh ? "操作人" : "Operator"}</th>
              </tr>
            </thead>
            <tbody>
              {(ledger.data?.items ?? []).length === 0 ? (
                <tr>
                  <td colSpan={6} className="ve-empty-cell">
                    <div className="ve-empty-row">{zh ? "暂无流水。" : "No entries yet."}</div>
                  </td>
                </tr>
              ) : (
                (ledger.data?.items ?? []).map((txn) => (
                  <tr key={txn.metadata.name}>
                    <td className="mono muted">{txn.metadata.creationTimestamp ? timeAgo(txn.metadata.creationTimestamp) : "—"}</td>
                    <td>
                      <Pill label={txn.spec.type} tone={txn.spec.type === "debit" ? "degraded" : "ready"} />
                    </td>
                    <td className="mono">
                      {txn.spec.amount} {txn.spec.currency ?? ""}
                    </td>
                    <td className="mono muted">{txn.spec.balanceAfter ?? "—"}</td>
                    <td>{txn.spec.reason ?? "—"}</td>
                    <td className="mono muted">{txn.spec.operator ?? "system"}</td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </section>

      {purchaseOpen ? (
        <PurchaseDrawer
          workspace={workspace}
          options={options}
          workspaceWallet={workspaceWallet}
          isPlatformAdmin={isPlatformAdmin}
          onClose={() => setPurchaseOpen(false)}
          onDone={() => {
            setPurchaseOpen(false);
            reload();
          }}
        />
      ) : null}

      {fundTarget ? (
        <FundDrawer
          workspace={workspace}
          wallet={fundTarget}
          onClose={() => setFundTarget(null)}
          onDone={() => {
            setFundTarget(null);
            reload();
          }}
        />
      ) : null}
    </div>
  );
}

function WalletCard({
  wallet,
  canFund,
  onFund,
  zh,
}: {
  wallet: WorkspaceWallet;
  canFund: boolean;
  onFund: () => void;
  zh: boolean;
}) {
  const balance = wallet.status?.balance ?? wallet.spec.balance ?? "0.00";
  const currency = wallet.spec.currency ?? "CNY";
  const owner = wallet.spec.owner ?? "";
  const limit = wallet.spec.purchaseLimit;
  return (
    <div className="metric">
      <div className="eyebrow">
        {owner ? (zh ? `成员钱包 · ${owner}` : `Member wallet · ${owner}`) : zh ? "空间钱包" : "Workspace wallet"}
      </div>
      <div className="metric-value">
        {balance} <span className="muted">{currency}</span>
      </div>
      <div className="metric-foot row">
        <Pill label={wallet.status?.phase ?? "—"} tone={walletPhaseTone(wallet.status?.phase)} />
        {wallet.spec.suspended ? <Pill label={zh ? "已暂停" : "suspended"} tone="failed" /> : null}
        {limit ? <span className="mono muted">{zh ? `单笔上限 ${limit}` : `limit ${limit}`}</span> : null}
        {canFund ? (
          <button type="button" className="ve-link-action" onClick={onFund}>
            {zh ? "充值 / 调整" : "Fund / adjust"}
          </button>
        ) : null}
      </div>
    </div>
  );
}

function OrderRow({
  order,
  zh,
  workspace,
  onChanged,
}: {
  order: ResourcePoolOrder;
  zh: boolean;
  workspace: string;
  onChanged: () => void;
}) {
  const phase = order.status?.phase ?? "Pending";
  const terminal = ["Cancelled", "Expired", "Failed"].includes(phase);
  const cancel = useMutation(
    () => cancelPoolOrder(workspace, order.metadata.name),
    () => {
      notify(zh ? "已请求取消" : "Cancellation requested");
      onChanged();
    },
  );
  return (
    <tr>
      <td>
        <div className="mono">{order.spec.displayName || order.metadata.name}</div>
        <div className="muted mono">{order.metadata.name}</div>
      </td>
      <td>{order.spec.instanceType}</td>
      <td className="mono">{order.spec.nodeCount}</td>
      <td className="mono">
        {order.spec.durationDays} {zh ? "天" : "d"}
      </td>
      <td className="mono">
        {order.spec.quote?.totalPrice ?? order.status?.chargedAmount ?? "—"} {order.spec.quote?.currency ?? ""}
      </td>
      <td>
        <StatusBadge phase={phase} />
        {order.spec.cancelRequested && !terminal ? (
          <div className="muted mono">{zh ? "取消中…" : "cancelling…"}</div>
        ) : null}
      </td>
      <td className="mono muted">{order.status?.expiresAt ? timeAgo(order.status.expiresAt) : "—"}</td>
      <td className="ve-col-actions">
        {!terminal && !order.spec.cancelRequested ? (
          <button
            type="button"
            className="ve-link-action danger"
            disabled={cancel.pending}
            onClick={() => cancel.run(zh ? "取消订单" : "Cancel order", undefined)}
          >
            {zh ? "取消" : "Cancel"}
          </button>
        ) : null}
        {cancel.error ? <div className="field-hint">{errorLine(cancel.error)}</div> : null}
      </td>
    </tr>
  );
}

function PurchaseDrawer({
  workspace,
  options,
  workspaceWallet,
  isPlatformAdmin,
  onClose,
  onDone,
}: {
  workspace: string;
  options: FlavorOption[];
  workspaceWallet?: WorkspaceWallet;
  isPlatformAdmin: boolean;
  onClose: () => void;
  onDone: () => void;
}) {
  const { locale } = useI18n();
  const zh = locale === "zh";
  const [instanceType, setInstanceType] = useState(options[0]?.name ?? "");
  const [nodeCount, setNodeCount] = useState(1);
  const [durationDays, setDurationDays] = useState(7);
  const [payer, setPayer] = useState<Payer>("workspace");
  const [quote, setQuote] = useState<PoolOrderQuoteResponse | null>(null);
  const [quoteError, setQuoteError] = useState<string | null>(null);
  const [quoting, setQuoting] = useState(false);

  const request: PoolOrderRequest = useMemo(
    () => ({ instanceType, nodeCount, durationDays, payer }),
    [instanceType, nodeCount, durationDays, payer],
  );

  useEffect(() => {
    if (!instanceType) {
      return;
    }
    let alive = true;
    setQuoting(true);
    setQuoteError(null);
    quotePoolOrder(workspace, request)
      .then((q) => {
        if (alive) {
          setQuote(q);
        }
      })
      .catch((err: unknown) => {
        if (alive) {
          const d = describe(err);
          setQuote(null);
          setQuoteError(d.hint ? `${d.message} — ${d.hint}` : d.message);
        }
      })
      .finally(() => {
        if (alive) {
          setQuoting(false);
        }
      });
    return () => {
      alive = false;
    };
    // Only the commercial fields change a price.
  }, [workspace, request]);

  const buy = useMutation(
    (req: PoolOrderRequest) => createPoolOrder(workspace, req, newIdempotencyKey()),
    () => {
      notify(zh ? "订单已提交，资源组正在创建" : "Order placed; the resource group is being created");
      onDone();
    },
  );

  const workspaceBalance = workspaceWallet?.status?.balance ?? workspaceWallet?.spec.balance ?? "0.00";

  return (
    <div className="drawer-scrim" role="presentation" onClick={onClose}>
      <div className="drawer" role="dialog" aria-modal="true" onClick={(ev) => ev.stopPropagation()}>
        <div className="drawer-head">
          <div>
            <div className="eyebrow">{zh ? "购买" : "Purchase"}</div>
            <h2>{zh ? "新建资源组" : "New resource group"}</h2>
          </div>
          <button type="button" className="icon-btn ghost" onClick={onClose} aria-label={zh ? "关闭" : "Close"}>
            ×
          </button>
        </div>

        <div className="drawer-body stack">
          {options.length === 0 ? (
            <Notice
              kind="warning"
              message={zh ? "当前集群没有可购买的整机规格。" : "No purchasable whole-node flavor on this cluster."}
              hint={
                zh
                  ? "平台管理员需要为整机规格设置 spec.referencePrice。"
                  : "A platform administrator must set spec.referencePrice on a whole-node flavor."
              }
            />
          ) : null}

          <label className="field">
            <span>{zh ? "规格" : "Flavor"}</span>
            <select value={instanceType} onChange={(ev) => setInstanceType(ev.target.value)}>
              {options.map((o) => (
                <option key={o.name} value={o.name}>
                  {o.displayName} ({o.name})
                </option>
              ))}
            </select>
          </label>

          <div className="form-grid">
            <label className="field">
              <span>{zh ? "节点数 (1-64)" : "Nodes (1-64)"}</span>
              <input
                type="number"
                min={1}
                max={64}
                value={nodeCount}
                onChange={(ev) => setNodeCount(Math.max(1, Math.min(64, Number(ev.target.value) || 1)))}
              />
            </label>
            <label className="field">
              <span>{zh ? "时长天数 (1-365)" : "Days (1-365)"}</span>
              <input
                type="number"
                min={1}
                max={365}
                value={durationDays}
                onChange={(ev) => setDurationDays(Math.max(1, Math.min(365, Number(ev.target.value) || 1)))}
              />
            </label>
          </div>

          <label className="field">
            <span>{zh ? "付款方" : "Payer"}</span>
            <select value={payer} onChange={(ev) => setPayer(ev.target.value as Payer)}>
              <option value="workspace">{zh ? "空间钱包（需要空间管理员）" : "Workspace wallet (owner/admin)"}</option>
              <option value="member">{zh ? "我的钱包" : "My wallet"}</option>
            </select>
          </label>

          <div className="metric">
            <div className="eyebrow">{zh ? "报价" : "Quote"}</div>
            <div className="metric-value">
              {quote ? quote.quote.totalPrice : quoting ? "…" : "—"}{" "}
              <span className="muted">{quote?.quote.currency ?? ""}</span>
            </div>
            <div className="metric-foot">
              {quote ? (
                <span className="mono muted">
                  {quote.quote.unitPrice} / {quote.quote.metric} × {quote.quote.unitsPerNode} ×{" "}
                  {quote.quote.hoursPerDay}h × {quote.quote.durationDays}d × {quote.quote.nodeCount}
                </span>
              ) : null}
            </div>
            {quote ? (
              <div className="metric-foot row">
                <span className="mono muted">
                  {zh ? "空间钱包余额" : "Workspace balance"} {workspaceBalance} {quote.currency}
                </span>
                {quote.sufficient ? (
                  <Pill label={zh ? "余额充足" : "funded"} tone="ready" />
                ) : (
                  <Pill label={zh ? "余额不足" : "insufficient"} tone="failed" />
                )}
                {quote.suspended ? <Pill label={zh ? "钱包已暂停" : "suspended"} tone="failed" /> : null}
              </div>
            ) : null}
            {quoteError ? <div className="field-hint">{quoteError}</div> : null}
          </div>

          {!isPlatformAdmin && payer === "workspace" ? (
            <Notice
              kind="info"
              message={zh ? "使用空间钱包需要空间所有者或管理员权限。" : "Charging the workspace wallet needs owner or admin."}
              hint={zh ? "普通成员可以改为使用自己的钱包。" : "A regular member can pay from their own wallet instead."}
            />
          ) : null}
        </div>

        <footer className="drawer-foot">
          {buy.error ? <div className="field-hint">{errorLine(buy.error)}</div> : null}
          <button type="button" className="btn" onClick={onClose}>
            {zh ? "取消" : "Cancel"}
          </button>
          <button
            type="button"
            className="btn primary"
            disabled={!quote || !quote.sufficient || buy.pending}
            onClick={() => buy.run(zh ? "提交订单" : "Place order", request)}
          >
            {buy.pending ? (zh ? "提交中…" : "Submitting…") : zh ? "确认购买" : "Buy"}
          </button>
        </footer>
      </div>
    </div>
  );
}

function FundDrawer({
  workspace,
  wallet,
  onClose,
  onDone,
}: {
  workspace: string;
  wallet: WorkspaceWallet;
  onClose: () => void;
  onDone: () => void;
}) {
  const { locale } = useI18n();
  const zh = locale === "zh";
  const member = wallet.spec.owner ?? "";
  const [action, setAction] = useState<"credit" | "debit" | "set">("credit");
  const [amount, setAmount] = useState("100.00");
  const [reason, setReason] = useState("");

  const apply = useMutation(
    (input: { amount: Money; reason: string }) =>
      mutateWallet(workspace, action, { ...input, member: member || undefined }, newIdempotencyKey()),
    () => {
      notify(zh ? "余额已更新" : "Balance updated");
      onDone();
    },
  );

  return (
    <div className="drawer-scrim" role="presentation" onClick={onClose}>
      <div className="drawer" role="dialog" aria-modal="true" onClick={(ev) => ev.stopPropagation()}>
        <div className="drawer-head">
          <div>
            <div className="eyebrow">{zh ? "平台管理员" : "Platform administrator"}</div>
            <h2>
              {member ? (zh ? `成员钱包 · ${member}` : `Member wallet · ${member}`) : zh ? "空间钱包" : "Workspace wallet"}
            </h2>
          </div>
          <button type="button" className="icon-btn ghost" onClick={onClose} aria-label={zh ? "关闭" : "Close"}>
            ×
          </button>
        </div>
        <div className="drawer-body stack">
          <div className="muted">
            {zh ? "当前余额" : "Current balance"} {wallet.status?.balance ?? wallet.spec.balance ?? "0.00"}{" "}
            {wallet.spec.currency ?? "CNY"}
          </div>
          <label className="field">
            <span>{zh ? "操作" : "Action"}</span>
            <select value={action} onChange={(ev) => setAction(ev.target.value as typeof action)}>
              <option value="credit">{zh ? "充值（增加）" : "Credit (add)"}</option>
              <option value="debit">{zh ? "扣减（减少）" : "Debit (subtract)"}</option>
              <option value="set">{zh ? "设为指定余额" : "Set to balance"}</option>
            </select>
          </label>
          <label className="field">
            <span>{action === "set" ? (zh ? "目标余额" : "Target balance") : zh ? "金额" : "Amount"}</span>
            <input value={amount} onChange={(ev) => setAmount(ev.target.value)} inputMode="decimal" />
          </label>
          <label className="field">
            <span>{zh ? "用途说明" : "Reason"}</span>
            <input value={reason} onChange={(ev) => setReason(ev.target.value)} placeholder={zh ? "例如：季度预算" : "e.g. Q4 budget"} />
          </label>
          <div className="field-hint">
            {zh
              ? "每次变更都会写入一条不可修改的流水，记录操作人与前后余额。"
              : "Every change writes an immutable ledger entry with the operator and both balances."}
          </div>
        </div>
        <footer className="drawer-foot">
          {apply.error ? <div className="field-hint">{errorLine(apply.error)}</div> : null}
          <button type="button" className="btn" onClick={onClose}>
            {zh ? "取消" : "Cancel"}
          </button>
          <button
            type="button"
            className="btn primary"
            disabled={apply.pending || !amount.trim()}
            onClick={() => apply.run(zh ? "更新余额" : "Update balance", { amount: amount.trim(), reason: reason.trim() })}
          >
            {apply.pending ? (zh ? "提交中…" : "Submitting…") : zh ? "确认" : "Confirm"}
          </button>
        </footer>
      </div>
    </div>
  );
}

// WalletTransaction is part of the module's public type surface; the ledger
// table renders it above, and this alias keeps the import meaningful if a view
// later needs the type without the fetch.
export type { WalletTransaction };
