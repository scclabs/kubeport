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

package apiserver

// The billing surface: prepaid wallet balances and paid resource-group orders.
//
// Money and dedicated capacity are two different kinds of authority, and this
// file is where they are kept apart:
//
//   - Only a platform administrator may change a balance (credit, debit, set).
//     A workspace owner or admin may spend from a funded wallet, never fill it.
//   - A purchase is a ResourcePoolOrder, never a ResourcePool. The buyer names a
//     flavor, a node count, a duration and a payer; the controller chooses the
//     nodes and labels them. Nothing here accepts a nodeSelector, a taint or a
//     billing mode.
//
// Every balance change is a single resourceVersion-checked write of
// spec.balance together with the applied-entry annotation, then a
// WalletTransaction. That ordering is what makes a retried debit safe: the
// second attempt finds its entry ID in the annotation and changes nothing.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
	"github.com/scclabs/kubeport/pkg/poolorder"
	walletpkg "github.com/scclabs/kubeport/pkg/wallet"
)

// Billing collection names under /v1/workspaces/{workspace}/.
const (
	billingCollectionWallet      = "wallet"
	billingCollectionWallets     = "wallets"
	billingCollectionTxns        = "walletTransactions"
	billingCollectionOrders      = "resourcePoolOrders"
	billingActionCredit          = "credit"
	billingActionDebit           = "debit"
	billingActionSet             = "set"
	billingActionQuote           = "quote"
	billingActionCancel          = "cancel"
	billingMaxUpdateAttempts     = 6
	billingOrderNameRandomSuffix = 6
)

// isBillingCollection reports whether collection addresses the billing API.
// Matching is case-insensitive on the singular/plural spelling the console and
// kpctl use.
func isBillingCollection(collection string) bool {
	switch strings.ToLower(collection) {
	case "wallet", "wallets", "workspacewallet", "workspacewallets",
		"wallettransaction", "wallettransactions", "transaction", "transactions",
		"resourcepoolorder", "resourcepoolorders", "order", "orders", "poolorder", "poolorders":
		return true
	default:
		return false
	}
}

// isBillingKind reports whether a generic kind is owned by this file. The
// generic object API refuses writes to them so a balance cannot be edited by
// patching a CRD.
func isBillingKind(kind string) bool {
	switch kind {
	case "WorkspaceWallet", "WalletTransaction", "ResourcePoolOrder":
		return true
	default:
		return false
	}
}

// handleBilling serves one path under /v1/workspaces/{workspace}/. It returns
// false when the collection belongs to the generic kind API instead.
func (s *Server) handleBilling(w http.ResponseWriter, r *http.Request, workspace, collection, tail string) bool {
	col, action, _ := strings.Cut(strings.TrimSpace(collection), ":")
	if !isBillingCollection(col) {
		return false
	}
	tail = strings.Trim(tail, "/")
	if tail != "" {
		if name, act, ok := strings.Cut(tail, ":"); ok {
			tail, action = name, act
		}
	}

	p, ok := s.caller(w, r)
	if !ok {
		return true
	}
	ws := resolveWorkspace(p, workspace)
	if ws == "" {
		writeErr(w, api.BadRequest("workspace is required", "pass it in the path, ?workspace=, or X-Kubeport-Workspace"))
		return true
	}

	ctx := r.Context()
	wsObj, err := s.loadBillingWorkspace(ctx, ws)
	if err != nil {
		writeErr(w, err)
		return true
	}
	role := workspaceMemberRole(wsObj, p)
	if role == "" && !p.IsPlatformAdmin() {
		writeErr(w, api.Forbidden("you are not a member of workspace "+ws, "ask a workspace owner to add you"))
		return true
	}

	switch normalizeBillingCollection(col) {
	case billingCollectionWallet, billingCollectionWallets:
		s.serveWallet(w, r, p, ws, wsObj, tail, action)
	case billingCollectionTxns:
		s.serveWalletTransactions(w, r, p, ws, tail)
	case billingCollectionOrders:
		s.servePoolOrders(w, r, p, ws, wsObj, role, tail, action)
	}
	return true
}

// normalizeBillingCollection maps every accepted spelling onto the three real
// collections.
func normalizeBillingCollection(col string) string {
	switch strings.ToLower(strings.TrimSpace(col)) {
	case "wallet", "wallets", "workspacewallet", "workspacewallets":
		return billingCollectionWallets
	case "wallettransaction", "wallettransactions", "transaction", "transactions":
		return billingCollectionTxns
	default:
		return billingCollectionOrders
	}
}

// ---- wallet reads and platform-admin mutations ----------------------------

// walletMutationRequest is the body of :credit, :debit and :set.
type walletMutationRequest struct {
	// Amount is a positive decimal for credit/debit and the target balance for
	// set.
	Amount string `json:"amount"`
	// Reason is shown in the ledger and the console.
	Reason string `json:"reason,omitempty"`
	// Member selects a member wallet. Empty means the workspace wallet.
	Member string `json:"member,omitempty"`
}

