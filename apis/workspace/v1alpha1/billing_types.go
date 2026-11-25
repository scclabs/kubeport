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

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Wallet entry kinds. Every entry is recorded with a positive amount; the
// entry type decides whether it adds to or subtracts from the balance.
const (
	// WalletEntryCredit adds funds (a recharge or an adjustment).
	WalletEntryCredit = "credit"
	// WalletEntryDebit subtracts funds (a purchase or a manual correction).
	WalletEntryDebit = "debit"
	// WalletEntryRefund returns funds for a cancelled or failed order.
	WalletEntryRefund = "refund"
)

// WorkspaceWallet phases.
const (
	// WorkspaceWalletActive means the wallet is funded and may buy.
	WorkspaceWalletActive = "Active"
	// WorkspaceWalletLowBalance means the balance fell below the warning line.
	WorkspaceWalletLowBalance = "LowBalance"
	// WorkspaceWalletEmpty means the balance is exactly zero.
	WorkspaceWalletEmpty = "Empty"
	// WorkspaceWalletSuspended means purchases are blocked by policy.
	WorkspaceWalletSuspended = "Suspended"
)

// DefaultWalletCurrency and DefaultWalletBalance are applied when a wallet is
// created without an explicit currency or opening balance.
const (
	DefaultWalletCurrency = "CNY"
	DefaultWalletBalance  = "0.00"
)

// ResourcePoolOrderPayerWorkspace charges the workspace wallet.
const ResourcePoolOrderPayerWorkspace = "workspace"

// ResourcePoolOrderPayerMember charges one member's wallet.
const ResourcePoolOrderPayerMember = "member"

// ResourcePoolOrder phases.
const (
	// ResourcePoolOrderPending means the order is paid but has not been placed.
	ResourcePoolOrderPending = "Pending"
	// ResourcePoolOrderProvisioning means nodes and the pool are being created.
	ResourcePoolOrderProvisioning = "Provisioning"
	// ResourcePoolOrderActive means the reserved nodes are serving the workspace.
	ResourcePoolOrderActive = "Active"
	// ResourcePoolOrderCancelled means the buyer released the reservation.
	ResourcePoolOrderCancelled = "Cancelled"
	// ResourcePoolOrderExpired means the paid period elapsed.
	ResourcePoolOrderExpired = "Expired"
	// ResourcePoolOrderFailed means the order could not be fulfilled; it is refunded.
	ResourcePoolOrderFailed = "Failed"
)

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=wallet,categories=kubeport
// +kubebuilder:printcolumn:name="Workspace",type=string,JSONPath=`.spec.workspace`
// +kubebuilder:printcolumn:name="Owner",type=string,JSONPath=`.spec.owner`
// +kubebuilder:printcolumn:name="Balance",type=string,JSONPath=`.status.balance`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`

// WorkspaceWallet is a prepaid balance owned by a workspace or by one of its
// members. It is the buying power behind ResourcePoolOrder.
//
// The wallet exists because "can this workspace afford a dedicated resource
// group?" must not be answered by a cluster-wide quota check: money is a
// per-workspace envelope that platform administrators fund, and workspace
// administrators spend within it. spec.balance is the authority; only platform
// administrators may write it. The API server and the order controller apply
// entries by updating spec.balance and an idempotency annotation in one
// resourceVersion-checked write, so a retried debit can never charge twice.
type WorkspaceWallet struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   WorkspaceWalletSpec   `json:"spec,omitempty"`
	Status WorkspaceWalletStatus `json:"status,omitempty"`
}

// WorkspaceWalletSpec is the funded balance and its spending policy.
type WorkspaceWalletSpec struct {
	// Workspace is the Workspace this wallet belongs to.
	// +kubebuilder:validation:MinLength=1
	Workspace string `json:"workspace"`
	// Owner is the WorkspaceMember.Name that owns a member wallet. Empty means
	// the wallet belongs to the workspace itself and any workspace owner or
	// admin may charge purchases to it.
	// +optional
	Owner string `json:"owner,omitempty"`
	// Currency is the ISO-4217 code the balance is denominated in.
	// +kubebuilder:default=CNY
	// +optional
	Currency string `json:"currency,omitempty"`
	// Balance is the current prepaid balance as an exact decimal string.
	// Only platform administrators may set it; every change is accompanied by
	// a WalletTransaction audit entry.
	// +kubebuilder:default="0.00"
	// +optional
	Balance string `json:"balance,omitempty"`
	// LowBalanceThreshold raises a LowBalance condition when the available
	// balance drops below it. Empty or zero disables the warning.
	// +optional
	LowBalanceThreshold string `json:"lowBalanceThreshold,omitempty"`
	// PurchaseLimit caps the total price of one ResourcePoolOrder charged to
	// this wallet. Empty or zero means no per-order cap.
	// +optional
	PurchaseLimit string `json:"purchaseLimit,omitempty"`
	// Suspended blocks new purchases without changing the balance.
	// +optional
	Suspended bool `json:"suspended,omitempty"`
}

