// Copyright 2026 The scclabs Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package store

import (
	"context"
	"fmt"
	"math/big"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/scclabs/kubeport/kubeport-cloud/pkg/auth"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/order"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/pricing"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/wallet"
)

// MemoryStore is a mutex-serialized transactional Store used for zero-DB dev runs
// and deterministic unit/integration tests.
type MemoryStore struct {
	mu            sync.Mutex
	clusters      map[string]ClusterRecord
	users         map[string]auth.User
	keys          map[string]auth.APIKey // keyed by TokenHash
	keysByID      map[string]string      // keyID -> TokenHash
	wallets       map[string]WalletRecord
	txns          []WalletTransaction
	txByEntry     map[string]WalletTransaction
	rules         map[string]pricing.Rule
	orders        map[string]order.Record
	outbox        []OutboxEvent
	outboxKeys    map[string]struct{}
	nextOutbox    int64
	cursors       map[string]MeteringCursor
	usage         map[string]RawUsageRecord // cluster + "\x00" + recordID
	charges       map[string]BillingCharge  // chargeKey
	suspensions   map[string]WorkspaceSuspension
	aiModels      map[string]AIModelRecord
	aiKeys        map[string]AIAPIKeyRecord // keyed by TokenHash
	aiKeysByID    map[string]string         // keyID -> TokenHash
	aiUsage       map[string]AITokenUsageRecord
	aiSettlements []AITokenSettlement
	nextSeq       int64
}

// NewMemoryStore initializes an empty transactional in-memory Store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		clusters:    map[string]ClusterRecord{},
		users:       map[string]auth.User{},
		keys:        map[string]auth.APIKey{},
		keysByID:    map[string]string{},
		wallets:     map[string]WalletRecord{},
		txByEntry:   map[string]WalletTransaction{},
		rules:       map[string]pricing.Rule{},
		orders:      map[string]order.Record{},
		outboxKeys:  map[string]struct{}{},
		nextOutbox:  1,
		cursors:     map[string]MeteringCursor{},
		usage:       map[string]RawUsageRecord{},
		charges:     map[string]BillingCharge{},
		suspensions: map[string]WorkspaceSuspension{},
		aiModels:    map[string]AIModelRecord{},
		aiKeys:      map[string]AIAPIKeyRecord{},
		aiKeysByID:  map[string]string{},
		aiUsage:     map[string]AITokenUsageRecord{},
		nextSeq:     1,
	}
}

func (m *MemoryStore) EnsureSchema(context.Context) error { return nil }
func (m *MemoryStore) Close()                             {}

func (m *MemoryStore) genID(prefix string) string {
	id := fmt.Sprintf("%s-%d", prefix, m.nextSeq)
	m.nextSeq++
	return id
}

// --- Clusters ---

func (m *MemoryStore) UpsertCluster(_ context.Context, c ClusterRecord) (*ClusterRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	if prev, ok := m.clusters[c.Name]; ok {
		c.CreatedAt = prev.CreatedAt
	} else if c.CreatedAt.IsZero() {
		c.CreatedAt = now
	}
	c.UpdatedAt = now
	m.clusters[c.Name] = c
	cp := c
	return &cp, nil
}

func (m *MemoryStore) GetCluster(_ context.Context, name string) (*ClusterRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.clusters[name]
	if !ok {
		return nil, ErrNotFound
	}
	cp := c
	return &cp, nil
}

func (m *MemoryStore) ListClusters(_ context.Context) ([]ClusterRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ClusterRecord, 0, len(m.clusters))
	for _, c := range m.clusters {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (m *MemoryStore) DeleteCluster(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.clusters[name]; !ok {
		return ErrNotFound
	}
	delete(m.clusters, name)
	return nil
}

// --- Users & Keys ---

func (m *MemoryStore) UpsertUser(_ context.Context, u auth.User) (*auth.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	if prev, ok := m.users[u.Username]; ok {
		u.CreatedAt = prev.CreatedAt
		if u.PasswordHash == "" {
			u.PasswordHash = prev.PasswordHash
		}
	} else if u.CreatedAt.IsZero() {
		u.CreatedAt = now
	}
	u.UpdatedAt = now
	m.users[u.Username] = cloneUser(u)
	cp := cloneUser(u)
	return &cp, nil
}

func cloneUser(u auth.User) auth.User {
	u.Workspaces = append([]string(nil), u.Workspaces...)
	u.Groups = append([]string(nil), u.Groups...)
	return u
}

func (m *MemoryStore) GetUser(_ context.Context, username string) (*auth.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[username]
	if !ok {
		return nil, ErrNotFound
	}
	cp := cloneUser(u)
	return &cp, nil
}

func (m *MemoryStore) ListUsers(_ context.Context, workspace, role string) ([]auth.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []auth.User
	for _, u := range m.users {
		if workspace != "" && !slices.Contains(u.Workspaces, workspace) {
			continue
		}
		if role != "" && u.Role != role {
			continue
		}
		out = append(out, cloneUser(u))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Username < out[j].Username })
	return out, nil
}