func (s *Server) serveWallet(w http.ResponseWriter, r *http.Request, p *identity.Principal, ws string, wsObj *unstructured.Unstructured, tail, action string) {
	ctx := r.Context()
	member := strings.TrimSpace(tail)
	if member == "" {
		member = strings.TrimSpace(r.URL.Query().Get("member"))
	}

	// List: every wallet the caller may see in this workspace.
	if action == "" && member == "" && r.Method == http.MethodGet && !strings.HasSuffix(strings.Trim(r.URL.Path, "/"), "/wallet") {
		s.listWallets(w, r, p, ws)
		return
	}

	want := walletpkg.WalletName(ws, member)
	if member == "" {
		// /wallet is the workspace wallet even when the path carries no member.
		want = walletpkg.WalletName(ws, "")
	}
	if !canSeeWallet(p, member) {
		writeErr(w, api.Forbidden("wallet "+want+" belongs to another member", "member wallets are private to their owner; platform administrators may read every wallet"))
		return
	}

	switch {
	case action == "" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		obj, err := s.getWallet(ctx, want)
		if err != nil {
			writeErr(w, err)
			return
		}
		if member == "" && tail == "" && !strings.HasSuffix(strings.Trim(r.URL.Path, "/"), "/wallet") && !strings.HasSuffix(strings.Trim(r.URL.Path, "/"), "/wallets") {
			// unreachable today; kept so a future /wallets/{name} keeps working
			_ = obj
		}
		writeJSON(w, http.StatusOK, obj)
	case action == "" && r.Method == http.MethodPatch:
		writeErr(w, api.Forbidden("wallet balances are changed by a platform administrator", "POST :credit, :debit or :set on /v1/workspaces/{workspace}/wallet"))
	case action == billingActionCredit || action == billingActionDebit || action == billingActionSet:
		if r.Method != http.MethodPost {
			writeErr(w, api.MethodNotAllowed(r.Method))
			return
		}
		s.mutateWallet(w, r, p, ws, wsObj, member, action)
	default:
		writeErr(w, api.MethodNotAllowed(r.Method))
	}
}

// canSeeWallet reports whether the caller may read wallet owner's balance.
// The empty owner is the workspace wallet, readable by every member; a member
// wallet is readable by its owner and by platform administrators.
func canSeeWallet(p *identity.Principal, owner string) bool {
	if p == nil {
		return false
	}
	if p.IsPlatformAdmin() || owner == "" {
		return true
	}
	// A member wallet holds personal money. A workspace administrator manages
	// the workspace wallet and can see its own member wallet, but another
	// member's private balance stays private.
	return callerIsMember(p, owner)
}

// callerIsMember reports whether owner names the caller.
func callerIsMember(p *identity.Principal, owner string) bool {
	if p == nil || strings.TrimSpace(owner) == "" {
		return false
	}
	owner = strings.ToLower(strings.TrimSpace(owner))
	for _, cand := range []string{p.QualifiedUser(), p.User} {
		if cand != "" && strings.EqualFold(cand, owner) {
			return true
		}
	}
	return false
}

func (s *Server) listWallets(w http.ResponseWriter, r *http.Request, p *identity.Principal, ws string) {
	col, err := s.billingCollection("wallet")
	if err != nil {
		writeErr(w, api.BadRequest(err.Error(), ""))
		return
	}
	list, err := col.List(r.Context(), metav1.ListOptions{})
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	items := make([]any, 0, len(list.Items))
	for i := range list.Items {
		spec, _ := list.Items[i].Object["spec"].(map[string]any)
		if asString(spec["workspace"]) != ws {
			continue
		}
		if !canSeeWallet(p, asString(spec["owner"])) {
			continue
		}
		items = append(items, &list.Items[i])
	}
	writeJSON(w, http.StatusOK, map[string]any{"kind": "WorkspaceWallet", "items": items, "total": len(items)})
}

func (s *Server) getWallet(ctx context.Context, name string) (*unstructured.Unstructured, error) {
	col, err := s.billingCollection("wallet")
	if err != nil {
		return nil, api.BadRequest(err.Error(), "")
	}
	obj, err := col.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, api.NotFound("wallet "+name+" does not exist", "a platform administrator funds a wallet with POST /v1/workspaces/{workspace}/wallet:credit")
		}
		return nil, FromAPI(err)
	}
	return obj, nil
}

// billingCollection resolves a billing kind's dynamic resource.
func (s *Server) billingCollection(name string) (dynamic.NamespaceableResourceInterface, error) {
	k, err := kinds.LookupKind(name)
	if err != nil {
		return nil, err
	}
	dyn, err := s.localDynClient()
	if err != nil {
		return nil, err
	}
	return dyn.Resource(kinds.GVR(&k)), nil
}

