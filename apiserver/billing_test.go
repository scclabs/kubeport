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

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/rest"

	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
)

const (
	billingAdminSecret  = "kp_sk_test_billing_admin"
	billingOwnerSecret  = "kp_sk_test_billing_owner"
	billingMemberSecret = "kp_sk_test_billing_member"
)

// newBillingFixture builds a server whose control-plane client is a fake holding
// one workspace (alice owner, bob member) and one purchasable flavor.
func newBillingFixture(t *testing.T) (dyn *dynfake.FakeDynamicClient, srv *httptest.Server) {
	t.Helper()
	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "root", KeyID: "admin", Groups: []string{identity.GroupPlatformAdmin}}, Hash: identity.HashToken(billingAdminSecret)},
		{Principal: identity.Principal{User: "alice@acme", KeyID: "owner", Workspaces: []string{"team-a"}}, Hash: identity.HashToken(billingOwnerSecret)},
		{Principal: identity.Principal{User: "bob@acme", KeyID: "member", Workspaces: []string{"team-a"}}, Hash: identity.HashToken(billingMemberSecret)},
	})
	s, err := New(Config{
		ClusterName: "gpu-bj-1",
		LocalConfig: &rest.Config{Host: "http://127.0.0.1:1"},
		KeysFile:    keysPath,
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })

	sch := runtime.NewScheme()
	if err := workspacev1alpha1.AddToScheme(sch); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	gpu := int32(8)
	one := "1.00"
	ws := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "team-a"},
		Spec: workspacev1alpha1.WorkspaceSpec{
			DisplayName: "Team A",
			Members: []workspacev1alpha1.WorkspaceMember{
				{Name: "alice@acme", Role: "owner"},
				{Name: "bob@acme", Role: "member"},
			},
		},
	}
	flavor := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "h100-8"},
		Spec: workspacev1alpha1.InstanceTypeSpec{
			CPU:            64,
			Memory:         "512Gi",
			GPU:            &gpu,
			GPUType:        "H100",
			IsResourceSpec: true,
			ReferencePrice: &workspacev1alpha1.InstanceTypeReferencePrice{
				Currency:  "CNY",
				Metric:    "gpu-hour",
				UnitPrice: one,
			},
		},
	}
	dyn = dynfake.NewSimpleDynamicClient(sch, ws, flavor)
	s.localDyn = dyn
	return dyn, newTestHTTPServer(t, s)
}

func doJSON(t *testing.T, srv *httptest.Server, method, path, secret string, body any, headers map[string]string) (status int, out map[string]any, raw []byte) {
	t.Helper()
	var rdr io.Reader = http.NoBody
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, srv.URL+path, rdr)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ = io.ReadAll(resp.Body)
	out = map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out, raw
}

func walletBalance(t *testing.T, out map[string]any) string {
	t.Helper()
	spec, _ := out["spec"].(map[string]any)
	if spec == nil {
		t.Fatalf("response has no spec: %v", out)
	}
	return asString(spec["balance"])
}

func TestWalletCreditIsPlatformAdminOnlyAndIdempotent(t *testing.T) {
	_, srv := newBillingFixture(t)

	path := "/v1/workspaces/team-a/wallet:credit"
	body := map[string]any{"amount": "1000.00", "reason": "initial funding"}

	// A workspace owner cannot fund their own wallet.
	if status, _, raw := doJSON(t, srv, http.MethodPost, path, billingOwnerSecret, body, nil); status != http.StatusForbidden {
		t.Fatalf("owner credit: status = %d, want 403 (body=%s)", status, raw)
	}

	// A platform administrator can.
	status, out, raw := doJSON(t, srv, http.MethodPost, path, billingAdminSecret, body, map[string]string{"Idempotency-Key": "fund-1"})
	if status != http.StatusOK {
		t.Fatalf("admin credit: status = %d, want 200 (body=%s)", status, raw)
	}
	wallet, _ := out["wallet"].(map[string]any)
	if got := walletBalance(t, wallet); got != "1000.00" {
		t.Fatalf("balance after credit = %q, want 1000.00", got)
	}

	// Replaying the same key must not add money twice.
	status, out, raw = doJSON(t, srv, http.MethodPost, path, billingAdminSecret, body, map[string]string{"Idempotency-Key": "fund-1"})
	if status != http.StatusOK {
		t.Fatalf("replay: status = %d (body=%s)", status, raw)
	}
	if got := walletBalance(t, out["wallet"].(map[string]any)); got != "1000.00" {
		t.Fatalf("balance after replay = %q, want 1000.00", got)
	}

	// A different key with the same amount does credit again.
	status, out, raw = doJSON(t, srv, http.MethodPost, path, billingAdminSecret, body, map[string]string{"Idempotency-Key": "fund-2"})
	if status != http.StatusOK {
		t.Fatalf("second credit: status = %d (body=%s)", status, raw)
	}
	if got := walletBalance(t, out["wallet"].(map[string]any)); got != "2000.00" {
		t.Fatalf("balance after second credit = %q, want 2000.00", got)
	}
}

