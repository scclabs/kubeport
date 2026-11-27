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

// Package order implements validation, pricing quotes, renewal, and prorated
// refund arithmetic for multi-cluster dedicated/shared ResourcePoolOrders.
package order

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"

	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/wallet"
)

const (
	HoursPerDay int64 = 24

	ModeDedicated    = string(workspacev1alpha1.ResourcePoolModeDedicated)
	ModeSharedDevBox = string(workspacev1alpha1.ResourcePoolModeSharedDevBox)

	PayerWorkspace = "workspace"
	PayerMember    = "member"

	PhasePending      = "Pending"
	PhaseProvisioning = "Provisioning"
	PhaseActive       = "Active"
	PhaseFailed       = "Failed"
	PhaseCancelled    = "Cancelled"
	PhaseExpired      = "Expired"
)

var (
	ErrNotWholeNode      = errors.New("instance type is not a whole-node flavor")
	ErrMissingPrice      = errors.New("flavor has no pricing rule or market reference price")
	ErrUnsupportedMetric = errors.New("unsupported pricing metric for a node reservation")
	ErrInvalidRequest    = errors.New("invalid reservation request")
)

// Quote is the frozen price breakdown of a reservation or renewal.
type Quote struct {
	Currency      string `json:"currency"`
	Metric        string `json:"metric"`
	UnitPrice     string `json:"unitPrice"`
	UnitsPerNode  string `json:"unitsPerNode"`
	HoursPerDay   int32  `json:"hoursPerDay"`
	DurationDays  int32  `json:"durationDays"`
	NodeCount     int32  `json:"nodeCount"`
	TotalPrice    string `json:"totalPrice"`
	TotalHours    int64  `json:"totalHours"`
	SellableNodes int32  `json:"sellableNodes,omitempty"`
	WalletBalance string `json:"walletBalance,omitempty"`
}

// Record persists one commercial ResourcePoolOrder in kubeport-cloud.
type Record struct {
	ID              string     `json:"id"`
	Workspace       string     `json:"workspace"`
	Cluster         string     `json:"cluster"`
	PoolName        string     `json:"poolName"`
	DisplayName     string     `json:"displayName,omitempty"`
	Mode            string     `json:"mode"`
	InstanceType    string     `json:"instanceType"`
	NodeCount       int32      `json:"nodeCount"`
	DurationDays    int32      `json:"durationDays"`
	Payer           string     `json:"payer"`
	PayerName       string     `json:"payerName,omitempty"`
	WalletID        string     `json:"walletId"`
	Currency        string     `json:"currency"`
	UnitPrice       string     `json:"unitPrice"`
	TotalPrice      string     `json:"totalPrice"`
	ChargedAmount   string     `json:"chargedAmount"`
	RefundedAmount  string     `json:"refundedAmount,omitempty"`
	Phase           string     `json:"phase"`
	AllocatedNodes  []string   `json:"allocatedNodes,omitempty"`
	Reason          string     `json:"reason,omitempty"`
	StartsAt        *time.Time `json:"startsAt,omitempty"`
	ExpiresAt       *time.Time `json:"expiresAt,omitempty"`
	CancelRequested bool       `json:"cancelRequested,omitempty"`
	CreatedAt       time.Time  `json:"createdAt"`
	UpdatedAt       time.Time  `json:"updatedAt"`
}

// ValidateRequest enforces commercial bounds and pool mode values.
func ValidateRequest(nodeCount, durationDays int32, mode string) error {
	if nodeCount < 1 || nodeCount > 64 {
		return fmt.Errorf("%w: nodeCount must be between 1 and 64, got %d", ErrInvalidRequest, nodeCount)
	}
	if durationDays < 1 || durationDays > 365 {
		return fmt.Errorf("%w: durationDays must be between 1 and 365, got %d", ErrInvalidRequest, durationDays)
	}
	if mode != "" && mode != ModeDedicated && mode != ModeSharedDevBox {
		return fmt.Errorf("%w: mode must be %q or %q, got %q", ErrInvalidRequest, ModeDedicated, ModeSharedDevBox, mode)
	}
	return nil
}

