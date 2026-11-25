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

package pricing

import (
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/scclabs/kubeport/kubeport-cloud/pkg/wallet"
)

// Rule defines a commercial unit price in kubeport-cloud's PG/memory catalog.
type Rule struct {
	ID            string     `json:"id"`
	Metric        string     `json:"metric"`
	Cluster       string     `json:"cluster,omitempty"`
	ResourcePool  string     `json:"resourcePool,omitempty"`
	InstanceType  string     `json:"instanceType,omitempty"`
	BillingMode   string     `json:"billingMode,omitempty"`
	UnitPrice     string     `json:"unitPrice"`
	Currency      string     `json:"currency"`
	Description   string     `json:"description,omitempty"`
	EffectiveFrom *time.Time `json:"effectiveFrom,omitempty"`
	EffectiveTo   *time.Time `json:"effectiveTo,omitempty"`
	UpdatedAt     time.Time  `json:"updatedAt"`
}

// Query describes dimensions of a usage fact or reservation quote being priced.
type Query struct {
	Metric       string
	Cluster      string
	ResourcePool string
	InstanceType string
	BillingMode  string
	At           time.Time
}

// SelectRule returns the highest-specificity Rule matching q, breaking ties by ID.
func SelectRule(rules []Rule, q Query) *Rule {
	at := q.At
	if at.IsZero() {
		at = time.Now().UTC()
	}
	var best *Rule
	bestScore := -1
	for i := range rules {
		r := &rules[i]
		if r.Metric != q.Metric {
			continue
		}
		if r.EffectiveFrom != nil && at.Before(*r.EffectiveFrom) {
			continue
		}
		if r.EffectiveTo != nil && at.After(*r.EffectiveTo) {
			continue
		}
		if r.Cluster != "" && r.Cluster != q.Cluster {
			continue
		}
		if r.ResourcePool != "" && r.ResourcePool != q.ResourcePool {
			continue
		}
		if r.InstanceType != "" && r.InstanceType != "*" && r.InstanceType != q.InstanceType {
			continue
		}
		if r.BillingMode != "" && r.BillingMode != q.BillingMode {
			continue
		}
		score := ruleScore(r)
		if score > bestScore || (score == bestScore && best != nil && r.ID < best.ID) {
			cp := *r
			best = &cp
			bestScore = score
		}
	}
	return best
}

func ruleScore(r *Rule) int {
	score := 0
	if r.Cluster != "" {
		score += 4
	}
	if r.ResourcePool != "" {
		score += 3
	}
	if r.InstanceType != "" && r.InstanceType != "*" {
		score += 2
	}
	if r.BillingMode != "" {
		score++
	}
	return score
}

// RateUsage computes exact decimal quantity x unitPrice rounded half-away to 2dp.
func RateUsage(quantity, unitPrice string) (string, error) {
	q, ok := new(big.Rat).SetString(strings.TrimSpace(quantity))
	if !ok || q.Sign() < 0 {
		return "", fmt.Errorf("invalid usage quantity %q", quantity)
	}
	p, err := wallet.Parse(unitPrice)
	if err != nil {
		return "", fmt.Errorf("invalid unit price %q: %w", unitPrice, err)
	}
	if p.Sign() < 0 {
		return "", fmt.Errorf("unit price %q cannot be negative", unitPrice)
	}
	return wallet.Format(new(big.Rat).Mul(q, p)), nil
}

// RuleID constructs a deterministic rule identifier from its dimension scope.
func RuleID(metric, cluster, pool, instType, billingMode string) string {
	norm := func(s string) string {
		s = strings.TrimSpace(s)
		if s == "" {
			return "any"
		}
		return wallet.Slug(s)
	}
	return fmt.Sprintf("%s--%s--%s--%s--%s",
		norm(metric), norm(cluster), norm(pool), norm(instType), norm(billingMode))
}
