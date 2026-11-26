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
	"testing"

	"github.com/scclabs/kubeport/kubeport-cloud/pkg/wallet"
)

func TestRateTokensExactMultiTierAndClamp(t *testing.T) {
	// Input 1000 (400 cached @ 1.00, 600 uncached @ 4.00) + Output 500 (200 standard @ 16.00, 300 reasoning @ 32.00)
	// Costs:
	//   uncached input = 600 / 1e6 * 4 = 0.002400
	//   cached input   = 400 / 1e6 * 1 = 0.000400
	//   std output     = 200 / 1e6 * 16 = 0.003200
	//   reasoning      = 300 / 1e6 * 32 = 0.009600
	//   total = 0.015600
	cost, bd, err := RateTokens(TokenUsage{
		PromptTokens:      1000,
		CachedInputTokens: 400,
		CompletionTokens:  500,
		ReasoningTokens:   300,
		TotalTokens:       1500,
	}, TokenRates{
		InputPer1M:       "4.00",
		CachedInputPer1M: "1.00",
		OutputPer1M:      "16.00",
		ReasoningPer1M:   "32.00",
	})
	if err != nil {
		t.Fatalf("RateTokens: %v", err)
	}
	if cost != "0.015600" || bd.TotalCost != "0.015600" {
		t.Fatalf("cost = %q breakdown=%+v, want 0.015600", cost, bd)
	}
	if bd.UncachedInputTokens != 600 || bd.CachedInputTokens != 400 || bd.StandardOutputTokens != 200 || bd.ReasoningTokens != 300 {
		t.Fatalf("unexpected token breakdown: %+v", bd)
	}

	// Default cached rate falls back to input rate; missing reasoning rate bills all completion as output;
	// negative or overflowing cached/reasoning values clamp safely.
	cost2, bd2, err := RateTokens(TokenUsage{
		PromptTokens:      100,
		CachedInputTokens: 999,
		CompletionTokens:  50,
		ReasoningTokens:   -5,
	}, TokenRates{
		InputPer1M:  "2.00",
		OutputPer1M: "10.00",
	})
	if err != nil {
		t.Fatalf("RateTokens clamp fallback: %v", err)
	}
	// 100/1e6 * 2 + 50/1e6 * 10 = 0.000200 + 0.000500 = 0.000700
	if cost2 != "0.000700" || bd2.UncachedInputTokens != 0 || bd2.CachedInputTokens != 100 || bd2.StandardOutputTokens != 50 {
		t.Fatalf("unexpected clamped cost2=%q bd2=%+v", cost2, bd2)
	}

	// Verify 6dp micro-costs accumulate cleanly without float drift to 0.01 CNY.
	var vals []string
	for range 10 {
		c, _, err := RateTokens(TokenUsage{PromptTokens: 250000}, TokenRates{InputPer1M: "0.004"})
		if err != nil {
			t.Fatal(err)
		}
		// 250000 / 1e6 * 0.004 = 0.001000
		if c != "0.001000" {
			t.Fatalf("sub-cent 6dp = %q, want 0.001000", c)
		}
		vals = append(vals, c)
	}
	sumRat, err := SumDecimals6(vals)
	if err != nil {
		t.Fatal(err)
	}
	if got := wallet.Format(sumRat); got != "0.01" {
		t.Fatalf("10 * 0.001000 formatted 2dp = %q, want 0.01", got)
	}
}