// QuoteFor computes total price for nodeCount whole nodes of flavor it over durationDays.
func QuoteFor(it *workspacev1alpha1.InstanceType, metric, unitPrice, currency string, nodeCount, durationDays int32) (Quote, error) {
	var q Quote
	if err := ValidateRequest(nodeCount, durationDays, ""); err != nil {
		return q, err
	}
	if it == nil {
		return q, fmt.Errorf("%w: instance type is required", ErrInvalidRequest)
	}
	if !it.Spec.IsResourceSpec {
		return q, fmt.Errorf("%w: %s is a sliced flavor; choose a whole-node flavor (isResourceSpec=true)", ErrNotWholeNode, it.Name)
	}
	price := strings.TrimSpace(unitPrice)
	if price == "" {
		return q, fmt.Errorf("%w: %s", ErrMissingPrice, it.Name)
	}
	unit, err := wallet.Parse(price)
	if err != nil {
		return q, fmt.Errorf("unit price %q: %w", price, err)
	}
	if unit.Sign() <= 0 {
		return q, fmt.Errorf("%w: unit price %s must be positive", ErrMissingPrice, price)
	}

	m := strings.TrimSpace(metric)
	var units int64
	switch m {
	case "gpu-hour":
		if it.Spec.GPU == nil || *it.Spec.GPU <= 0 {
			return q, fmt.Errorf("%w: metric gpu-hour needs spec.gpu > 0", ErrInvalidRequest)
		}
		units = int64(*it.Spec.GPU)
	case "cpu-hour", "cpu-core-hour":
		units = int64(it.Spec.CPU)
	case "memory-gib-hour":
		units, err = MemoryGiB(it.Spec.Memory)
		if err != nil {
			return q, fmt.Errorf("instance type %s memory: %w", it.Name, err)
		}
	case "":
		return q, fmt.Errorf("%w: metric is empty", ErrMissingPrice)
	default:
		return q, fmt.Errorf("%w: %q", ErrUnsupportedMetric, m)
	}
	if units <= 0 {
		return q, fmt.Errorf("%w: billable units must be positive", ErrInvalidRequest)
	}

	cur := strings.ToUpper(strings.TrimSpace(currency))
	if cur == "" {
		cur = "CNY"
	}
	total := new(big.Rat).Set(unit)
	total.Mul(total, new(big.Rat).SetInt64(units))
	total.Mul(total, new(big.Rat).SetInt64(HoursPerDay))
	total.Mul(total, new(big.Rat).SetInt64(int64(durationDays)))
	total.Mul(total, new(big.Rat).SetInt64(int64(nodeCount)))

	return Quote{
		Currency:     cur,
		Metric:       m,
		UnitPrice:    price,
		UnitsPerNode: strconv.FormatInt(units, 10),
		HoursPerDay:  int32(HoursPerDay),
		DurationDays: durationDays,
		NodeCount:    nodeCount,
		TotalPrice:   wallet.Format(total),
		TotalHours:   HoursPerDay * int64(durationDays),
	}, nil
}

// RenewAmount computes additional cost for extending nodeCount whole nodes by addDays
// at unitPrice x unitsPerNode.
func RenewAmount(it *workspacev1alpha1.InstanceType, metric, unitPrice string, nodeCount, addDays int32) (string, error) {
	q, err := QuoteFor(it, metric, unitPrice, "CNY", nodeCount, addDays)
	if err != nil {
		return "", err
	}
	return q.TotalPrice, nil
}

// ProratedRefund computes the unused portion of a prepaid order rounded down to the cent.
func ProratedRefund(total string, totalHours, remainingHours int64) (string, error) {
	if totalHours <= 0 {
		return "", fmt.Errorf("%w: total hours must be positive", ErrInvalidRequest)
	}
	if remainingHours <= 0 {
		return "0.00", nil
	}
	if remainingHours >= totalHours {
		r, err := wallet.Parse(total)
		if err != nil {
			return "", err
		}
		return wallet.Format(r), nil
	}
	amount, err := wallet.Parse(total)
	if err != nil {
		return "", err
	}
	refund := new(big.Rat).Set(amount)
	refund.Mul(refund, new(big.Rat).SetInt64(remainingHours))
	refund.Quo(refund, new(big.Rat).SetInt64(totalHours))
	return wallet.FormatDown(refund), nil
}

// RemainingWholeHours computes remaining unelapsed hours before expiresAt at now,
// returning totalHours if startsAt has not yet begun.
func RemainingWholeHours(startsAt, expiresAt *time.Time, totalHours int64, now time.Time) int64 {
	if startsAt == nil || expiresAt == nil {
		return totalHours
	}
	if now.Before(*startsAt) {
		return totalHours
	}
	rem := expiresAt.Sub(now)
	if rem <= 0 {
		return 0
	}
	hours := int64(rem / time.Hour)
	if hours > totalHours {
		return totalHours
	}
	return hours
}

// MemoryGiB parses a Kubernetes quantity string into whole GiB rounded up.
func MemoryGiB(spec string) (int64, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return 0, fmt.Errorf("%w: memory is empty", ErrInvalidRequest)
	}
	q, err := resource.ParseQuantity(spec)
	if err != nil {
		return 0, fmt.Errorf("parse memory %q: %w", spec, err)
	}
	if q.Sign() <= 0 {
		return 0, fmt.Errorf("%w: memory %q must be positive", ErrInvalidRequest, spec)
	}
	const gi = int64(1024 * 1024 * 1024)
	bytes := q.Value()
	return (bytes + gi - 1) / gi, nil
}