// mutateWallet applies one platform-administrator balance change.
func (s *Server) mutateWallet(w http.ResponseWriter, r *http.Request, p *identity.Principal, ws string, wsObj *unstructured.Unstructured, member, action string) {
	if !p.IsPlatformAdmin() {
		writeErr(w, api.Forbidden("only platform administrators manage wallet balances", "ask a platform administrator to fund this wallet"))
		return
	}
	var req walletMutationRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeErr(w, api.BadRequest(err.Error(), `send {"amount":"100.00","reason":"..."}`))
		return
	}
	if member == "" {
		member = strings.TrimSpace(req.Member)
	}
	if member != "" && !workspaceListsMember(wsObj, member) {
		writeErr(w, api.BadRequest(member+" is not a member of workspace "+ws, "add the member to spec.members first, or omit member to target the workspace wallet"))
		return
	}
	amount := strings.TrimSpace(req.Amount)
	if amount == "" {
		writeErr(w, api.BadRequest("amount is required", "a positive decimal such as 100.00"))
		return
	}
	if positive, err := walletpkg.Positive(amount); err != nil || (!positive && action != billingActionSet) {
		writeErr(w, api.BadRequest("amount must be a positive decimal", "a positive decimal such as 100.00"))
		return
	}
	if action == billingActionSet {
		if _, err := walletpkg.Parse(amount); err != nil {
			writeErr(w, api.BadRequest("amount must be a decimal", "the target balance, e.g. 250.00"))
			return
		}
	}

	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "manual " + action + " by " + p.QualifiedUser()
	}
	entryID := billingEntryID(r, "wallet", action, p, ws, member, amount, reason)

	walletObj, err := s.ensureWalletObject(r.Context(), ws, member)
	if err != nil {
		writeErr(w, err)
		return
	}

	entry := walletpkg.Entry{ID: entryID, Type: walletpkg.Credit, Amount: amount}
	if action == billingActionDebit {
		entry.Type = walletpkg.Debit
	}
	if action == billingActionSet {
		cur := walletField(walletObj)
		diff, err := walletpkg.Sub(amount, cur)
		if err != nil {
			writeErr(w, api.BadRequest("target balance: "+err.Error(), ""))
			return
		}
		switch cmp, err := walletpkg.Cmp(amount, cur); {
		case err != nil:
			writeErr(w, api.BadRequest(err.Error(), ""))
			return
		case cmp == 0:
			writeJSON(w, http.StatusOK, map[string]any{"wallet": walletObj, "changed": false})
			return
		case cmp > 0:
			entry.Type, entry.Amount = walletpkg.Credit, diff
		default:
			entry.Type, entry.Amount = walletpkg.Debit, mustAbs(diff)
		}
	}

	updated, txn, err := s.applyWalletEntry(r.Context(), walletObj, entry, reason, p.QualifiedUser(), "")
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"wallet": updated, "transaction": txn})
}

// ensureWalletObject returns the wallet, creating an empty member wallet when
// a platform administrator is funding it for the first time.
func (s *Server) ensureWalletObject(ctx context.Context, ws, member string) (*unstructured.Unstructured, error) {
	name := walletpkg.WalletName(ws, member)
	obj, err := s.getWallet(ctx, name)
	if err == nil {
		return obj, nil
	}
	if !isNotFoundAPI(err) {
		return nil, err
	}
	col, err := s.billingCollection("wallet")
	if err != nil {
		return nil, api.BadRequest(err.Error(), "")
	}
	w := &workspacev1alpha1.WorkspaceWallet{
		TypeMeta:   metav1.TypeMeta{APIVersion: workspacev1alpha1.GroupVersion.String(), Kind: "WorkspaceWallet"},
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{wellknown.LabelWorkspace: ws}},
		Spec: workspacev1alpha1.WorkspaceWalletSpec{
			Workspace: ws,
			Owner:     member,
			Currency:  workspacev1alpha1.DefaultWalletCurrency,
			Balance:   workspacev1alpha1.DefaultWalletBalance,
		},
	}
	raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(w)
	if err != nil {
		return nil, FromAPI(err)
	}
	created, err := col.Create(ctx, &unstructured.Unstructured{Object: raw}, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		return s.getWallet(ctx, name)
	}
	if err != nil {
		return nil, FromAPI(err)
	}
	return created, nil
}