// WorkspaceWalletStatus is the observed balance derived from spec and the
// transaction ledger.
type WorkspaceWalletStatus struct {
	// Balance mirrors spec.balance and is always formatted as a decimal with
	// two fraction digits.
	// +optional
	Balance string `json:"balance,omitempty"`
	// Available is balance minus any holds. Purchases are debited immediately,
	// so today it equals Balance; the field exists so a future hold-based flow
	// does not change the read contract.
	// +optional
	Available string `json:"available,omitempty"`
	// TotalCredited sums every credit and refund entry ever applied.
	// +optional
	TotalCredited string `json:"totalCredited,omitempty"`
	// TotalDebited sums every debit entry ever applied.
	// +optional
	TotalDebited string `json:"totalDebited,omitempty"`
	// Phase is Active | LowBalance | Empty | Suspended.
	// +optional
	Phase string `json:"phase,omitempty"`
	// LastTransaction names the most recent WalletTransaction.
	// +optional
	LastTransaction string `json:"lastTransaction,omitempty"`
	// LastTransactionAt is that entry's timestamp.
	// +optional
	LastTransactionAt *metav1.Time `json:"lastTransactionAt,omitempty"`
	// Conditions report funding state (Funded, LowBalance) and policy state
	// (Suspended).
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// ObservedGeneration is the last reconciled generation.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true

// WorkspaceWalletList contains a list of WorkspaceWallet.
type WorkspaceWalletList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []WorkspaceWallet `json:"items"`
}

// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Cluster,shortName=wtx,categories=kubeport
// +kubebuilder:printcolumn:name="Wallet",type=string,JSONPath=`.spec.wallet`
// +kubebuilder:printcolumn:name="Type",type=string,JSONPath=`.spec.type`
// +kubebuilder:printcolumn:name="Amount",type=string,JSONPath=`.spec.amount`
// +kubebuilder:printcolumn:name="After",type=string,JSONPath=`.spec.balanceAfter`

// WalletTransaction is one immutable entry in a wallet's audit ledger.
//
// The object is append-only: no controller rewrites an existing entry. The
// ledger is the answer to "who spent what, when, and why", which is why it is
// a CRD rather than an event stream or a log line.
type WalletTransaction struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec WalletTransactionSpec `json:"spec,omitempty"`
}

// WalletTransactionSpec is one balance-changing entry.
type WalletTransactionSpec struct {
	// Wallet is the WorkspaceWallet object name.
	// +kubebuilder:validation:MinLength=1
	Wallet string `json:"wallet"`
	// Workspace is the owning workspace.
	// +kubebuilder:validation:MinLength=1
	Workspace string `json:"workspace"`
	// Owner mirrors WorkspaceWallet.spec.owner (empty for the workspace wallet).
	// +optional
	Owner string `json:"owner,omitempty"`
	// Type is credit | debit | refund.
	// +kubebuilder:validation:Enum=credit;debit;refund
	Type string `json:"type"`
	// Amount is the positive decimal amount of the entry.
	// +kubebuilder:validation:MinLength=1
	Amount string `json:"amount"`
	// Currency is the ISO-4217 code.
	// +optional
	Currency string `json:"currency,omitempty"`
	// BalanceBefore and BalanceAfter frame the entry.
	// +optional
	BalanceBefore string `json:"balanceBefore,omitempty"`
	// +optional
	BalanceAfter string `json:"balanceAfter,omitempty"`
	// EntryID is the idempotency identity used to apply the entry. Repeating
	// an entry with the same ID is a no-op.
	// +optional
	EntryID string `json:"entryID,omitempty"`
	// Reason is the human-readable explanation shown in the console.
	// +optional
	Reason string `json:"reason,omitempty"`
	// Operator is the principal that requested the entry ("system" for
	// controller-initiated refunds).
	// +optional
	Operator string `json:"operator,omitempty"`
	// OrderRef names the ResourcePoolOrder this entry belongs to, when any.
	// +optional
	OrderRef string `json:"orderRef,omitempty"`
}

// +kubebuilder:object:root=true