// OrderPoolName returns a deterministic DNS-label-safe ResourcePool name (<= 63 chars).
func OrderPoolName(orderID string) string {
	slug := wallet.Slug(orderID)
	if slug == "" {
		slug = "order"
	}
	name := "kp-" + slug
	if len(name) <= 63 {
		return name
	}
	sum := sha256.Sum256([]byte(orderID))
	suffix := hex.EncodeToString(sum[:4])
	cut := 63 - len(suffix) - 1
	if cut < 1 {
		cut = 1
	}
	return strings.Trim(name[:cut], "-") + "-" + suffix
}

// LogicalQuotaQuote is the price breakdown for a guaranteed GPU commitment in a ComputeCohort.
type LogicalQuotaQuote struct {
	Currency       string `json:"currency"`
	GPUModel       string `json:"gpuModel"`
	RDMA           bool   `json:"rdma,omitempty"`
	GuaranteedGPUs int32  `json:"guaranteedGPUs"`
	UnitPrice      string `json:"unitPrice"`
	HoursPerDay    int32  `json:"hoursPerDay"`
	DurationDays   int32  `json:"durationDays"`
	TotalHours     int64  `json:"totalHours"`
	TotalPrice     string `json:"totalPrice"`
}

// QuoteLogicalQuota prices a guaranteed GPU reservation in the logical cohort
// pool: unitPrice (per GPU-hour) * guaranteedGPUs * 24h * durationDays.
func QuoteLogicalQuota(gpuModel string, rdma bool, guaranteedGPUs, durationDays int32, unitPrice, currency string) (LogicalQuotaQuote, error) {
	var out LogicalQuotaQuote
	model := strings.TrimSpace(gpuModel)
	if model == "" {
		return out, fmt.Errorf("%w: gpuModel is required", ErrInvalidRequest)
	}
	if guaranteedGPUs < 1 {
		return out, fmt.Errorf("%w: guaranteedGPUs must be >= 1, got %d", ErrInvalidRequest, guaranteedGPUs)
	}
	if durationDays < 1 || durationDays > 365 {
		return out, fmt.Errorf("%w: durationDays must be between 1 and 365, got %d", ErrInvalidRequest, durationDays)
	}
	price := strings.TrimSpace(unitPrice)
	if price == "" {
		return out, fmt.Errorf("%w: %s", ErrMissingPrice, model)
	}
	unit, err := wallet.Parse(price)
	if err != nil {
		return out, fmt.Errorf("unit price %q: %w", price, err)
	}
	if unit.Sign() <= 0 {
		return out, fmt.Errorf("%w: unit price %s must be positive", ErrMissingPrice, price)
	}
	cur := strings.ToUpper(strings.TrimSpace(currency))
	if cur == "" {
		cur = "CNY"
	}

	total := new(big.Rat).Set(unit)
	total.Mul(total, new(big.Rat).SetInt64(int64(guaranteedGPUs)))
	total.Mul(total, new(big.Rat).SetInt64(HoursPerDay))
	total.Mul(total, new(big.Rat).SetInt64(int64(durationDays)))

	return LogicalQuotaQuote{
		Currency:       cur,
		GPUModel:       model,
		RDMA:           rdma,
		GuaranteedGPUs: guaranteedGPUs,
		UnitPrice:      price,
		HoursPerDay:    int32(HoursPerDay),
		DurationDays:   durationDays,
		TotalHours:     HoursPerDay * int64(durationDays),
		TotalPrice:     wallet.Format(total),
	}, nil
}

// ComputeOverageGPUHours calculates pay-as-you-go elastic overage above a
// workspace's prepaid logical guarantee over windowHours:
//
//	overage = max(0, usedGPUHours - guaranteedGPUs * windowHours)
func ComputeOverageGPUHours(usedGPUHours string, guaranteedGPUs int32, windowHours string) (string, error) {
	if guaranteedGPUs < 0 {
		return "", fmt.Errorf("%w: guaranteedGPUs must be >= 0, got %d", ErrInvalidRequest, guaranteedGPUs)
	}
	used, ok := new(big.Rat).SetString(strings.TrimSpace(usedGPUHours))
	if !ok || used.Sign() < 0 {
		return "", fmt.Errorf("%w: invalid usedGPUHours %q", ErrInvalidRequest, usedGPUHours)
	}
	win, ok := new(big.Rat).SetString(strings.TrimSpace(windowHours))
	if !ok || win.Sign() < 0 {
		return "", fmt.Errorf("%w: invalid windowHours %q", ErrInvalidRequest, windowHours)
	}
	included := new(big.Rat).Mul(new(big.Rat).SetInt64(int64(guaranteedGPUs)), win)
	over := new(big.Rat).Sub(used, included)
	if over.Sign() <= 0 {
		return "0", nil
	}
	out := over.FloatString(4)
	for len(out) > 1 && out[len(out)-1] == '0' {
		out = out[:len(out)-1]
	}
	if out[len(out)-1] == '.' {
		out = out[:len(out)-1]
	}
	return out, nil
}