// applyWalletEntry is the one place a balance changes. It re-reads the wallet
// under a resourceVersion check, applies the entry through the applied-entry
// annotation, writes both fields in one update, then appends the ledger entry.
func (s *Server) applyWalletEntry(ctx context.Context, walletObj *unstructured.Unstructured, entry walletpkg.Entry, reason, operator, orderRef string) (wallet, transaction *unstructured.Unstructured, err error) {
	col, err := s.billingCollection("wallet")
	if err != nil {
		return nil, nil, api.BadRequest(err.Error(), "")
	}
	txnCol, err := s.billingCollection("transaction")
	if err != nil {
		return nil, nil, api.BadRequest(err.Error(), "")
	}

	name := walletObj.GetName()
	var result walletpkg.ApplyResult
	for attempt := 0; attempt < billingMaxUpdateAttempts; attempt++ {
		cur, err := col.Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, nil, FromAPI(err)
		}
		balance := walletField(cur)
		applied := walletpkg.DecodeApplied(cur.GetAnnotations()[wellknown.AnnotationWalletApplied])
		res, nextApplied, err := walletpkg.Apply(balance, applied, entry)
		if err != nil {
			if errors.Is(err, walletpkg.ErrInsufficientFunds) {
				return nil, nil, &api.Error{
					Status:  http.StatusPaymentRequired,
					Code:    "INSUFFICIENT_FUNDS",
					Message: fmt.Sprintf("wallet %s balance %s is below the required %s", name, balance, entry.Amount),
					Hint:    "a platform administrator can fund the wallet with POST /v1/workspaces/{workspace}/wallet:credit",
				}
			}
			return nil, nil, api.BadRequest("apply wallet entry: "+err.Error(), "")
		}
		if res.AlreadyApplied {
			result = res
			wallet = cur
			break
		}
		if err := unstructured.SetNestedField(cur.Object, res.Balance, "spec", "balance"); err != nil {
			return nil, nil, api.BadRequest(err.Error(), "")
		}
		ann := cur.GetAnnotations()
		if ann == nil {
			ann = map[string]string{}
		}
		ann[wellknown.AnnotationWalletApplied] = walletpkg.EncodeApplied(nextApplied)
		cur.SetAnnotations(ann)
		updated, err := col.Update(ctx, cur, metav1.UpdateOptions{})
		if apierrors.IsConflict(err) {
			continue
		}
		if err != nil {
			return nil, nil, FromAPI(err)
		}
		result = res
		wallet = updated
		break
	}
	if wallet == nil {
		return nil, nil, &api.Error{
			Status:    http.StatusConflict,
			Code:      "WALLET_BUSY",
			Message:   "wallet " + name + " changed repeatedly; retry the request",
			Retryable: true,
		}
	}

	txn := &workspacev1alpha1.WalletTransaction{
		TypeMeta: metav1.TypeMeta{APIVersion: workspacev1alpha1.GroupVersion.String(), Kind: "WalletTransaction"},
		ObjectMeta: metav1.ObjectMeta{
			Name:   billingObjectName("wtx", entry.ID),
			Labels: map[string]string{wellknown.LabelWorkspace: walletOwnerWorkspace(wallet)},
		},
		Spec: workspacev1alpha1.WalletTransactionSpec{
			Wallet:        name,
			Workspace:     walletOwnerWorkspace(wallet),
			Owner:         walletOwner(wallet),
			Type:          entry.Type,
			Amount:        entry.Amount,
			Currency:      walletCurrency(wallet),
			BalanceBefore: result.BalanceBefore,
			BalanceAfter:  result.Balance,
			EntryID:       entry.ID,
			Reason:        reason,
			Operator:      operator,
			OrderRef:      orderRef,
		},
	}
	raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(txn)
	if err != nil {
		return nil, nil, FromAPI(err)
	}
	created, err := txnCol.Create(ctx, &unstructured.Unstructured{Object: raw}, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		created, err = txnCol.Get(ctx, txn.Name, metav1.GetOptions{})
	}
	if err != nil {
		return nil, nil, FromAPI(err)
	}
	return wallet, created, nil
}

func (s *Server) serveWalletTransactions(w http.ResponseWriter, r *http.Request, p *identity.Principal, ws, tail string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeErr(w, api.Forbidden("the ledger is append-only", "entries are written by purchases, refunds and platform-administrator adjustments"))
		return
	}
	col, err := s.billingCollection("transaction")
	if err != nil {
		writeErr(w, api.BadRequest(err.Error(), ""))
		return
	}
	if tail != "" {
		obj, err := col.Get(r.Context(), tail, metav1.GetOptions{})
		if err != nil {
			writeErr(w, FromAPI(err))
			return
		}
		spec, _ := obj.Object["spec"].(map[string]any)
		if asString(spec["workspace"]) != ws {
			writeErr(w, api.NotFound("transaction "+tail+" does not exist", ""))
			return
		}
		if !canSeeWallet(p, asString(spec["owner"])) {
			writeErr(w, api.Forbidden("this ledger entry belongs to another member", ""))
			return
		}
		writeJSON(w, http.StatusOK, obj)
		return
	}

	list, err := col.List(r.Context(), metav1.ListOptions{})
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	items := make([]unstructured.Unstructured, 0, len(list.Items))
	for i := range list.Items {
		spec, _ := list.Items[i].Object["spec"].(map[string]any)
		if asString(spec["workspace"]) != ws {
			continue
		}
		if !canSeeWallet(p, asString(spec["owner"])) {
			continue
		}
		items = append(items, list.Items[i])
	}
	sort.SliceStable(items, func(i, j int) bool {
		return items[i].GetCreationTimestamp().After(items[j].GetCreationTimestamp().Time)
	})
	out := make([]any, 0, len(items))
	for i := range items {
		out = append(out, &items[i])
	}
	writeJSON(w, http.StatusOK, map[string]any{"kind": "WalletTransaction", "items": out, "total": len(out)})
}

// ---- resource pool orders ------------------------------------------------