func TestWalletDebitRefusesOverdraw(t *testing.T) {
	_, srv := newBillingFixture(t)
	_, _, _ = doJSON(t, srv, http.MethodPost, "/v1/workspaces/team-a/wallet:credit", billingAdminSecret,
		map[string]any{"amount": "10.00"}, nil)

	status, out, raw := doJSON(t, srv, http.MethodPost, "/v1/workspaces/team-a/wallet:debit", billingAdminSecret,
		map[string]any{"amount": "11.00"}, nil)
	if status != http.StatusPaymentRequired {
		t.Fatalf("debit past zero: status = %d, want 402 (body=%s)", status, raw)
	}
	if asString(out["code"]) != "INSUFFICIENT_FUNDS" {
		t.Fatalf("code = %q, want INSUFFICIENT_FUNDS", asString(out["code"]))
	}
}

func TestWalletSetAdjustsByTheDifference(t *testing.T) {
	dyn, srv := newBillingFixture(t)
	_, _, _ = doJSON(t, srv, http.MethodPost, "/v1/workspaces/team-a/wallet:credit", billingAdminSecret,
		map[string]any{"amount": "50.00"}, nil)

	status, out, raw := doJSON(t, srv, http.MethodPost, "/v1/workspaces/team-a/wallet:set", billingAdminSecret,
		map[string]any{"amount": "20.00", "reason": "correction"}, nil)
	if status != http.StatusOK {
		t.Fatalf("set: status = %d (body=%s)", status, raw)
	}
	if got := walletBalance(t, out["wallet"].(map[string]any)); got != "20.00" {
		t.Fatalf("balance after set = %q, want 20.00", got)
	}

	// The ledger keeps both movements, so the audit trail still explains the balance.
	list, err := dyn.Resource(billingGVR(t, "wallettransactions")).List(t.Context(), metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 2 {
		t.Fatalf("ledger entries = %d, want 2", len(list.Items))
	}
}

func TestMemberWalletVisibility(t *testing.T) {
	_, srv := newBillingFixture(t)

	// Fund bob's own wallet.
	status, _, raw := doJSON(t, srv, http.MethodPost, "/v1/workspaces/team-a/wallet:credit", billingAdminSecret,
		map[string]any{"amount": "100.00", "member": "bob@acme"}, nil)
	if status != http.StatusOK {
		t.Fatalf("credit member wallet: status = %d (body=%s)", status, raw)
	}

	// bob may read it.
	bobWallet := "/v1/workspaces/team-a/wallets/bob@acme"
	if status, out, raw := doJSON(t, srv, http.MethodGet, bobWallet, billingMemberSecret, nil, nil); status != http.StatusOK {
		t.Fatalf("bob read own wallet: status = %d (body=%s)", status, raw)
	} else if got := walletBalance(t, out); got != "100.00" {
		t.Fatalf("bob balance = %q, want 100.00", got)
	}

	// alice (owner) cannot see bob's private balance.
	if status, _, _ := doJSON(t, srv, http.MethodGet, bobWallet, billingOwnerSecret, nil, nil); status != http.StatusForbidden {
		t.Fatalf("owner read member wallet: status = %d, want 403", status)
	}
}

func TestWorkspaceAdminBuysResourceGroupWithWorkspaceWallet(t *testing.T) {
	dyn, srv := newBillingFixture(t)
	_, _, _ = doJSON(t, srv, http.MethodPost, "/v1/workspaces/team-a/wallet:credit", billingAdminSecret,
		map[string]any{"amount": "1000.00"}, nil)

	quotePath := "/v1/workspaces/team-a/resourcePoolOrders:quote"
	req := map[string]any{"instanceType": "h100-8", "nodeCount": 1, "durationDays": 2, "payer": "workspace"}
	status, out, raw := doJSON(t, srv, http.MethodPost, quotePath, billingOwnerSecret, req, nil)
	if status != http.StatusOK {
		t.Fatalf("quote: status = %d (body=%s)", status, raw)
	}
	q, _ := out["quote"].(map[string]any)
	if asString(q["totalPrice"]) != "384.00" {
		t.Fatalf("quote total = %q, want 384.00 (%v)", asString(q["totalPrice"]), q)
	}
	if out["sufficient"] != true {
		t.Fatalf("sufficient = %v, want true", out["sufficient"])
	}

	status, out, raw = doJSON(t, srv, http.MethodPost, "/v1/workspaces/team-a/resourcePoolOrders", billingOwnerSecret, req, nil)
	if status != http.StatusCreated {
		t.Fatalf("create order: status = %d (body=%s)", status, raw)
	}
	order, _ := out["order"].(map[string]any)
	if order == nil || order["kind"] != "ResourcePoolOrder" {
		t.Fatalf("order = %v", order)
	}
	if got := walletBalance(t, out["wallet"].(map[string]any)); got != "616.00" {
		t.Fatalf("balance after purchase = %q, want 616.00", got)
	}

	// The order carries the frozen quote and the intended payer.
	spec, _ := order["spec"].(map[string]any)
	if asString(spec["workspace"]) != "team-a" || asString(spec["instanceType"]) != "h100-8" {
		t.Fatalf("order spec = %v", spec)
	}
	if asString(spec["requestedBy"]) != "alice@acme" {
		t.Fatalf("requestedBy = %q, want alice@acme", asString(spec["requestedBy"]))
	}

	// A plain member cannot spend the workspace's money.
	status, _, raw = doJSON(t, srv, http.MethodPost, "/v1/workspaces/team-a/resourcePoolOrders", billingMemberSecret, req, nil)
	if status != http.StatusForbidden {
		t.Fatalf("member workspace-payer: status = %d, want 403 (body=%s)", status, raw)
	}

	// But a member can spend their own funded wallet.
	_, _, _ = doJSON(t, srv, http.MethodPost, "/v1/workspaces/team-a/wallet:credit", billingAdminSecret,
		map[string]any{"amount": "500.00", "member": "bob@acme"}, nil)
	status, out, raw = doJSON(t, srv, http.MethodPost, "/v1/workspaces/team-a/resourcePoolOrders", billingMemberSecret,
		map[string]any{"instanceType": "h100-8", "nodeCount": 1, "durationDays": 1, "payer": "member"}, nil)
	if status != http.StatusCreated {
		t.Fatalf("member own-wallet order: status = %d (body=%s)", status, raw)
	}
	if got := walletBalance(t, out["wallet"].(map[string]any)); got != "308.00" {
		t.Fatalf("bob balance after purchase = %q, want 308.00", got)
	}

	// Both orders are visible to the owner.
	status, out, raw = doJSON(t, srv, http.MethodGet, "/v1/workspaces/team-a/resourcePoolOrders", billingOwnerSecret, nil, nil)
	if status != http.StatusOK {
		t.Fatalf("list orders: status = %d (body=%s)", status, raw)
	}
	if n, _ := out["total"].(float64); n != 2 {
		t.Fatalf("order total = %v, want 2", out["total"])
	}

	// bob sees only his own order.
	_, out, _ = doJSON(t, srv, http.MethodGet, "/v1/workspaces/team-a/resourcePoolOrders", billingMemberSecret, nil, nil)
	if n, _ := out["total"].(float64); n != 1 {
		t.Fatalf("bob order total = %v, want 1", out["total"])
	}

	// The purchase wrote exactly one debit to the ledger.
	entries, err := dyn.Resource(billingGVR(t, "wallettransactions")).List(t.Context(), metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	debits := 0
	for i := range entries.Items {
		typ, _, _ := unstructured.NestedString(entries.Items[i].Object, "spec", "type")
		if typ == "debit" {
			debits++
		}
	}
	if debits != 2 {
		t.Fatalf("debit entries = %d, want 2", debits)
	}
}

func TestPoolOrderRejectsInsufficientFunds(t *testing.T) {
	_, srv := newBillingFixture(t)
	_, _, _ = doJSON(t, srv, http.MethodPost, "/v1/workspaces/team-a/wallet:credit", billingAdminSecret,
		map[string]any{"amount": "10.00"}, nil)

	status, out, raw := doJSON(t, srv, http.MethodPost, "/v1/workspaces/team-a/resourcePoolOrders", billingOwnerSecret,
		map[string]any{"instanceType": "h100-8", "nodeCount": 1, "durationDays": 2, "payer": "workspace"}, nil)
	if status != http.StatusPaymentRequired {
		t.Fatalf("status = %d, want 402 (body=%s)", status, raw)
	}
	if asString(out["code"]) != "INSUFFICIENT_FUNDS" {
		t.Fatalf("code = %q", asString(out["code"]))
	}
}

func TestPoolOrderCancelIsAcceptedOnce(t *testing.T) {
	_, srv := newBillingFixture(t)
	_, _, _ = doJSON(t, srv, http.MethodPost, "/v1/workspaces/team-a/wallet:credit", billingAdminSecret,
		map[string]any{"amount": "1000.00"}, nil)
	_, out, _ := doJSON(t, srv, http.MethodPost, "/v1/workspaces/team-a/resourcePoolOrders", billingOwnerSecret,
		map[string]any{"instanceType": "h100-8", "nodeCount": 1, "durationDays": 1}, nil)
	order, _ := out["order"].(map[string]any)
	meta, _ := order["metadata"].(map[string]any)
	name := asString(meta["name"])

	status, out, raw := doJSON(t, srv, http.MethodPost, "/v1/workspaces/team-a/resourcePoolOrders/"+name+":cancel", billingOwnerSecret, nil, nil)
	if status != http.StatusAccepted {
		t.Fatalf("cancel: status = %d (body=%s)", status, raw)
	}
	spec, _ := out["spec"].(map[string]any)
	if spec["cancelRequested"] != true {
		t.Fatalf("cancelRequested = %v, want true", spec["cancelRequested"])
	}

	// Second cancel is a no-op, not an error.
	if status, _, raw := doJSON(t, srv, http.MethodPost, "/v1/workspaces/team-a/resourcePoolOrders/"+name+":cancel", billingOwnerSecret, nil, nil); status != http.StatusOK {
		t.Fatalf("second cancel: status = %d (body=%s)", status, raw)
	}
}

func TestGenericKindAPIRejectsBillingWrites(t *testing.T) {
	_, srv := newBillingFixture(t)
	status, out, raw := doJSON(t, srv, http.MethodPost, "/api/v1/workspacewallets", billingAdminSecret,
		map[string]any{"apiVersion": "workspace.scclabs.dev/v1alpha1", "kind": "WorkspaceWallet"}, nil)
	if status != http.StatusForbidden {
		t.Fatalf("generic wallet write: status = %d, want 403 (body=%s)", status, raw)
	}
	if asString(out["code"]) != "FORBIDDEN" {
		t.Fatalf("code = %q", asString(out["code"]))
	}
}

// billingGVR resolves a plural resource for the fake client.
func billingGVR(t *testing.T, plural string) schema.GroupVersionResource {
	t.Helper()
	k, err := kinds.LookupKind(plural)
	if err != nil {
		t.Fatalf("lookup %s: %v", plural, err)
	}
	return kinds.GVR(&k)
}
