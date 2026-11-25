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

// Package wallet implements the exact-decimal arithmetic and idempotent ledger
// rules behind WorkspaceWallet. It is pure: no cluster access, no I/O.
//
// Money is never a float. A balance is a decimal string parsed into big.Rat,
// which is exact for every value a price list can contain; formatting to two
// fraction digits happens once, at the boundary. That matters because a
// per-GPU-hour price such as 0.0033 multiplied by thousands of GPU-hours
// accumulates float error large enough to disagree with an invoice.
package wallet

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// Entry kinds mirror WorkspaceWallet's WalletTransaction types.
const (
	Credit = "credit"
	Debit  = "debit"
	Refund = "refund"
)

// ErrInsufficientFunds means a debit would take the balance below zero.
var ErrInsufficientFunds = errors.New("insufficient wallet balance")

// ErrInvalidAmount means the input is not a plain non-negative decimal.
var ErrInvalidAmount = errors.New("invalid money amount")

// DebitAllowingZero subtracts e.Amount from balance; for postpaid usage charges it
// floors at 0.00 only when allowOverdraft is true? No: if allowOverdraft is true,
// postpaid billing may drive balance to 0.00 or negative to reflect consumed overdraft.
// Use Apply for prepaid checks that reject overdraft.
func ApplyUsageDebit(balance string, amount string) (before, after string, err error) {
	cur, err := Parse(balance)
	if err != nil {
		return balance, balance, fmt.Errorf("wallet balance: %w", err)
	}
	amt, err := Parse(amount)
	if err != nil {
		return balance, balance, fmt.Errorf("usage debit amount: %w", err)
	}
	if amt.Sign() <= 0 {
		return Format(cur), Format(cur), nil
	}
	next := newRat(cur)
	next.Sub(next, amt)
	return Format(cur), Format(next), nil
}

// ComputeTransfer computes the resulting balances of moving amount from a
// source wallet to a destination member sub-wallet without allowing overdraft.
func ComputeTransfer(fromBalance, toBalance, amount string) (fromAfter, toAfter string, err error) {
	amt, err := Parse(amount)
	if err != nil {
		return "", "", fmt.Errorf("transfer amount: %w", err)
	}
	if amt.Sign() <= 0 {
		return "", "", fmt.Errorf("%w: transfer amount must be positive", ErrInvalidAmount)
	}
	fromCur, err := Parse(fromBalance)
	if err != nil {
		return "", "", fmt.Errorf("source wallet balance: %w", err)
	}
	if fromCur.Cmp(amt) < 0 {
		return "", "", fmt.Errorf("%w: balance %s < transfer %s", ErrInsufficientFunds, Format(fromCur), Format(amt))
	}
	toCur, err := Parse(toBalance)
	if err != nil {
		return "", "", fmt.Errorf("target wallet balance: %w", err)
	}
	return Format(new(bigRat).Sub(fromCur, amt)), Format(new(bigRat).Add(toCur, amt)), nil
}

// Entry is one requested balance change. Amount is always positive; Type
// decides the sign.
type Entry struct {
	ID     string
	Type   string
	Amount string
}

// ApplyResult describes what Apply did.
type ApplyResult struct {
	// Balance is the resulting balance, formatted with two fraction digits.
	Balance string
	// BalanceBefore is the balance before the entry.
	BalanceBefore string
	// AlreadyApplied reports that Entry.ID was found in applied, so nothing
	// changed. This is what makes a retried debit safe.
	AlreadyApplied bool
}

// Apply computes the balance after entry against a balance and the set of
// already-applied entry IDs.
//
// The applied map is stored on the wallet object itself (as an annotation) and
// read and written under one resourceVersion check, so the "have I already
// charged this?" test and the balance update are atomic. Callers must persist
// both the returned balance and the applied map.
func Apply(balance string, applied map[string]string, e Entry) (ApplyResult, map[string]string, error) {
	res := ApplyResult{BalanceBefore: balance, Balance: balance}
	if strings.TrimSpace(e.ID) == "" {
		return res, applied, fmt.Errorf("%w: entry id is required", ErrInvalidAmount)
	}
	if after, ok := applied[e.ID]; ok {
		res.Balance = after
		res.AlreadyApplied = true
		return res, applied, nil
	}

	cur, err := Parse(balance)
	if err != nil {
		return res, applied, fmt.Errorf("wallet balance: %w", err)
	}
	amt, err := Parse(e.Amount)
	if err != nil {
		return res, applied, fmt.Errorf("entry amount: %w", err)
	}
	if amt.Sign() <= 0 {
		return res, applied, fmt.Errorf("%w: amount must be positive", ErrInvalidAmount)
	}

	next := newRat(cur)
	switch e.Type {
	case Credit, Refund:
		next.Add(next, amt)
	case Debit:
		if cur.Cmp(amt) < 0 {
			return res, applied, fmt.Errorf("%w: balance %s < debit %s", ErrInsufficientFunds, Format(cur), Format(amt))
		}
		next.Sub(next, amt)
	default:
		return res, applied, fmt.Errorf("%w: unknown entry type %q", ErrInvalidAmount, e.Type)
	}

	res.Balance = Format(next)
	out := make(map[string]string, len(applied)+1)
	for k, v := range applied {
		out[k] = v
	}
	out[e.ID] = res.Balance
	return res, out, nil
}

// DecodeApplied parses the applied-entry annotation. A missing or malformed
// value yields an empty map instead of an error: the annotation and the
// balance are written together, so a corrupt annotation is already the worse
// problem, and treating it as "nothing applied" would be the unsafe direction.
// Callers that must fail closed (a refund) should verify the ledger entry
// exists as well.
func DecodeApplied(raw string) map[string]string {
	out := map[string]string{}
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return out
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return map[string]string{}
	}
	if out == nil {
		return map[string]string{}
	}
	return out
}

// EncodeApplied renders the applied-entry map for storage on the wallet.
// encoding/json sorts map keys, so the same state always produces the same
// bytes and an unchanged map never looks like a spec change.
func EncodeApplied(applied map[string]string) string {
	if len(applied) == 0 {
		return "{}"
	}
	b, err := json.Marshal(applied)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// WalletName returns the deterministic object name for a workspace or member
// wallet. The member suffix carries a hash of the full identity so two logins
// that slug to the same prefix (alice@acme.com and alice-acme.com) never share
// a wallet.
func WalletName(workspace, owner string) string {
	workspace = strings.TrimSpace(workspace)
	owner = strings.TrimSpace(owner)
	if owner == "" {
		return workspace
	}
	slug := Slug(owner)
	if len(slug) > 40 {
		slug = strings.Trim(slug[:40], "-")
	}
	sum := sha256.Sum256([]byte(owner))
	return workspace + "--" + slug + "-" + hex.EncodeToString(sum[:4])
}

// Slug lowercases s and replaces every run of non-alphanumeric characters with
// a single dash, which is the shape a Kubernetes object name needs.
func Slug(s string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			lastDash = false
			continue
		}
		if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

func newRat(r *bigRat) *bigRat {
	out := new(bigRat)
	out.Set(r)
	return out
}