// orderRequest is the buyer's request. It deliberately has no nodeSelector,
// taint or billingMode field.
type orderRequest struct {
	DisplayName  string `json:"displayName,omitempty"`
	InstanceType string `json:"instanceType"`
	NodeCount    int32  `json:"nodeCount"`
	DurationDays int32  `json:"durationDays"`
	Payer        string `json:"payer,omitempty"`
	PayerName    string `json:"payerName,omitempty"`
	Note         string `json:"note,omitempty"`
}

func (s *Server) servePoolOrders(w http.ResponseWriter, r *http.Request, p *identity.Principal, ws string, wsObj *unstructured.Unstructured, role, tail, action string) {
	switch {
	case action == billingActionQuote && r.Method == http.MethodPost:
		s.quotePoolOrder(w, r, p, ws, wsObj, role)
	case action == billingActionCancel && r.Method == http.MethodPost:
		s.cancelPoolOrder(w, r, p, ws, role, tail)
	case action == "" && r.Method == http.MethodPost && tail == "":
		s.createPoolOrder(w, r, p, ws, wsObj, role)
	case (r.Method == http.MethodGet || r.Method == http.MethodHead) && tail == "":
		s.listPoolOrders(w, r, p, ws, role)
	case (r.Method == http.MethodGet || r.Method == http.MethodHead) && tail != "":
		s.getPoolOrder(w, r, p, ws, role, tail)
	default:
		writeErr(w, api.MethodNotAllowed(r.Method))
	}
}

// parseOrderRequest decodes and validates the commercial fields shared by
// quote and create.
func parseOrderRequest(r *http.Request) (orderRequest, error) {
	var req orderRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		return req, api.BadRequest(err.Error(), `send {"instanceType":"h100-8x","nodeCount":1,"durationDays":7,"payer":"workspace"}`)
	}
	req.InstanceType = strings.TrimSpace(req.InstanceType)
	if req.InstanceType == "" {
		return req, api.BadRequest("instanceType is required", "GET /v1/instancetypes lists purchasable whole-node flavors")
	}
	if err := poolorder.ValidateRequest(req.NodeCount, req.DurationDays); err != nil {
		return req, api.BadRequest(err.Error(), "nodeCount 1-64, durationDays 1-365")
	}
	req.Payer = strings.ToLower(strings.TrimSpace(req.Payer))
	if req.Payer == "" {
		req.Payer = workspacev1alpha1.ResourcePoolOrderPayerWorkspace
	}
	if req.Payer != workspacev1alpha1.ResourcePoolOrderPayerWorkspace && req.Payer != workspacev1alpha1.ResourcePoolOrderPayerMember {
		return req, api.BadRequest("payer must be workspace or member", "")
	}
	req.PayerName = strings.TrimSpace(req.PayerName)
	return req, nil
}

// authorizePayer enforces who may charge which wallet.
//
// The workspace wallet is workspace money: only an owner or admin may spend it.
// A member wallet is personal: its owner may spend it, and an owner/admin may
// spend it on the workspace's behalf.
func authorizePayer(p *identity.Principal, role string, wsObj *unstructured.Unstructured, req *orderRequest) error {
	admin := p.IsPlatformAdmin() || isWorkspaceAdminRole(role)
	if req.Payer == workspacev1alpha1.ResourcePoolOrderPayerWorkspace {
		if !admin {
			return api.Forbidden("only workspace owners and administrators may charge the workspace wallet", `set "payer":"member" to pay from your own wallet`)
		}
		req.PayerName = ""
		return nil
	}
	if req.PayerName == "" {
		req.PayerName = p.QualifiedUser()
	}
	if !workspaceListsMember(wsObj, req.PayerName) {
		return api.BadRequest(req.PayerName+" is not a member of workspace "+wsObj.GetName(), "use a name from the workspace member list")
	}
	if admin || callerIsMember(p, req.PayerName) {
		return nil
	}
	return api.Forbidden("you may only spend your own wallet", `omit payerName or set it to your own login`)
}