func (m *MemoryStore) DeleteUser(_ context.Context, username string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.users[username]; !ok {
		return ErrNotFound
	}
	delete(m.users, username)
	return nil
}

func (m *MemoryStore) CreateAPIKey(_ context.Context, k auth.APIKey) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if k.CreatedAt.IsZero() {
		k.CreatedAt = time.Now().UTC()
	}
	k.Workspaces = append([]string(nil), k.Workspaces...)
	m.keys[k.TokenHash] = k
	m.keysByID[k.KeyID] = k.TokenHash
	return nil
}

func (m *MemoryStore) LookupAPIKeyByHash(_ context.Context, tokenHash string) (*auth.APIKey, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k, ok := m.keys[tokenHash]
	if !ok {
		return nil, ErrNotFound
	}
	k.Workspaces = append([]string(nil), k.Workspaces...)
	return &k, nil
}

func (m *MemoryStore) ListAPIKeys(_ context.Context, username string) ([]auth.APIKey, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []auth.APIKey
	for _, k := range m.keys {
		if username != "" && k.Username != username {
			continue
		}
		k.Workspaces = append([]string(nil), k.Workspaces...)
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].KeyID < out[j].KeyID })
	return out, nil
}

func (m *MemoryStore) RevokeAPIKey(_ context.Context, keyID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	th, ok := m.keysByID[keyID]
	if !ok {
		return ErrNotFound
	}
	k := m.keys[th]
	k.Revoked = true
	m.keys[th] = k
	return nil
}

// --- Wallets ---

func (m *MemoryStore) ensureWalletLocked(workspace, owner, currency string) WalletRecord {
	id := wallet.WalletName(workspace, owner)
	if w, ok := m.wallets[id]; ok {
		return w
	}
	cur := strings.ToUpper(strings.TrimSpace(currency))
	if cur == "" {
		cur = "CNY"
	}
	w := WalletRecord{
		ID:        id,
		Workspace: workspace,
		Owner:     owner,
		Currency:  cur,
		Balance:   "0.00",
		UpdatedAt: time.Now().UTC(),
	}
	m.wallets[id] = w
	return w
}

func (m *MemoryStore) EnsureWallet(_ context.Context, workspace, owner, currency string) (*WalletRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := m.ensureWalletLocked(workspace, owner, currency)
	return &w, nil
}

func (m *MemoryStore) GetWallet(_ context.Context, workspace, owner string) (*WalletRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.wallets[wallet.WalletName(workspace, owner)]
	if !ok {
		return nil, ErrNotFound
	}
	cp := w
	return &cp, nil
}

func (m *MemoryStore) ListWallets(_ context.Context, workspace string) ([]WalletRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []WalletRecord
	for _, w := range m.wallets {
		if workspace != "" && w.Workspace != workspace {
			continue
		}
		out = append(out, w)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Workspace != out[j].Workspace {
			return out[i].Workspace < out[j].Workspace
		}
		return out[i].Owner < out[j].Owner
	})
	return out, nil
}

