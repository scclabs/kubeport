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

	"github.com/scclabs/kubeport/kubeport-cloud/pkg/wallet"
)

// AI Gateway Token metering metric constants (per 1M tokens).
const (
	MetricAIInputToken1M       = "ai-input-1m-tokens"
	MetricAICachedInputToken1M = "ai-cached-input-1m-tokens"
	MetricAIOutputToken1M      = "ai-output-1m-tokens"
	MetricAIReasoningToken1M   = "ai-reasoning-1m-tokens"
)

var oneMillion = big.NewRat(1_000_000, 1)

// TokenUsage captures normalized LLM request token counts.
type TokenUsage struct {
	PromptTokens      int64 `json:"promptTokens"`
	CachedInputTokens int64 `json:"cachedInputTokens"`
	CompletionTokens  int64 `json:"completionTokens"`
	ReasoningTokens   int64 `json:"reasoningTokens"`
	TotalTokens       int64 `json:"totalTokens"`
}

// TokenRates holds decimal prices per 1M tokens for each token class.
type TokenRates struct {
	InputPer1M       string `json:"inputPricePer1M,omitempty"`
	CachedInputPer1M string `json:"cachedInputPricePer1M,omitempty"`
	OutputPer1M      string `json:"outputPricePer1M,omitempty"`
	ReasoningPer1M   string `json:"reasoningPricePer1M,omitempty"`
}

// TokenCostBreakdown details exact per-tier token quantities and 6dp costs.
type TokenCostBreakdown struct {
	UncachedInputTokens  int64  `json:"uncachedInputTokens"`
	CachedInputTokens    int64  `json:"cachedInputTokens"`
	StandardOutputTokens int64  `json:"standardOutputTokens"`
	ReasoningTokens      int64  `json:"reasoningTokens"`
	InputCost            string `json:"inputCost"`
	CachedInputCost      string `json:"cachedInputCost"`
	OutputCost           string `json:"outputCost"`
	ReasoningCost        string `json:"reasoningCost"`
	TotalCost            string `json:"totalCost"`
}

// RateTokens calculates exact token cost using big.Rat and formats to 6 decimal places.
func RateTokens(usage TokenUsage, rates TokenRates) (cost6dp string, breakdown TokenCostBreakdown, err error) {
	prompt := max(int64(0), usage.PromptTokens)
	cached := min(max(int64(0), usage.CachedInputTokens), prompt)
	uncachedInput := prompt - cached

	completion := max(int64(0), usage.CompletionTokens)
	reasoning := min(max(int64(0), usage.ReasoningTokens), completion)

	cachedRateRaw := strings.TrimSpace(rates.CachedInputPer1M)
	if cachedRateRaw == "" {
		cachedRateRaw = rates.InputPer1M
	}

	inRate, err := parseNonNegRate(rates.InputPer1M, "input")
	if err != nil {
		return "", TokenCostBreakdown{}, err
	}
	cachedRate, err := parseNonNegRate(cachedRateRaw, "cachedInput")
	if err != nil {
		return "", TokenCostBreakdown{}, err
	}
	outRate, err := parseNonNegRate(rates.OutputPer1M, "output")
	if err != nil {
		return "", TokenCostBreakdown{}, err
	}

	var standardOut, reasoningBilled int64
	reasoningRate := new(big.Rat)
	if strings.TrimSpace(rates.ReasoningPer1M) != "" {
		reasoningRate, err = parseNonNegRate(rates.ReasoningPer1M, "reasoning")
		if err != nil {
			return "", TokenCostBreakdown{}, err
		}
		reasoningBilled = reasoning
		standardOut = completion - reasoning
	} else {
		standardOut = completion
		reasoningBilled = 0
	}

	inCost := tokenTierCost(uncachedInput, inRate)
	cachedCost := tokenTierCost(cached, cachedRate)
	outCost := tokenTierCost(standardOut, outRate)
	reasonCost := tokenTierCost(reasoningBilled, reasoningRate)

	total := new(big.Rat).Add(inCost, cachedCost)
	total.Add(total, outCost)
	total.Add(total, reasonCost)

	total6 := FormatRat6(total)
	breakdown = TokenCostBreakdown{
		UncachedInputTokens:  uncachedInput,
		CachedInputTokens:    cached,
		StandardOutputTokens: standardOut,
		ReasoningTokens:      reasoningBilled,
		InputCost:            FormatRat6(inCost),
		CachedInputCost:      FormatRat6(cachedCost),
		OutputCost:           FormatRat6(outCost),
		ReasoningCost:        FormatRat6(reasonCost),
		TotalCost:            total6,
	}
	return total6, breakdown, nil
}

func parseNonNegRate(raw, field string) (*big.Rat, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return new(big.Rat), nil
	}
	r, err := wallet.Parse(s)
	if err != nil {
		return nil, fmt.Errorf("invalid %s token price %q: %w", field, raw, err)
	}
	if r.Sign() < 0 {
		return nil, fmt.Errorf("%s token price %q cannot be negative", field, raw)
	}
	return r, nil
}

func tokenTierCost(tokens int64, per1M *big.Rat) *big.Rat {
	if tokens <= 0 || per1M == nil || per1M.Sign() == 0 {
		return new(big.Rat)
	}
	q := new(big.Rat).Quo(big.NewRat(tokens, 1), oneMillion)
	return new(big.Rat).Mul(q, per1M)
}

// FormatRat6 formats a rational amount to 6 decimal places using half-away-from-zero rounding.
func FormatRat6(r *big.Rat) string {
	if r == nil {
		return "0.000000"
	}
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(6), nil)
	x := new(big.Rat).Mul(r, new(big.Rat).SetInt(scale))
	n, d := x.Num(), x.Denom()
	q, rem := new(big.Int).QuoRem(n, d, new(big.Int))
	twice := new(big.Int).Abs(rem)
	twice.Lsh(twice, 1)
	if twice.Cmp(d) >= 0 {
		if n.Sign() < 0 {
			q.Sub(q, big.NewInt(1))
		} else {
			q.Add(q, big.NewInt(1))
		}
	}
	neg := q.Sign() < 0
	digits := new(big.Int).Abs(q).String()
	for len(digits) <= 6 {
		digits = "0" + digits
	}
	out := digits[:len(digits)-6] + "." + digits[len(digits)-6:]
	if neg && strings.Trim(out, "0.") != "" {
		out = "-" + out
	}
	return out
}

// SumDecimals6 sums decimal strings (up to 6dp) as an exact *big.Rat.
func SumDecimals6(vals []string) (*big.Rat, error) {
	sum := new(big.Rat)
	for _, raw := range vals {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		r, err := wallet.Parse(s)
		if err != nil {
			return nil, fmt.Errorf("parse cost %q: %w", raw, err)
		}
		sum.Add(sum, r)
	}
	return sum, nil
}
