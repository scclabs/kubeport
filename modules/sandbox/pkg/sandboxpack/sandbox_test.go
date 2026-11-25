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

package sandboxpack

import (
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	sandboxv1alpha1 "github.com/scclabs/kubeport/apis/sandbox/v1alpha1"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

func testPool() *sandboxv1alpha1.SandboxPool {
	return &sandboxv1alpha1.SandboxPool{
		ObjectMeta: metav1.ObjectMeta{Name: "agent-pool", Namespace: "ws-demo"},
		Spec: sandboxv1alpha1.SandboxPoolSpec{
			Workspace:         "demo",
			Image:             "python:3.12-slim",
			RuntimeClassName:  "gvisor",
			WarmPoolSize:      2,
			MaxPoolSize:       8,
			InstanceType:      "2c4g",
			DefaultTTLSeconds: 1800,
			NetworkMode:       "egress-allowlist",
			EgressAllowlist:   []string{"10.0.0.0/8", "*.pypi.org"},
			Env:               map[string]string{"POOL": "1"},
		},
	}
}

func testSandbox() *sandboxv1alpha1.Sandbox {
	return &sandboxv1alpha1.Sandbox{
		ObjectMeta: metav1.ObjectMeta{Name: "agent-pool-0001", Namespace: "ws-demo"},
		Spec:       sandboxv1alpha1.SandboxSpec{Pool: "agent-pool", Workspace: "demo"},
	}
}

func testFlavor() *workspacev1alpha1.InstanceTypeSpec {
	return &workspacev1alpha1.InstanceTypeSpec{CPU: 2, Memory: "4Gi", EphemeralStorage: "10Gi"}
}

func TestSandboxNameRoundTrips(t *testing.T) {
	name := SandboxName("Agent Pool", 7)
	if name != "agent-pool-0007" {
		t.Fatalf("name = %q", name)
	}
	if got := ParseSequence(name, "Agent Pool"); got != 7 {
		t.Fatalf("ParseSequence = %d, want 7", got)
	}
	if got := ParseSequence("other-0003", "agent-pool"); got != 0 {
		t.Fatalf("ParseSequence on a foreign name = %d, want 0", got)
	}
}

func TestTTLLimitFallsBackToPoolDefault(t *testing.T) {
	pool := testPool()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	claim := &sandboxv1alpha1.SandboxClaim{Spec: sandboxv1alpha1.SandboxClaimSpec{Pool: pool.Name}}
	deadline, ok := TTLLimit(claim, pool, now)
	if !ok || !deadline.Equal(now.Add(1800*time.Second)) {
		t.Fatalf("default TTL = %v (ok=%v)", deadline, ok)
	}

	claim.Spec.TTLSeconds = 60
	deadline, ok = TTLLimit(claim, pool, now)
	if !ok || !deadline.Equal(now.Add(60*time.Second)) {
		t.Fatalf("claim TTL = %v (ok=%v)", deadline, ok)
	}

	// Zero on both sides is "unbounded", not "already expired": a pool may
	// deliberately run sandboxes with no deadline.
	pool.Spec.DefaultTTLSeconds = 0
	claim.Spec.TTLSeconds = 0
	if _, ok = TTLLimit(claim, pool, now); ok {
		t.Fatal("expected no deadline when both TTLs are zero")
	}
}

func TestExpired(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	past := metav1.NewTime(now.Add(-time.Second))
	future := metav1.NewTime(now.Add(time.Second))

	if !Expired(&past, now) {
		t.Fatal("past deadline should be expired")
	}
	if Expired(&future, now) {
		t.Fatal("future deadline should not be expired")
	}
	if Expired(nil, now) {
		t.Fatal("nil deadline must not be expired")
	}
}

func TestNetworkPolicyModes(t *testing.T) {
	pool := testPool()
	sbx := testSandbox()

	pool.Spec.NetworkMode = "none"
	np := NetworkPolicy(sbx, pool, "ws-demo")
	if len(np.Spec.Egress) != 0 {
		t.Fatalf("none mode should have no egress rules, got %d", len(np.Spec.Egress))
	}

	pool.Spec.NetworkMode = "egress-open"
	np = NetworkPolicy(sbx, pool, "ws-demo")
	if len(np.Spec.Egress) != 1 || len(np.Spec.Egress[0].To) != 2 ||
		np.Spec.Egress[0].To[0].IPBlock == nil || len(np.Spec.Egress[0].To[0].IPBlock.Except) != 1 ||
		np.Spec.Egress[0].To[0].IPBlock.Except[0] != "169.254.169.254/32" {
		t.Fatalf("open mode must block 169.254.169.254/32 SSRF, got %+v", np.Spec.Egress)
	}

	pool.Spec.NetworkMode = "egress-allowlist"
	np = NetworkPolicy(sbx, pool, "ws-demo")
	if len(np.Spec.Egress) != 2 {
		t.Fatalf("allowlist mode should add DNS + one CIDR rule, got %d", len(np.Spec.Egress))
	}
	if len(np.Spec.Egress[0].Ports) != 2 {
		t.Fatalf("DNS rule must allow both UDP and TCP 53, got %+v", np.Spec.Egress[0].Ports)
	}
	peer := np.Spec.Egress[1].To[0]
	if peer.IPBlock == nil || peer.IPBlock.CIDR != "10.0.0.0/8" {
		t.Fatalf("CIDR peer = %+v", peer)
	}
	// The DNS glob must not reach the policy as a fake CIDR.
	for _, rule := range np.Spec.Egress {
		for _, p := range rule.To {
			if p.IPBlock != nil && p.IPBlock.CIDR == "*.pypi.org" {
				t.Fatal("DNS glob leaked into NetworkPolicy")
			}
		}
	}
	if got := UnenforcedAllowlist(pool.Spec.EgressAllowlist); got != 1 {
		t.Fatalf("UnenforcedAllowlist = %d, want 1", got)
	}
}

func TestWildcardAllowlistIsOpen(t *testing.T) {
	pool := testPool()
	pool.Spec.EgressAllowlist = []string{"*"}
	np := NetworkPolicy(testSandbox(), pool, "ws-demo")
	if len(np.Spec.Egress) != 1 || len(np.Spec.Egress[0].To) != 2 ||
		np.Spec.Egress[0].To[0].IPBlock == nil || np.Spec.Egress[0].To[0].IPBlock.CIDR != "0.0.0.0/0" ||
		len(np.Spec.Egress[0].To[0].IPBlock.Except) != 1 {
		t.Fatalf("wildcard should allow egress except metadata SSRF, got %+v", np.Spec.Egress)
	}

	claim := &sandboxv1alpha1.SandboxClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "run-1"},
		Spec:       sandboxv1alpha1.SandboxClaimSpec{Workspace: "ws-demo"},
	}
	if got := ExecEndpoint(claim); got != "/v1/workspaces/ws-demo/sandboxclaims/run-1:exec" {
		t.Fatalf("ExecEndpoint = %q", got)
	}
	if got := UploadEndpoint(claim); got != "/v1/workspaces/ws-demo/sandboxclaims/run-1:upload" {
		t.Fatalf("UploadEndpoint = %q", got)
	}
}