func (m *MemoryStore) applyWalletLocked(in ApplyWalletInput) (WalletRecord, WalletTransaction, bool, error) {
	w := m.ensureWalletLocked(in.Workspace, in.Owner, in.Currency)
	if existing, dup := m.txByEntry[in.EntryID]; in.EntryID != "" && dup {
		return w, existing, true, nil
	}
	if in.Currency != "" {
		w.Currency = strings.ToUpper(strings.TrimSpace(in.Currency))
	}
	if in.LowBalanceThreshold != nil {
		w.LowBalanceThreshold = *in.LowBalanceThreshold
	}
	if in.PurchaseLimit != nil {
		w.PurchaseLimit = *in.PurchaseLimit
	}
	if in.Suspended != nil {
		w.Suspended = *in.Suspended
	}

	before := w.Balance
	after := w.Balance
	txType := in.Type
	amt := in.Amount

	switch in.Type {
	case wallet.Credit, wallet.Refund:
		res, _, err := wallet.Apply(w.Balance, nil, wallet.Entry{ID: in.EntryID, Type: in.Type, Amount: in.Amount})
		if err != nil {
			return w, WalletTransaction{}, false, err
		}
		before, after = res.BalanceBefore, res.Balance
	case wallet.Debit:
		if in.AllowOverdraft {
			b, a, err := wallet.ApplyUsageDebit(w.Balance, in.Amount)
			if err != nil {
				return w, WalletTransaction{}, false, err
			}
			before, after = b, a
		} else {
			res, _, err := wallet.Apply(w.Balance, nil, wallet.Entry{ID: in.EntryID, Type: wallet.Debit, Amount: in.Amount})
			if err != nil {
				return w, WalletTransaction{}, false, err
			}
			before, after = res.BalanceBefore, res.Balance
		}
	case "set":
		parsed, err := wallet.Parse(in.Amount)
		if err != nil || parsed.Sign() < 0 {
			return w, WalletTransaction{}, false, fmt.Errorf("%w: target balance must be >= 0", wallet.ErrInvalidAmount)
		}
		after = wallet.Format(parsed)
		cmp, _ := wallet.Cmp(after, before)
		if cmp >= 0 {
			txType = wallet.Credit
			amt, _ = wallet.Sub(after, before)
		} else {
			txType = wallet.Debit
			amt, _ = wallet.Sub(before, after)
		}
	case "":
		// Metadata-only update (thresholds / suspended).
		w.UpdatedAt = time.Now().UTC()
		m.wallets[w.ID] = w
		return w, WalletTransaction{}, false, nil
	default:
		return w, WalletTransaction{}, false, fmt.Errorf("%w: unknown wallet op %q", wallet.ErrInvalidAmount, in.Type)
	}

	now := time.Now().UTC()
	w.Balance = after
	w.UpdatedAt = now
	m.wallets[w.ID] = w

	entryID := in.EntryID
	if entryID == "" {
		entryID = m.genID("entry")
	}
	tx := WalletTransaction{
		ID:            m.genID("tx"),
		EntryID:       entryID,
		WalletID:      w.ID,
		Workspace:     w.Workspace,
		Owner:         w.Owner,
		Type:          txType,
		Amount:        amt,
		Currency:      w.Currency,
		BalanceBefore: before,
		BalanceAfter:  after,
		Reason:        in.Reason,
		Operator:      in.Operator,
		OrderRef:      in.OrderRef,
		CreatedAt:     now,
	}
	m.txns = append(m.txns, tx)
	m.txByEntry[entryID] = tx
	m.reconcileSuspensionOnBalanceLocked(w)
	return w, tx, false, nil
}

func (m *MemoryStore) reconcileSuspensionOnBalanceLocked(w WalletRecord) {
	if w.Owner != "" {
		return
	}
	r, err := wallet.Parse(w.Balance)
	if err != nil {
		return
	}
	shouldSuspend := r.Sign() <= 0
	for name, c := range m.clusters {
		if !c.Enabled {
			continue
		}
		key := w.Workspace + "\x00" + name
		cur, exists := m.suspensions[key]
		if !shouldSuspend {
			if exists && cur.Suspended {
				cur.Suspended = false
				cur.Reason = "balance_restored"
				cur.Synced = false
				cur.UpdatedAt = time.Now().UTC()
				m.suspensions[key] = cur
			}
			continue
		}
		if !exists || !cur.Suspended {
			m.suspensions[key] = WorkspaceSuspension{
				Workspace: w.Workspace,
				Cluster:   name,
				Suspended: true,
				Reason:    "insufficient_balance",
				Synced:    false,
				UpdatedAt: time.Now().UTC(),
			}
		}
	}
}

func (m *MemoryStore) ApplyWalletEntry(_ context.Context, in ApplyWalletInput) (*WalletRecord, *WalletTransaction, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, tx, dup, err := m.applyWalletLocked(in)
	if err != nil {
		return nil, nil, false, err
	}
	return &w, &tx, dup, nil
}

