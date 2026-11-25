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

package wallet

import (
	"errors"
	"math/big"
	"testing"
)

func TestParseAcceptsPlainDecimals(t *testing.T) {
	for _, in := range []string{"0", "0.00", "100", "100.5", "+1.25", "-1.25", "0.0033", " 42.10 "} {
		if _, err := Parse(in); err != nil {
			t.Errorf("Parse(%q) = %v, want nil", in, err)
		}
	}
}

func TestParseRejectsMalformedMoney(t *testing.T) {
	for _, in := range []string{"", " ", "1e3", "NaN", "Inf", "1/2", "1,000", "1.2.3", ".", "+", "0.0000001", "12a"} {
		if _, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) = nil error, want ErrInvalidAmount", in)
		} else if !errors.Is(err, ErrInvalidAmount) {
			t.Errorf("Parse(%q) error = %v, want ErrInvalidAmount", in, err)
		}
	}
}

func TestFormatRoundsHalfAwayFromZero(t *testing.T) {
	cases := []struct {
		rat  string
		want string
	}{
		{"100", "100.00"},
		{"100.005", "100.01"},
		{"100.004", "100.00"},
		{"0.999", "1.00"},
		{"-1.005", "-1.01"},
		{"0", "0.00"},
	}
	for _, tc := range cases {
		r, err := Parse(tc.rat)
		if err != nil {
			t.Fatal(err)
		}
		if got := Format(r); got != tc.want {
			t.Errorf("Format(%s) = %s, want %s", tc.rat, got, tc.want)
		}
	}
}

func TestFormatDownTruncates(t *testing.T) {
	r := new(big.Rat).SetFrac64(10005, 100) // 100.05
	if got := FormatDown(r); got != "100.05" {
		t.Fatalf("FormatDown(100.05) = %s", got)
	}
	r = new(big.Rat).SetFrac64(100059, 1000) // 100.059
	if got := FormatDown(r); got != "100.05" {
		t.Fatalf("FormatDown(100.059) = %s, want 100.05", got)
	}
}

func TestApplyCreditDebitRefund(t *testing.T) {
	applied := map[string]string{}
	res, applied, err := Apply("0.00", applied, Entry{ID: "credit-1", Type: Credit, Amount: "1000"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Balance != "1000.00" || res.AlreadyApplied {
		t.Fatalf("credit result = %+v", res)
	}

	res, applied, err = Apply(res.Balance, applied, Entry{ID: "order-1", Type: Debit, Amount: "250.50"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Balance != "749.50" || res.BalanceBefore != "1000.00" {
		t.Fatalf("debit result = %+v", res)
	}

	res, applied, err = Apply(res.Balance, applied, Entry{ID: "refund-1", Type: Refund, Amount: "50.25"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Balance != "799.75" {
		t.Fatalf("refund result = %+v", res)
	}
	if applied["order-1"] != "749.50" || applied["refund-1"] != "799.75" {
		t.Fatalf("applied map = %v", applied)
	}
}

func TestApplyRejectsOverdraft(t *testing.T) {
	_, _, err := Apply("10.00", nil, Entry{ID: "x", Type: Debit, Amount: "10.01"})
	if !errors.Is(err, ErrInsufficientFunds) {
		t.Fatalf("err = %v, want ErrInsufficientFunds", err)
	}
	if _, _, err := Apply("10.00", nil, Entry{ID: "x", Type: Debit, Amount: "10.00"}); err != nil {
		t.Fatalf("exact-balance debit should succeed: %v", err)
	}
}

func TestApplyIsIdempotentOnEntryID(t *testing.T) {
	applied := map[string]string{}
	res, applied, err := Apply("100.00", applied, Entry{ID: "debit-1", Type: Debit, Amount: "40"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Balance != "60.00" {
		t.Fatalf("first apply = %s", res.Balance)
	}
	res2, applied2, err := Apply(res.Balance, applied, Entry{ID: "debit-1", Type: Debit, Amount: "40"})
	if err != nil {
		t.Fatal(err)
	}
	if !res2.AlreadyApplied || res2.Balance != "60.00" {
		t.Fatalf("replay = %+v, want already-applied 60.00", res2)
	}
	if len(applied2) != 1 {
		t.Fatalf("applied map grew on replay: %v", applied2)
	}
}

func TestApplyValidatesEntry(t *testing.T) {
	cases := []Entry{
		{ID: "", Type: Credit, Amount: "1"},
		{ID: "a", Type: "hold", Amount: "1"},
		{ID: "a", Type: Credit, Amount: "0"},
		{ID: "a", Type: Credit, Amount: "-1"},
		{ID: "a", Type: Credit, Amount: "nope"},
	}
	for _, e := range cases {
		if _, _, err := Apply("100.00", nil, e); err == nil {
			t.Errorf("Apply(%+v) = nil error, want rejection", e)
		}
	}
}

func TestComputeTransfer(t *testing.T) {
	fromAfter, toAfter, err := ComputeTransfer("500.00", "25.50", "125.50")
	if err != nil {
		t.Fatalf("ComputeTransfer: %v", err)
	}
	if fromAfter != "374.50" || toAfter != "151.00" {
		t.Fatalf("got %s -> %s, want 374.50 -> 151.00", fromAfter, toAfter)
	}
	if _, _, err := ComputeTransfer("10.00", "0.00", "20.00"); !errors.Is(err, ErrInsufficientFunds) {
		t.Fatalf("expected ErrInsufficientFunds, got %v", err)
	}
}

func TestApplyDoesNotMutateCallerMap(t *testing.T) {
	applied := map[string]string{"old": "1.00"}
	_, out, err := Apply("10.00", applied, Entry{ID: "new", Type: Credit, Amount: "1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := applied["new"]; ok {
		t.Fatal("Apply mutated the caller's applied map")
	}
	if out["new"] != "11.00" {
		t.Fatalf("returned applied map = %v", out)
	}
}

func TestWalletNameIsDeterministicAndCollisionResistant(t *testing.T) {
	if got := WalletName("team-a", ""); got != "team-a" {
		t.Fatalf("workspace wallet = %q", got)
	}
	a := WalletName("team-a", "alice@acme.com")
	a2 := WalletName("team-a", "alice@acme.com")
	if a != a2 {
		t.Fatalf("not deterministic: %q vs %q", a, a2)
	}
	if a == WalletName("team-a", "alice-acme.com") {
		t.Fatalf("two distinct owners mapped to the same wallet %q", a)
	}
	if len(a) > 253 {
		t.Fatalf("wallet name too long: %d", len(a))
	}
}