func (s *Server) quotePoolOrder(w http.ResponseWriter, r *http.Request, p *identity.Principal, ws string, wsObj *unstructured.Unstructured, role string) {
	req, err := parseOrderRequest(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if err := authorizePayer(p, role, wsObj, &req); err != nil {
		writeErr(w, err)
		return
	}
	it, err := s.loadInstanceType(r.Context(), req.InstanceType)
	if err != nil {
		writeErr(w, err)
		return
	}
	quote, err := poolorder.QuoteFor(it, "", req.NodeCount, req.DurationDays)
	if err != nil {
		writeErr(w, api.BadRequest(err.Error(), "ask a platform administrator to price the flavor"))
		return
	}

	out := map[string]any{"quote": quote, "currency": quote.Currency}
	name := walletpkg.WalletName(ws, req.PayerName)
	if wobj, err := s.getWallet(r.Context(), name); err == nil {
		balance := walletField(wobj)
		out["wallet"] = name
		out["balance"] = balance
		sufficient, _ := walletpkg.Cmp(balance, quote.TotalPrice)
		out["sufficient"] = sufficient >= 0
		if limit := walletFieldOr(wobj, "purchaseLimit"); limit != "" {
			out["purchaseLimit"] = limit
		}
		if suspended, _, _ := unstructured.NestedBool(wobj.Object, "spec", "suspended"); suspended {
			out["suspended"] = true
			out["sufficient"] = false
		}
	} else {
		out["wallet"] = name
		out["balance"] = workspacev1alpha1.DefaultWalletBalance
		out["sufficient"] = false
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createPoolOrder(w http.ResponseWriter, r *http.Request, p *identity.Principal, ws string, wsObj *unstructured.Unstructured, role string) {
	req, err := parseOrderRequest(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if err := authorizePayer(p, role, wsObj, &req); err != nil {
		writeErr(w, err)
		return
	}
	ctx := r.Context()
	it, err := s.loadInstanceType(ctx, req.InstanceType)
	if err != nil {
		writeErr(w, err)
		return
	}
	quote, err := poolorder.QuoteFor(it, "", req.NodeCount, req.DurationDays)
	if err != nil {
		writeErr(w, api.BadRequest(err.Error(), "ask a platform administrator to price the flavor"))
		return
	}

	walletName := walletpkg.WalletName(ws, req.PayerName)
	walletObj, err := s.getWallet(ctx, walletName)
	if err != nil {
		writeErr(w, err)
		return
	}
	balance := walletField(walletObj)
	if suspended, _, _ := unstructured.NestedBool(walletObj.Object, "spec", "suspended"); suspended {
		writeErr(w, &api.Error{
			Status:  http.StatusConflict,
			Code:    "WALLET_SUSPENDED",
			Message: "wallet " + walletName + " is suspended",
			Hint:    "a platform administrator must lift spec.suspended before it can buy",
		})
		return
	}
	if limit := walletFieldOr(walletObj, "purchaseLimit"); limit != "" {
		if cmp, err := walletpkg.Cmp(quote.TotalPrice, limit); err == nil && cmp > 0 {
			writeErr(w, &api.Error{
				Status:  http.StatusForbidden,
				Code:    "PURCHASE_LIMIT_EXCEEDED",
				Message: fmt.Sprintf("order total %s %s exceeds this wallet's per-order limit %s", quote.TotalPrice, quote.Currency, limit),
				Hint:    "reduce the node count or duration, or ask a platform administrator to raise spec.purchaseLimit",
			})
			return
		}
	}
	if cmp, err := walletpkg.Cmp(balance, quote.TotalPrice); err != nil || cmp < 0 {
		writeErr(w, &api.Error{
			Status:  http.StatusPaymentRequired,
			Code:    "INSUFFICIENT_FUNDS",
			Message: fmt.Sprintf("wallet %s holds %s %s but the order costs %s", walletName, balance, quote.Currency, quote.TotalPrice),
			Hint:    "a platform administrator can fund the wallet with POST /v1/workspaces/{workspace}/wallet:credit",
		})
		return
	}

	orderName := billingOrderName(ws)
	entryID := billingEntryID(r, "order", "create", p, ws, req.PayerName, quote.TotalPrice, orderName)
	reason := "ResourcePoolOrder " + orderName + ": " + req.InstanceType + " x" + fmt.Sprint(req.NodeCount) + " for " + fmt.Sprint(req.DurationDays) + "d"

	if _, _, err := s.applyWalletEntry(ctx, walletObj, walletpkg.Entry{ID: entryID, Type: walletpkg.Debit, Amount: quote.TotalPrice}, reason, p.QualifiedUser(), orderName); err != nil {
		writeErr(w, err)
		return
	}

	order := &workspacev1alpha1.ResourcePoolOrder{
		TypeMeta: metav1.TypeMeta{APIVersion: workspacev1alpha1.GroupVersion.String(), Kind: "ResourcePoolOrder"},
		ObjectMeta: metav1.ObjectMeta{
			Name:   orderName,
			Labels: map[string]string{wellknown.LabelWorkspace: ws},
		},
		Spec: workspacev1alpha1.ResourcePoolOrderSpec{
			Workspace:    ws,
			DisplayName:  strings.TrimSpace(req.DisplayName),
			InstanceType: req.InstanceType,
			NodeCount:    req.NodeCount,
			DurationDays: req.DurationDays,
			Payer:        req.Payer,
			PayerName:    req.PayerName,
			RequestedBy:  p.QualifiedUser(),
			Note:         strings.TrimSpace(req.Note),
			Quote: workspacev1alpha1.ResourcePoolOrderQuote{
				Currency:     quote.Currency,
				Metric:       quote.Metric,
				UnitPrice:    quote.UnitPrice,
				UnitsPerNode: quote.UnitsPerNode,
				HoursPerDay:  quote.HoursPerDay,
				DurationDays: quote.DurationDays,
				NodeCount:    quote.NodeCount,
				TotalPrice:   quote.TotalPrice,
			},
		},
	}
	col, err := s.billingCollection("order")
	if err != nil {
		writeErr(w, api.BadRequest(err.Error(), ""))
		return
	}
	raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(order)
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	created, err := col.Create(ctx, &unstructured.Unstructured{Object: raw}, metav1.CreateOptions{})
	if err != nil {
		// Compensation: the buyer must not pay for an order that was never
		// placed. The refund carries its own entry ID, so a retry of this
		// compensation is a no-op.
		refreshed, getErr := s.getWallet(ctx, walletName)
		if getErr == nil {
			_, _, _ = s.applyWalletEntry(ctx, refreshed,
				walletpkg.Entry{ID: "refund-" + entryID, Type: walletpkg.Refund, Amount: quote.TotalPrice},
				"Refund: order "+orderName+" could not be created", "system", orderName)
		}
		writeErr(w, FromAPI(err))
		return
	}
	updated, _ := s.getWallet(ctx, walletName)
	writeJSON(w, http.StatusCreated, map[string]any{"order": created, "wallet": updated})
}

func (s *Server) listPoolOrders(w http.ResponseWriter, r *http.Request, p *identity.Principal, ws, role string) {
	col, err := s.billingCollection("order")
	if err != nil {
		writeErr(w, api.BadRequest(err.Error(), ""))
		return
	}
	list, err := col.List(r.Context(), metav1.ListOptions{})
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	admin := p.IsPlatformAdmin() || isWorkspaceAdminRole(role)
	items := make([]any, 0, len(list.Items))
	for i := range list.Items {
		spec, _ := list.Items[i].Object["spec"].(map[string]any)
		if asString(spec["workspace"]) != ws {
			continue
		}
		if !admin && !orderVisibleTo(p, spec) {
			continue
		}
		items = append(items, &list.Items[i])
	}
	writeJSON(w, http.StatusOK, map[string]any{"kind": "ResourcePoolOrder", "items": items, "total": len(items)})
}

func (s *Server) getPoolOrder(w http.ResponseWriter, r *http.Request, p *identity.Principal, ws, role, name string) {
	col, err := s.billingCollection("order")
	if err != nil {
		writeErr(w, api.BadRequest(err.Error(), ""))
		return
	}
	obj, err := col.Get(r.Context(), name, metav1.GetOptions{})
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	spec, _ := obj.Object["spec"].(map[string]any)
	if asString(spec["workspace"]) != ws {
		writeErr(w, api.NotFound("order "+name+" does not exist", ""))
		return
	}
	if !p.IsPlatformAdmin() && !isWorkspaceAdminRole(role) && !orderVisibleTo(p, spec) {
		writeErr(w, api.Forbidden("order "+name+" belongs to another member", ""))
		return
	}
	writeJSON(w, http.StatusOK, obj)
}

// orderVisibleTo reports whether a non-administrator may see an order: the one
// they requested, or one charged to their own wallet.
func orderVisibleTo(p *identity.Principal, spec map[string]any) bool {
	if callerIsMember(p, asString(spec["requestedBy"])) {
		return true
	}
	return asString(spec["payer"]) == workspacev1alpha1.ResourcePoolOrderPayerMember && callerIsMember(p, asString(spec["payerName"]))
}

func (s *Server) cancelPoolOrder(w http.ResponseWriter, r *http.Request, p *identity.Principal, ws, role, name string) {
	if strings.TrimSpace(name) == "" {
		writeErr(w, api.BadRequest("order name is required", "POST /v1/workspaces/{workspace}/resourcePoolOrders/{name}:cancel"))
		return
	}
	col, err := s.billingCollection("order")
	if err != nil {
		writeErr(w, api.BadRequest(err.Error(), ""))
		return
	}
	ctx := r.Context()
	obj, err := col.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	spec, _ := obj.Object["spec"].(map[string]any)
	if asString(spec["workspace"]) != ws {
		writeErr(w, api.NotFound("order "+name+" does not exist", ""))
		return
	}
	if !p.IsPlatformAdmin() && !isWorkspaceAdminRole(role) && !orderVisibleTo(p, spec) {
		writeErr(w, api.Forbidden("you may only cancel your own orders", ""))
		return
	}
	if asBool(spec["cancelRequested"]) {
		writeJSON(w, http.StatusOK, obj)
		return
	}
	phase, _, _ := unstructured.NestedString(obj.Object, "status", "phase")
	switch phase {
	case workspacev1alpha1.ResourcePoolOrderCancelled, workspacev1alpha1.ResourcePoolOrderExpired, workspacev1alpha1.ResourcePoolOrderFailed:
		writeErr(w, &api.Error{
			Status:  http.StatusConflict,
			Code:    "ORDER_TERMINAL",
			Message: "order " + name + " is already " + phase,
			Hint:    "no further cancellation is needed",
		})
		return
	}
	if err := unstructured.SetNestedField(obj.Object, true, "spec", "cancelRequested"); err != nil {
		writeErr(w, api.BadRequest(err.Error(), ""))
		return
	}
	updated, err := col.Update(ctx, obj, metav1.UpdateOptions{})
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	writeJSON(w, http.StatusAccepted, updated)
}

// ---- shared helpers ------------------------------------------------------

func (s *Server) loadBillingWorkspace(ctx context.Context, name string) (*unstructured.Unstructured, error) {
	col, err := s.billingCollection("workspace")
	if err != nil {
		return nil, api.BadRequest(err.Error(), "")
	}
	ws, err := col.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, api.NotFound("workspace "+name+" does not exist", "GET /v1/workspaces lists the workspaces you can see")
		}
		return nil, FromAPI(err)
	}
	return ws, nil
}

func (s *Server) loadInstanceType(ctx context.Context, name string) (*workspacev1alpha1.InstanceType, error) {
	col, err := s.billingCollection("instancetype")
	if err != nil {
		return nil, api.BadRequest(err.Error(), "")
	}
	obj, err := col.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, api.NotFound("instance type "+name+" does not exist", "GET /v1/instancetypes lists the flavors available on this cluster")
		}
		return nil, FromAPI(err)
	}
	var it workspacev1alpha1.InstanceType
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &it); err != nil {
		return nil, api.BadRequest("instance type "+name+": "+err.Error(), "")
	}
	return &it, nil
}