// WalletTransactionList contains a list of WalletTransaction.
type WalletTransactionList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []WalletTransaction `json:"items"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=po,categories=kubeport
// +kubebuilder:printcolumn:name="Workspace",type=string,JSONPath=`.spec.workspace`
// +kubebuilder:printcolumn:name="Flavor",type=string,JSONPath=`.spec.instanceType`
// +kubebuilder:printcolumn:name="Nodes",type=integer,JSONPath=`.spec.nodeCount`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Expires",type=date,JSONPath=`.status.expiresAt`

// ResourcePoolOrder is a workspace's paid request for a dedicated resource
// group. It is the only path by which a workspace administrator can obtain
// dedicated nodes.
//
// The separation from ResourcePool is deliberate. A ResourcePool exposes
// nodeSelector, taints and billingMode; handing those to a tenant would let it
// claim arbitrary nodes or opt out of billing. An order exposes only the
// commercial choice — flavor, node count, duration, payer — and the controller
// selects idle nodes, labels them, and creates the pool on the tenant's behalf.
type ResourcePoolOrder struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ResourcePoolOrderSpec   `json:"spec,omitempty"`
	Status ResourcePoolOrderStatus `json:"status,omitempty"`
}

// ResourcePoolOrderSpec is the buyer's commercial request and the frozen quote.
//
// There is intentionally no nodeSelector, taint or billingMode field: those are
// provisioning decisions made by the controller from platform policy, never by
// the buyer.
type ResourcePoolOrderSpec struct {
	// Workspace is the workspace that will own the reserved pool.
	// +kubebuilder:validation:MinLength=1
	Workspace string `json:"workspace"`
	// DisplayName is the label shown in the console.
	// +optional
	DisplayName string `json:"displayName,omitempty"`
	// InstanceType names the whole-node InstanceType (spec.isResourceSpec=true)
	// to reserve.
	// +kubebuilder:validation:MinLength=1
	InstanceType string `json:"instanceType"`
	// NodeCount is the number of whole nodes to reserve.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=64
	NodeCount int32 `json:"nodeCount"`
	// DurationDays is the reservation length in days.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=365
	DurationDays int32 `json:"durationDays"`
	// Payer selects the wallet charged: workspace (default) or member.
	// +kubebuilder:validation:Enum=workspace;member
	// +kubebuilder:default=workspace
	// +optional
	Payer string `json:"payer,omitempty"`
	// PayerName is the WorkspaceMember.Name whose wallet is charged when
	// Payer=member. Ignored otherwise.
	// +optional
	PayerName string `json:"payerName,omitempty"`
	// RequestedBy is the authenticated principal that placed the order.
	// +optional
	RequestedBy string `json:"requestedBy,omitempty"`
	// Note is free-form context for the platform operator.
	// +optional
	Note string `json:"note,omitempty"`
	// CancelRequested asks the controller to release the reservation. The
	// refund policy is recorded in status.
	// +optional
	CancelRequested bool `json:"cancelRequested,omitempty"`
	// Quote is the price breakdown captured when the order was paid. It is
	// frozen so a later price-list change cannot alter what was charged.
	// +optional
	Quote ResourcePoolOrderQuote `json:"quote,omitempty"`
}

// ResourcePoolOrderQuote is the frozen price breakdown for an order.
type ResourcePoolOrderQuote struct {
	// Currency is the ISO-4217 code.
	// +optional
	Currency string `json:"currency,omitempty"`
	// Metric is the pricing metric taken from InstanceType.spec.referencePrice.
	// +optional
	Metric string `json:"metric,omitempty"`
	// UnitPrice is the price per metric unit.
	// +optional
	UnitPrice string `json:"unitPrice,omitempty"`
	// UnitsPerNode is the billable units in one node (e.g. GPU count).
	// +optional
	UnitsPerNode string `json:"unitsPerNode,omitempty"`
	// HoursPerDay is the billable hours in one day (24).
	// +optional
	HoursPerDay int32 `json:"hoursPerDay,omitempty"`
	// DurationDays mirrors spec.durationDays at quote time.
	// +optional
	DurationDays int32 `json:"durationDays,omitempty"`
	// NodeCount mirrors spec.nodeCount at quote time.
	// +optional
	NodeCount int32 `json:"nodeCount,omitempty"`
	// TotalPrice is the amount charged to the wallet, rounded to 2 decimals.
	// +optional
	TotalPrice string `json:"totalPrice,omitempty"`
}

// ResourcePoolOrderStatus is the provisioning and refund state of an order.
type ResourcePoolOrderStatus struct {
	// Phase is Pending | Provisioning | Active | Cancelled | Expired | Failed.
	// +optional
	Phase string `json:"phase,omitempty"`
	// Reason is a short machine-readable explanation.
	// +optional
	Reason string `json:"reason,omitempty"`
	// Message is the human-readable explanation.
	// +optional
	Message string `json:"message,omitempty"`
	// ResourcePool is the generated ResourcePool name once provisioning starts.
	// +optional
	ResourcePool string `json:"resourcePool,omitempty"`
	// Wallet is the WorkspaceWallet object that was charged.
	// +optional
	Wallet string `json:"wallet,omitempty"`
	// Nodes lists the node names reserved for this order.
	// +optional
	Nodes []string `json:"nodes,omitempty"`
	// StartedAt is when the reservation became active.
	// +optional
	StartedAt *metav1.Time `json:"startedAt,omitempty"`
	// ExpiresAt is StartedAt plus the paid duration.
	// +optional
	ExpiresAt *metav1.Time `json:"expiresAt,omitempty"`
	// ChargedAmount is the amount debited when the order was placed.
	// +optional
	ChargedAmount string `json:"chargedAmount,omitempty"`
	// RefundedAmount is the total amount returned to the wallet.
	// +optional
	RefundedAmount string `json:"refundedAmount,omitempty"`
	// Conditions describe provisioning progress and release state.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// ObservedGeneration is the last reconciled generation.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true

// ResourcePoolOrderList contains a list of ResourcePoolOrder.
type ResourcePoolOrderList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ResourcePoolOrder `json:"items"`
}