func (m *MemoryStore) TransferWallet(_ context.Context, workspace, toOwner, amount, entryID, operator, reason string) (*WalletRecord, *WalletRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if strings.TrimSpace(toOwner) == "" {
		return nil, nil, fmt.Errorf("%w: destination owner is required", wallet.ErrInvalidAmount)
	}
	src := m.ensureWalletLocked(workspace, "", "CNY")
	dst := m.ensureWalletLocked(workspace, toOwner, src.Currency)
	if entryID != "" {
		if _, dup := m.txByEntry[entryID+":out"]; dup {
			return &src, &dst, nil
		}
	}
	if _, _, err := wallet.ComputeTransfer(src.Balance, dst.Balance, amount); err != nil {
		return nil, nil, err
	}
	baseID := entryID
	if baseID == "" {
		baseID = m.genID("xfer")
	}
	srcAfter, _, _, err := m.applyWalletLocked(ApplyWalletInput{
		Workspace: workspace, Owner: "", Currency: src.Currency, Type: wallet.Debit,
		Amount: amount, EntryID: baseID + ":out", Operator: operator, Reason: reason,
	})
	if err != nil {
		return nil, nil, err
	}
	dstAfter, _, _, err := m.applyWalletLocked(ApplyWalletInput{
		Workspace: workspace, Owner: toOwner, Currency: src.Currency, Type: wallet.Credit,
		Amount: amount, EntryID: baseID + ":in", Operator: operator, Reason: reason,
	})
	if err != nil {
		return nil, nil, err
	}
	return &srcAfter, &dstAfter, nil
}