func TestPodIsIsolatedAndExecReady(t *testing.T) {
	pool := testPool()
	sbx := testSandbox()
	sbx.Status.ClaimRef = "claim-1"
	pod := Pod(sbx, pool, testFlavor(), &PodShape{
		Command:   []string{"/bin/bash"},
		Env:       map[string]string{"CLAIM": "1"},
		SizeLimit: "5Gi",
	})

	if pod.Spec.RuntimeClassName == nil || *pod.Spec.RuntimeClassName != "gvisor" {
		t.Fatalf("runtime class = %v", pod.Spec.RuntimeClassName)
	}
	if pod.Spec.AutomountServiceAccountToken == nil || *pod.Spec.AutomountServiceAccountToken {
		t.Fatal("sandbox pod must not mount a service account token")
	}
	if pod.Spec.Containers[0].Command[0] != "/bin/bash" {
		t.Fatalf("command = %v", pod.Spec.Containers[0].Command)
	}
	if pod.Labels[LabelClaim] != "claim-1" {
		t.Fatalf("claim label missing: %v", pod.Labels)
	}

	env := map[string]string{}
	for _, e := range pod.Spec.Containers[0].Env {
		env[e.Name] = e.Value
	}
	if env["POOL"] != "1" || env["CLAIM"] != "1" {
		t.Fatalf("pool + claim env not merged: %v", env)
	}
	if env["PATH"] == "" || env["PATH"][:len("/opt/kubeport/bin")] != "/opt/kubeport/bin" {
		t.Fatalf("agent bin must come first in PATH: %q", env["PATH"])
	}
	if len(pod.Spec.InitContainers) != 1 || pod.Spec.InitContainers[0].Name != "install-agent" {
		t.Fatalf("init containers = %+v", pod.Spec.InitContainers)
	}

	// The scratch dir must be bounded when the flavor declares ephemeral
	// storage, or a runaway fill takes the node's disk with it.
	for _, v := range pod.Spec.Volumes {
		if v.Name == "workdir" && (v.EmptyDir == nil || v.EmptyDir.SizeLimit == nil) {
			t.Fatal("workdir emptyDir should be size limited")
		}
	}
	if pod.Spec.RestartPolicy != corev1.RestartPolicyAlways {
		t.Fatalf("restart policy = %q", pod.Spec.RestartPolicy)
	}
}

