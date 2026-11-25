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

package poolorder

import (
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/api/resource"

	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/pkg/wallet"
)

// HoursPerDay is the billable hours in one reservation day.
const HoursPerDay int64 = 24

var (
	// ErrNotWholeNode rejects a sliced flavor: a resource group reserves whole
	// nodes, so billing a half node while occupying a whole one is never right.
	ErrNotWholeNode = errors.New("instance type is not a whole-node flavor")
	// ErrMissingPrice means the platform has not priced the flavor yet.
	ErrMissingPrice = errors.New("instance type has no reference price")
	// ErrUnsupportedMetric means the flavor is priced per something a node
	// reservation cannot bill (storage GiB, registry GiB, ...).
	ErrUnsupportedMetric = errors.New("unsupported pricing metric for a node reservation")
	// ErrInvalidRequest covers an out-of-range node count or duration.
	ErrInvalidRequest = errors.New("invalid reservation request")
)

// Quote is the frozen price breakdown of a reservation.
type Quote struct {
	Currency     string `json:"currency"`
	Metric       string `json:"metric"`
	UnitPrice    string `json:"unitPrice"`
	UnitsPerNode string `json:"unitsPerNode"`
	HoursPerDay  int32  `json:"hoursPerDay"`
	DurationDays int32  `json:"durationDays"`
	NodeCount    int32  `json:"nodeCount"`
	TotalPrice   string `json:"totalPrice"`
	// TotalHours is durationDays * 24, kept for prorating refunds.
	TotalHours int64 `json:"totalHours"`
}

// QuoteFor computes a price for nodeCount whole nodes of flavor it for the
// requested number of days.
//
// The formula is unitPrice x unitsPerNode x 24 x durationDays x nodeCount. The
// per-node metric comes from InstanceType.spec.referencePrice.metric:
// gpu-hour bills each GPU, cpu-hour and cpu-core-hour bill each core, and
// memory-gib-hour bills GiB of RAM. A per-pool override, when configured, wins
// over the flavor's list price.
func QuoteFor(it *workspacev1alpha1.InstanceType, poolName string, nodeCount, durationDays int32) (Quote, error) {
	var q Quote
	if err := ValidateRequest(nodeCount, durationDays); err != nil {
		return q, err
	}
	if it == nil {
		return q, fmt.Errorf("%w: instance type is required", ErrInvalidRequest)
	}
	if !it.Spec.IsResourceSpec {
		return q, fmt.Errorf("%w: %s is a sliced flavor; choose the whole-node flavor (isResourceSpec=true)", ErrNotWholeNode, it.Name)
	}
	ref := it.Spec.ReferencePrice
	if ref == nil || strings.TrimSpace(ref.UnitPrice) == "" {
		return q, fmt.Errorf("%w: %s; a platform administrator must set spec.referencePrice before the flavor can be purchased", ErrMissingPrice, it.Name)
	}

	price := strings.TrimSpace(ref.UnitPrice)
	if poolName != "" {
		if override := strings.TrimSpace(ref.PoolOverrides[poolName]); override != "" {
			price = override
		}
	}
	unit, err := wallet.Parse(price)
	if err != nil {
		return q, fmt.Errorf("instance type %s referencePrice: %w", it.Name, err)
	}
	if unit.Sign() <= 0 {
		return q, fmt.Errorf("%w: unit price %s must be positive", ErrMissingPrice, price)
	}

	metric := strings.TrimSpace(ref.Metric)
	var units int64
	switch metric {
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
		return q, fmt.Errorf("%w: %q", ErrUnsupportedMetric, metric)
	}
	if units <= 0 {
		return q, fmt.Errorf("%w: billable units must be positive", ErrInvalidRequest)
	}

	currency := strings.ToUpper(strings.TrimSpace(ref.Currency))
	if currency == "" {
		currency = "CNY"
	}
	total := new(big.Rat).Set(unit)
	total.Mul(total, new(big.Rat).SetInt64(units))
	total.Mul(total, new(big.Rat).SetInt64(HoursPerDay))
	total.Mul(total, new(big.Rat).SetInt64(int64(durationDays)))
	total.Mul(total, new(big.Rat).SetInt64(int64(nodeCount)))

	return Quote{
		Currency:     currency,
		Metric:       metric,
		UnitPrice:    price,
		UnitsPerNode: strconv.FormatInt(units, 10),
		HoursPerDay:  int32(HoursPerDay),
		DurationDays: durationDays,
		NodeCount:    nodeCount,
		TotalPrice:   wallet.Format(total),
		TotalHours:   HoursPerDay * int64(durationDays),
	}, nil
}

// ValidateRequest enforces the commercial bounds shared by quoting and order
// creation.
func ValidateRequest(nodeCount, durationDays int32) error {
	if nodeCount < 1 || nodeCount > 64 {
		return fmt.Errorf("%w: nodeCount must be between 1 and 64, got %d", ErrInvalidRequest, nodeCount)
	}
	if durationDays < 1 || durationDays > 365 {
		return fmt.Errorf("%w: durationDays must be between 1 and 365, got %d", ErrInvalidRequest, durationDays)
	}
	return nil
}

// ProratedRefund returns the unused portion of a prepaid reservation, rounded
// down to the cent. Cancelling before the reservation starts refunds the full
// amount; cancelling after it started refunds only whole remaining hours.
func ProratedRefund(total string, totalHours, remainingHours int64) (string, error) {
	if totalHours <= 0 {
		return "", fmt.Errorf("%w: total hours must be positive", ErrInvalidRequest)
	}
	if remainingHours <= 0 {
		return "0.00", nil
	}
	if remainingHours >= totalHours {
		return wallet.Format(mustParse(total)), nil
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

func mustParse(s string) *big.Rat {
	r, err := wallet.Parse(s)
	if err != nil {
		return new(big.Rat)
	}
	return r
}

// MemoryGiB converts an InstanceType memory string ("512Gi", "68719476736")
// into whole GiB, rounding a fractional result up so a node is never billed as
// smaller than it is.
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
		return 0, fmt.Errorf("%w: memory must be positive", ErrInvalidRequest)
	}
	gib := q.Value() / (1 << 30)
	if q.Value()%(1<<30) != 0 {
		gib++
	}
	if gib < 1 {
		gib = 1
	}
	return gib, nil
}