// workspaceListsMember reports whether name appears in spec.members.
func workspaceListsMember(ws *unstructured.Unstructured, name string) bool {
	if ws == nil {
		return false
	}
	want := strings.ToLower(strings.TrimSpace(name))
	if want == "" {
		return false
	}
	members, _, _ := unstructured.NestedSlice(ws.Object, "spec", "members")
	for _, raw := range members {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if strings.ToLower(strings.TrimSpace(asString(m["name"]))) == want {
			return true
		}
	}
	return false
}

// billingEntryID is the idempotency identity of a balance change. It prefers
// the caller's Idempotency-Key so an ordinary retry is free, and otherwise
// derives one from the request so an identical accidental double-submit does
// not charge twice.
func billingEntryID(r *http.Request, kind, action string, p *identity.Principal, ws, member, amount, reason string) string {
	for _, h := range []string{headerStandardIdemKey, headerIdemKey} {
		if v := strings.TrimSpace(r.Header.Get(h)); v != "" {
			return kind + "-" + action + "-" + walletpkg.Slug(v)
		}
	}
	return kind + "-" + action + "-" + billingObjectName("e", strings.Join([]string{
		p.QualifiedUser(), ws, member, amount, reason,
	}, "\x00"))
}

// billingOrderName generates an order name that is unique but readable.
func billingOrderName(ws string) string {
	name := walletpkg.Slug("po-" + ws + "-" + randomHex(billingOrderNameRandomSuffix))
	if len(name) > maxNameLen {
		name = strings.Trim(name[:maxNameLen], "-")
	}
	return name
}