func TestPodDefaultsToSleep(t *testing.T) {
	pod := Pod(testSandbox(), testPool(), testFlavor(), nil)
	if len(pod.Spec.Containers[0].Command) != 3 || pod.Spec.Containers[0].Command[2] != "sleep infinity" {
		t.Fatalf("default command = %v", pod.Spec.Containers[0].Command)
	}
	// No claim, no claim label; the pool's list selector must still work.
	if _, ok := pod.Labels[LabelClaim]; ok {
		t.Fatal("a warm sandbox must not carry a claim label")
	}
	if pod.Labels[LabelPool] != "agent-pool" {
		t.Fatalf("pool label = %q", pod.Labels[LabelPool])
	}
}

func TestRuntimeClassName(t *testing.T) {
	cases := map[sandboxv1alpha1.SandboxRuntimeClass]*string{
		"gvisor":        ptr("gvisor"),
		"kata":          ptr("kata"),
		"runc-rootless": ptr("runc-rootless"),
		"":              nil,
	}
	for in, want := range cases {
		got := RuntimeClassName(in)
		if (got == nil) != (want == nil) || (got != nil && *got != *want) {
			t.Errorf("RuntimeClassName(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestTemplateHashChangesOnSpecUpdate(t *testing.T) {
	pool := testPool()
	h1 := TemplateHash(pool)
	pool.Spec.Image = "python:3.13-slim"
	h2 := TemplateHash(pool)
	if h1 == h2 || h1 == "" {
		t.Fatalf("template hash did not change across image update: %q vs %q", h1, h2)
	}
}

func TestAddPathPreservesCustomPath(t *testing.T) {
	pod := Pod(testSandbox(), testPool(), testFlavor(), &PodShape{
		Env: map[string]string{"PATH": "/opt/venv/bin:/usr/bin"},
	})
	var pathVal string
	for _, e := range pod.Spec.Containers[0].Env {
		if e.Name == "PATH" {
			pathVal = e.Value
		}
	}
	if pathVal != "/opt/kubeport/bin:/opt/venv/bin:/usr/bin" {
		t.Fatalf("custom PATH was not preserved: %q", pathVal)
	}
}

func ptr[T any](v T) *T { return &v }
