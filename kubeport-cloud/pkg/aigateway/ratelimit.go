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

package aigateway

import (
	"context"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/scclabs/kubeport/kubeport-cloud/pkg/store"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/wallet"
)

const (
	walletCacheTTL = 2 * time.Second
)

type tokenSample struct {
	at     time.Time
	tokens int64
}

type keyWindow struct {
	reqTimes     []time.Time
	tokenSamples []tokenSample
}

type cachedWalletState struct {
	suspended bool
	positive  bool
	expiresAt time.Time
}

// Limiter enforces per-key sliding-window RPM/TPM limits, monthly budgets,
// and short-TTL wallet balance admission checks without per-request DB locks.
type Limiter struct {
	mu           sync.Mutex
	windows      map[string]*keyWindow
	walletCache  map[string]cachedWalletState
	pendingSpend map[string]*big.Rat // un-flushed spend per keyID since last Flush
}

// NewLimiter creates an initialized admission and rate-limit controller.
func NewLimiter() *Limiter {
	return &Limiter{
		windows:      map[string]*keyWindow{},
		walletCache:  map[string]cachedWalletState{},
		pendingSpend: map[string]*big.Rat{},
	}
}

// InvalidateWallet clears cached balance state for (workspace, owner) so top-ups take effect immediately.
func (l *Limiter) InvalidateWallet(workspace, owner string) {
	if l == nil {
		return
	}
	key := walletCacheKey(workspace, owner)
	l.mu.Lock()
	delete(l.walletCache, key)
	l.mu.Unlock()
}

// ClearPendingSpend resets buffered un-flushed key spend once records are committed to Store.
func (l *Limiter) ClearPendingSpend() {
	if l == nil {
		return
	}
	l.mu.Lock()
	clear(l.pendingSpend)
	l.mu.Unlock()
}

// CheckAdmission validates RPM/TPM sliding windows, monthly budget, and wallet solvency.
func (l *Limiter) CheckAdmission(
	ctx context.Context,
	st store.Store,
	key *store.AIAPIKeyRecord,
	model *store.AIModelRecord,
	now time.Time,
) *GatewayError {
	if key == nil || model == nil {
		return newGatewayError(http.StatusUnauthorized, "INVALID_API_KEY", "invalid AI API key", "")
	}
	if model.BillingMode == store.AIBillingModeToken {
		if err := l.checkWalletSolvency(ctx, st, key.Workspace, key.WalletOwner, model.Currency, now); err != nil {
			return err
		}
	}
	if strings.TrimSpace(key.MonthlyBudget) != "" {
		budgetRat, err := wallet.Parse(key.MonthlyBudget)
		if err == nil && budgetRat.Sign() > 0 {
			monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
			recordedStr, sumErr := st.SumAIKeySpendSince(ctx, key.KeyID, monthStart)
			if sumErr == nil {
				totalSpend, parseErr := wallet.Parse(recordedStr)
				if parseErr != nil {
					totalSpend = new(big.Rat)
				}
				l.mu.Lock()
				if pending, ok := l.pendingSpend[key.KeyID]; ok && pending != nil {
					totalSpend.Add(totalSpend, pending)
				}
				l.mu.Unlock()
				if totalSpend.Cmp(budgetRat) >= 0 {
					return newGatewayError(http.StatusTooManyRequests, "MONTHLY_BUDGET_EXCEEDED",
						fmt.Sprintf("monthly budget %s exceeded for AI key %s", key.MonthlyBudget, key.KeyID),
						"increase monthlyBudget on the AI key or create a new key")
				}
			}
		}
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	w := l.windows[key.KeyID]
	if w == nil {
		w = &keyWindow{}
		l.windows[key.KeyID] = w
	}
	cutoff := now.Add(-time.Minute)
	pruneTimes(&w.reqTimes, cutoff)
	pruneSamples(&w.tokenSamples, cutoff)

	if key.RPMLimit > 0 && int64(len(w.reqTimes)) >= key.RPMLimit {
		return newGatewayError(http.StatusTooManyRequests, "RATE_LIMIT_EXCEEDED",
			fmt.Sprintf("requests per minute limit (%d) exceeded", key.RPMLimit),
			"retry after backoff or raise rpmLimit on the AI key")
	}
	if key.TPMLimit > 0 {
		var usedTokens int64
		for _, s := range w.tokenSamples {
			usedTokens += s.tokens
		}
		if usedTokens >= key.TPMLimit {
			return newGatewayError(http.StatusTooManyRequests, "TPM_LIMIT_EXCEEDED",
				fmt.Sprintf("tokens per minute limit (%d) exceeded", key.TPMLimit),
				"retry after backoff or raise tpmLimit on the AI key")
		}
	}
	w.reqTimes = append(w.reqTimes, now)
	return nil
}

// RecordTokens adds consumed tokens and optional un-flushed spend into the key's counters.
func (l *Limiter) RecordTokens(keyID string, tokens int64, cost6dp string, now time.Time) {
	if l == nil || keyID == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if tokens > 0 {
		w := l.windows[keyID]
		if w == nil {
			w = &keyWindow{}
			l.windows[keyID] = w
		}
		w.tokenSamples = append(w.tokenSamples, tokenSample{at: now, tokens: tokens})
	}
	if strings.TrimSpace(cost6dp) != "" {
		if r, err := wallet.Parse(cost6dp); err == nil && r.Sign() > 0 {
			cur := l.pendingSpend[keyID]
			if cur == nil {
				cur = new(big.Rat)
				l.pendingSpend[keyID] = cur
			}
			cur.Add(cur, r)
		}
	}
}

func (l *Limiter) checkWalletSolvency(ctx context.Context, st store.Store, workspace, owner, currency string, now time.Time) *GatewayError {
	cacheKey := walletCacheKey(workspace, owner)
	l.mu.Lock()
	cached, ok := l.walletCache[cacheKey]
	l.mu.Unlock()
	if !ok || now.After(cached.expiresAt) {
		w, err := st.EnsureWallet(ctx, workspace, owner, currency)
		if err != nil {
			return newGatewayError(http.StatusServiceUnavailable, "WALLET_UNAVAILABLE", err.Error(), "")
		}
		r, parseErr := wallet.Parse(w.Balance)
		pos := parseErr == nil && r.Sign() > 0
		cached = cachedWalletState{
			suspended: w.Suspended,
			positive:  pos,
			expiresAt: now.Add(walletCacheTTL),
		}
		l.mu.Lock()
		l.walletCache[cacheKey] = cached
		l.mu.Unlock()
	}
	if cached.suspended {
		return newGatewayError(http.StatusPaymentRequired, "WALLET_SUSPENDED",
			"target wallet is suspended", "unsuspend or top up the workspace wallet")
	}
	if !cached.positive {
		return newGatewayError(http.StatusPaymentRequired, "INSUFFICIENT_BALANCE",
			"insufficient wallet balance for token billing", "top up the workspace wallet or member sub-wallet")
	}
	return nil
}

func walletCacheKey(workspace, owner string) string {
	return workspace + "\x00" + owner
}

func pruneTimes(ts *[]time.Time, cutoff time.Time) {
	s := *ts
	idx := 0
	for idx < len(s) && s[idx].Before(cutoff) {
		idx++
	}
	if idx > 0 {
		*ts = append([]time.Time(nil), s[idx:]...)
	}
}

func pruneSamples(samples *[]tokenSample, cutoff time.Time) {
	s := *samples
	idx := 0
	for idx < len(s) && s[idx].at.Before(cutoff) {
		idx++
	}
	if idx > 0 {
		*samples = append([]tokenSample(nil), s[idx:]...)
	}
}