// billingObjectName derives a deterministic, DNS-safe object name from an
// arbitrary identity string.
func billingObjectName(prefix, id string) string {
	sum := randomHash([]byte(id))
	slug := walletpkg.Slug(prefix + "-" + id)
	if len(slug) > 48 {
		slug = strings.Trim(slug[:48], "-")
	}
	return slug + "-" + sum
}

const maxNameLen = 63

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "000000"
	}
	return hex.EncodeToString(b)
}

// walletField reads spec.balance, falling back to the empty-balance default.
func walletField(obj *unstructured.Unstructured) string {
	v, found, err := unstructured.NestedString(obj.Object, "spec", "balance")
	if err != nil || !found {
		return workspacev1alpha1.DefaultWalletBalance
	}
	return v
}

// walletFieldOr reads one optional spec string, empty when unset. "unset" and
// "0.00" are different answers for purchaseLimit, so this uses NestedString
// directly instead of the defaulting above.
func walletFieldOr(obj *unstructured.Unstructured, key string) string {
	v, found, err := unstructured.NestedString(obj.Object, "spec", key)
	if err != nil || !found {
		return ""
	}
	return v
}

func walletOwner(obj *unstructured.Unstructured) string {
	v, _, _ := unstructured.NestedString(obj.Object, "spec", "owner")
	return v
}

func walletOwnerWorkspace(obj *unstructured.Unstructured) string {
	v, _, _ := unstructured.NestedString(obj.Object, "spec", "workspace")
	return v
}

func walletCurrency(obj *unstructured.Unstructured) string {
	v, found, _ := unstructured.NestedString(obj.Object, "spec", "currency")
	if !found || v == "" {
		return workspacev1alpha1.DefaultWalletCurrency
	}
	return v
}

func isNotFoundAPI(err error) bool {
	var e *api.Error
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

func mustAbs(s string) string {
	return strings.TrimPrefix(strings.TrimSpace(s), "-")
}

// randomHash is a short stable hex digest used to keep derived object names
// unique after slug truncation.
func randomHash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:4])
}

// decodeOptionalJSON accepts an empty body as the zero value, so an action
// with no parameters does not need a body at all.
func decodeOptionalJSON(r *http.Request, v any) error {
	if r.Body == nil {
		return nil
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("decode request body: %w", err)
	}
	return nil
}

func asBool(v any) bool {
	if b, ok := v.(bool); ok {
		return b
	}
	return false
}