func (m *MemoryStore) ListWalletTransactions(_ context.Context, workspace, owner string, limit int) ([]WalletTransaction, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []WalletTransaction
	for i := len(m.txns) - 1; i >= 0; i-- {
		tx := m.txns[i]
		if workspace != "" && tx.Workspace != workspace {
			continue
		}
		if owner != "" && tx.Owner != owner {
			continue
		}
		out = append(out, tx)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

// --- Pricing ---

func (m *MemoryStore) UpsertPricingRule(_ context.Context, r pricing.Rule) (*pricing.Rule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r.ID == "" {
		r.ID = pricing.RuleID(r.Metric, r.Cluster, r.ResourcePool, r.InstanceType, r.BillingMode)
	}
	if r.Currency == "" {
		r.Currency = "CNY"
	}
	r.UpdatedAt = time.Now().UTC()
	m.rules[r.ID] = r
	cp := r
	return &cp, nil
}

func (m *MemoryStore) GetPricingRule(_ context.Context, id string) (*pricing.Rule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rules[id]
	if !ok {
		return nil, ErrNotFound
	}
	cp := r
	return &cp, nil
}

func (m *MemoryStore) ListPricingRules(_ context.Context, metric, cluster, pool, instanceType string) ([]pricing.Rule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []pricing.Rule
	for _, r := range m.rules {
		if metric != "" && r.Metric != metric {
			continue
		}
		if cluster != "" && r.Cluster != cluster {
			continue
		}
		if pool != "" && r.ResourcePool != pool {
			continue
		}
		if instanceType != "" && r.InstanceType != instanceType {
			continue
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (m *MemoryStore) DeletePricingRule(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.rules[id]; !ok {
		return ErrNotFound
	}
	delete(m.rules, id)
	return nil
}

// --- Orders & Outbox ---

func (m *MemoryStore) enqueueOutboxLocked(eventType, cluster, aggID, idemKey string, payload map[string]any) {
	if _, dup := m.outboxKeys[idemKey]; dup {
		return
	}
	now := time.Now().UTC()
	ev := OutboxEvent{
		ID:             m.nextOutbox,
		EventType:      eventType,
		Cluster:        cluster,
		AggregateID:    aggID,
		IdempotencyKey: idemKey,
		Payload:        payload,
		NextAttemptAt:  now,
		Status:         OutboxPending,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	m.nextOutbox++
	m.outbox = append(m.outbox, ev)
	m.outboxKeys[idemKey] = struct{}{}
}

func (m *MemoryStore) CreatePoolOrderWithDebit(_ context.Context, in CreateOrderInput) (*order.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	ord := in.Order
	if prev, ok := m.orders[ord.ID]; ok {
		return &prev, nil
	}
	owner := ""
	if ord.Payer == order.PayerMember {
		owner = ord.PayerName
	}
	w := m.ensureWalletLocked(ord.Workspace, owner, ord.Currency)
	if w.Suspended {
		return nil, fmt.Errorf("wallet %s is suspended", w.ID)
	}
	if w.PurchaseLimit != "" {
		cmp, err := wallet.Cmp(ord.TotalPrice, w.PurchaseLimit)
		if err == nil && cmp > 0 {
			return nil, fmt.Errorf("order total %s exceeds wallet purchase limit %s", ord.TotalPrice, w.PurchaseLimit)
		}
	}

	wAfter, _, _, err := m.applyWalletLocked(ApplyWalletInput{
		Workspace: ord.Workspace,
		Owner:     owner,
		Currency:  ord.Currency,
		Type:      wallet.Debit,
		Amount:    ord.TotalPrice,
		EntryID:   in.EntryID,
		Operator:  in.Operator,
		Reason:    in.Reason,
		OrderRef:  ord.ID,
	})
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	ord.WalletID = wAfter.ID
	ord.ChargedAmount = ord.TotalPrice
	ord.Phase = order.PhaseProvisioning
	ord.CreatedAt = now
	ord.UpdatedAt = now
	m.orders[ord.ID] = ord

	m.enqueueOutboxLocked(EventProvisionPool, ord.Cluster, ord.ID, "provision:"+ord.ID, map[string]any{
		"orderId":      ord.ID,
		"workspace":    ord.Workspace,
		"poolName":     ord.PoolName,
		"displayName":  ord.DisplayName,
		"mode":         ord.Mode,
		"instanceType": ord.InstanceType,
		"nodeCount":    ord.NodeCount,
	})
	cp := ord
	return &cp, nil
}

func (m *MemoryStore) GetPoolOrder(_ context.Context, workspace, id string) (*order.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.orders[id]
	if !ok || (workspace != "" && o.Workspace != workspace) {
		return nil, ErrNotFound
	}
	cp := o
	cp.AllocatedNodes = append([]string(nil), o.AllocatedNodes...)
	return &cp, nil
}

func (m *MemoryStore) ListPoolOrders(_ context.Context, workspace string) ([]order.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []order.Record
	for _, o := range m.orders {
		if workspace != "" && o.Workspace != workspace {
			continue
		}
		o.AllocatedNodes = append([]string(nil), o.AllocatedNodes...)
		out = append(out, o)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (m *MemoryStore) ListActiveOrPendingOrders(_ context.Context) ([]order.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []order.Record
	for _, o := range m.orders {
		if o.Phase == order.PhasePending || o.Phase == order.PhaseProvisioning || o.Phase == order.PhaseActive {
			o.AllocatedNodes = append([]string(nil), o.AllocatedNodes...)
			out = append(out, o)
		}
	}
	return out, nil
}

func (m *MemoryStore) RenewPoolOrderWithDebit(_ context.Context, workspace, id string, addDays int32, addAmount, entryID, operator string) (*order.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.orders[id]
	if !ok || (workspace != "" && o.Workspace != workspace) {
		return nil, ErrNotFound
	}
	if o.Phase != order.PhaseActive {
		return nil, fmt.Errorf("%w: only Active orders can be renewed (phase=%s)", order.ErrInvalidRequest, o.Phase)
	}
	owner := ""
	if o.Payer == order.PayerMember {
		owner = o.PayerName
	}
	if _, _, _, err := m.applyWalletLocked(ApplyWalletInput{
		Workspace: o.Workspace,
		Owner:     owner,
		Currency:  o.Currency,
		Type:      wallet.Debit,
		Amount:    addAmount,
		EntryID:   entryID,
		Operator:  operator,
		Reason:    fmt.Sprintf("renew order %s +%dd", o.ID, addDays),
		OrderRef:  o.ID,
	}); err != nil {
		return nil, err
	}
	o.DurationDays += addDays
	if o.ExpiresAt != nil {
		exp := o.ExpiresAt.Add(time.Duration(addDays) * 24 * time.Hour)
		o.ExpiresAt = &exp
	}
	if total, err := wallet.Add(o.TotalPrice, addAmount); err == nil {
		o.TotalPrice = total
	}
	if charged, err := wallet.Add(o.ChargedAmount, addAmount); err == nil {
		o.ChargedAmount = charged
	}
	o.UpdatedAt = time.Now().UTC()
	m.orders[o.ID] = o
	cp := o
	return &cp, nil
}

func (m *MemoryStore) CancelPoolOrderWithRefund(_ context.Context, workspace, id, operator, reason string, now time.Time) (*order.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.orders[id]
	if !ok || (workspace != "" && o.Workspace != workspace) {
		return nil, ErrNotFound
	}
	if o.Phase == order.PhaseCancelled || o.Phase == order.PhaseFailed || o.Phase == order.PhaseExpired {
		return &o, nil
	}
	remHours := order.RemainingWholeHours(o.StartsAt, o.ExpiresAt, int64(o.DurationDays)*order.HoursPerDay, now)
	if o.Phase != order.PhaseActive {
		remHours = int64(o.DurationDays) * order.HoursPerDay
	}
	refundAmt, err := order.ProratedRefund(o.ChargedAmount, int64(o.DurationDays)*order.HoursPerDay, remHours)
	if err != nil {
		return nil, err
	}
	if pos, _ := wallet.Positive(refundAmt); pos {
		owner := ""
		if o.Payer == order.PayerMember {
			owner = o.PayerName
		}
		if _, _, _, err := m.applyWalletLocked(ApplyWalletInput{
			Workspace: o.Workspace,
			Owner:     owner,
			Currency:  o.Currency,
			Type:      wallet.Refund,
			Amount:    refundAmt,
			EntryID:   "cancel-refund:" + o.ID,
			Operator:  operator,
			Reason:    reason,
			OrderRef:  o.ID,
		}); err != nil {
			return nil, err
		}
	}
	o.Phase = order.PhaseCancelled
	o.CancelRequested = true
	o.RefundedAmount = refundAmt
	o.Reason = reason
	o.UpdatedAt = time.Now().UTC()
	m.orders[o.ID] = o
	m.enqueueOutboxLocked(EventReleasePool, o.Cluster, o.ID, "release:"+o.ID+":cancel", map[string]any{
		"orderId":   o.ID,
		"workspace": o.Workspace,
		"poolName":  o.PoolName,
	})
	cp := o
	return &cp, nil
}

func (m *MemoryStore) MarkPoolOrderActive(_ context.Context, id string, allocatedNodes []string, startsAt, expiresAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.orders[id]
	if !ok {
		return ErrNotFound
	}
	if o.Phase == order.PhaseCancelled || o.Phase == order.PhaseFailed || o.Phase == order.PhaseExpired {
		return nil
	}
	o.Phase = order.PhaseActive
	o.AllocatedNodes = append([]string(nil), allocatedNodes...)
	o.StartsAt = &startsAt
	o.ExpiresAt = &expiresAt
	o.Reason = ""
	o.UpdatedAt = time.Now().UTC()
	m.orders[id] = o
	return nil
}

func (m *MemoryStore) MarkPoolOrderFailedAndRefund(_ context.Context, id, reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.orders[id]
	if !ok {
		return ErrNotFound
	}
	if o.Phase == order.PhaseCancelled || o.Phase == order.PhaseFailed || o.Phase == order.PhaseExpired {
		return nil
	}
	if pos, _ := wallet.Positive(o.ChargedAmount); pos {
		owner := ""
		if o.Payer == order.PayerMember {
			owner = o.PayerName
		}
		if _, _, _, err := m.applyWalletLocked(ApplyWalletInput{
			Workspace: o.Workspace,
			Owner:     owner,
			Currency:  o.Currency,
			Type:      wallet.Refund,
			Amount:    o.ChargedAmount,
			EntryID:   "fail-refund:" + o.ID,
			Operator:  "system",
			Reason:    reason,
			OrderRef:  o.ID,
		}); err != nil {
			return err
		}
		o.RefundedAmount = o.ChargedAmount
	}
	o.Phase = order.PhaseFailed
	o.Reason = reason
	o.UpdatedAt = time.Now().UTC()
	m.orders[id] = o
	m.enqueueOutboxLocked(EventReleasePool, o.Cluster, o.ID, "release:"+o.ID+":fail", map[string]any{
		"orderId":   o.ID,
		"workspace": o.Workspace,
		"poolName":  o.PoolName,
	})
	return nil
}

func (m *MemoryStore) MarkPoolOrderExpired(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.orders[id]
	if !ok {
		return ErrNotFound
	}
	if o.Phase == order.PhaseExpired || o.Phase == order.PhaseCancelled {
		return nil
	}
	o.Phase = order.PhaseExpired
	o.Reason = "expired"
	o.UpdatedAt = time.Now().UTC()
	m.orders[id] = o
	m.enqueueOutboxLocked(EventReleasePool, o.Cluster, o.ID, "release:"+o.ID+":expire", map[string]any{
		"orderId":   o.ID,
		"workspace": o.Workspace,
		"poolName":  o.PoolName,
	})
	return nil
}

// --- Outbox ---

func (m *MemoryStore) ClaimDueOutboxEvents(_ context.Context, now time.Time, limit int) ([]OutboxEvent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []OutboxEvent
	for i := range m.outbox {
		ev := &m.outbox[i]
		if ev.Status != OutboxPending || ev.NextAttemptAt.After(now) {
			continue
		}
		out = append(out, *ev)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (m *MemoryStore) MarkOutboxDone(_ context.Context, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.outbox {
		if m.outbox[i].ID == id {
			m.outbox[i].Status = OutboxDone
			m.outbox[i].UpdatedAt = time.Now().UTC()
			return nil
		}
	}
	return ErrNotFound
}

func (m *MemoryStore) MarkOutboxRetry(_ context.Context, id int64, errMsg string, nextAttempt time.Time, dead bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.outbox {
		if m.outbox[i].ID == id {
			m.outbox[i].Attempts++
			m.outbox[i].LastError = errMsg
			m.outbox[i].NextAttemptAt = nextAttempt
			if dead {
				m.outbox[i].Status = OutboxDead
			}
			m.outbox[i].UpdatedAt = time.Now().UTC()
			return nil
		}
	}
	return ErrNotFound
}

// --- Metering & Suspensions ---

func (m *MemoryStore) GetMeteringCursor(_ context.Context, cluster string) (*MeteringCursor, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.cursors[cluster]
	if !ok {
		return &MeteringCursor{Cluster: cluster}, nil
	}
	cp := c
	return &cp, nil
}

func (m *MemoryStore) SaveMeteringCursor(_ context.Context, c MeteringCursor) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c.UpdatedAt = time.Now().UTC()
	m.cursors[c.Cluster] = c
	return nil
}

func (m *MemoryStore) IngestAndRateUsage(_ context.Context, rec RawUsageRecord, rules []pricing.Rule) (*BillingCharge, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := rec.Cluster + "\x00" + rec.RecordID
	prev, exists := m.usage[key]
	prevBilled := "0"
	if exists && strings.TrimSpace(prev.BilledQuantity) != "" {
		prevBilled = prev.BilledQuantity
	}

	newQ, ok1 := new(big.Rat).SetString(strings.TrimSpace(rec.Quantity))
	prevQ, ok2 := new(big.Rat).SetString(strings.TrimSpace(prevBilled))
	if !ok1 || !ok2 {
		return nil, fmt.Errorf("invalid quantity for usage record %s/%s: new=%q prev=%q", rec.Cluster, rec.RecordID, rec.Quantity, prevBilled)
	}
	delta := new(big.Rat).Sub(newQ, prevQ)
	now := time.Now().UTC()
	if rec.PulledAt.IsZero() {
		rec.PulledAt = now
	}
	if delta.Sign() <= 0 {
		rec.BilledQuantity = prevBilled
		m.usage[key] = rec
		return nil, nil
	}

	deltaStr := strings.TrimRight(strings.TrimRight(delta.FloatString(8), "0"), ".")
	if deltaStr == "" || deltaStr == "0" {
		rec.BilledQuantity = prevBilled
		m.usage[key] = rec
		return nil, nil
	}

	// Prepaid dedicated pools and free workloads are never usage-charged twice.
	if rec.BillingMode == "subscription" || rec.BillingMode == "free" {
		rec.BilledQuantity = rec.Quantity
		m.usage[key] = rec
		return nil, nil
	}

	rule := pricing.SelectRule(rules, pricing.Query{
		Metric:       rec.Metric,
		Cluster:      rec.Cluster,
		ResourcePool: rec.ResourcePool,
		InstanceType: rec.InstanceType,
		BillingMode:  rec.BillingMode,
		At:           rec.WindowStart,
	})
	if rule == nil {
		rec.BilledQuantity = prevBilled
		m.usage[key] = rec
		return nil, nil
	}
	amount, err := pricing.RateUsage(deltaStr, rule.UnitPrice)
	if err != nil {
		return nil, err
	}
	chargeKey := fmt.Sprintf("%s:%s:%s->%s", rec.Cluster, rec.RecordID, prevBilled, rec.Quantity)
	if existing, dup := m.charges[chargeKey]; dup {
		rec.BilledQuantity = rec.Quantity
		m.usage[key] = rec
		return &existing, nil
	}

	var walletTxID string
	if pos, _ := wallet.Positive(amount); pos {
		_, tx, _, err := m.applyWalletLocked(ApplyWalletInput{
			Workspace:      rec.Workspace,
			Currency:       rule.Currency,
			Type:           wallet.Debit,
			Amount:         amount,
			EntryID:        "usage:" + chargeKey,
			Reason:         fmt.Sprintf("usage %s (%s %s)", rec.RecordID, deltaStr, rec.Metric),
			Operator:       "system:rater",
			AllowOverdraft: true,
		})
		if err != nil {
			return nil, err
		}
		walletTxID = tx.ID
	}

	rec.BilledQuantity = rec.Quantity
	m.usage[key] = rec
	charge := BillingCharge{
		ChargeKey:     chargeKey,
		Cluster:       rec.Cluster,
		RecordID:      rec.RecordID,
		Workspace:     rec.Workspace,
		Metric:        rec.Metric,
		DeltaQuantity: deltaStr,
		UnitPrice:     rule.UnitPrice,
		Amount:        amount,
		Currency:      rule.Currency,
		RuleID:        rule.ID,
		WalletTxID:    walletTxID,
		ChargedAt:     now,
	}
	m.charges[chargeKey] = charge
	return &charge, nil
}

func (m *MemoryStore) ListUsageRecords(_ context.Context, workspace, metric string, from, to *time.Time, limit int) ([]RawUsageRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []RawUsageRecord
	for _, r := range m.usage {
		if workspace != "" && r.Workspace != workspace {
			continue
		}
		if metric != "" && r.Metric != metric {
			continue
		}
		if from != nil && r.WindowEnd != nil && r.WindowEnd.Before(*from) {
			continue
		}
		if to != nil && !r.WindowStart.Before(*to) {
			continue
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].WindowStart.After(out[j].WindowStart) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemoryStore) ListBillingCharges(_ context.Context, workspace string, from, to *time.Time, limit int) ([]BillingCharge, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []BillingCharge
	for _, c := range m.charges {
		if workspace != "" && c.Workspace != workspace {
			continue
		}
		if from != nil && c.ChargedAt.Before(*from) {
			continue
		}
		if to != nil && !c.ChargedAt.Before(*to) {
			continue
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ChargedAt.After(out[j].ChargedAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemoryStore) ListPendingSuspensions(_ context.Context) ([]WorkspaceSuspension, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []WorkspaceSuspension
	for _, s := range m.suspensions {
		if !s.Synced {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Workspace < out[j].Workspace })
	return out, nil
}

func (m *MemoryStore) ListWorkspaceSuspensions(_ context.Context, workspace string) ([]WorkspaceSuspension, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []WorkspaceSuspension
	for _, s := range m.suspensions {
		if workspace != "" && s.Workspace != workspace {
			continue
		}
		out = append(out, s)
	}
	return out, nil
}

func (m *MemoryStore) UpsertWorkspaceSuspension(_ context.Context, s WorkspaceSuspension) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s.UpdatedAt = time.Now().UTC()
	m.suspensions[s.Workspace+"\x00"+s.Cluster] = s
	return nil
}

func (m *MemoryStore) MarkSuspensionSynced(_ context.Context, workspace, cluster string, suspended bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := workspace + "\x00" + cluster
	s, ok := m.suspensions[key]
	if !ok {
		return nil
	}
	if s.Suspended == suspended {
		s.Synced = true
		s.LastError = ""
		s.UpdatedAt = time.Now().UTC()
		m.suspensions[key] = s
	}
	return nil
}

func (m *MemoryStore) MarkSuspensionError(_ context.Context, workspace, cluster, errMsg string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := workspace + "\x00" + cluster
	s, ok := m.suspensions[key]
	if !ok {
		return nil
	}
	s.LastError = errMsg
	s.UpdatedAt = time.Now().UTC()
	m.suspensions[key] = s
	return nil
}
