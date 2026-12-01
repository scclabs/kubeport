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

package compiler

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func accessTestBox() *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "devbox.scclabs.dev/v1alpha1",
		"kind":       "DevBox",
		"metadata": map[string]any{
			"name":      "dev",
			"namespace": "team-a",
			"uid":       "uid-dev",
		},
		"spec": map[string]any{
			"access": map[string]any{
				"ssh": map[string]any{
					"enabled":        true,
					"username":       "root",
					"authorizedKeys": []any{"ssh-ed25519 AAAAC3Nza user@laptop"},
				},
				"ports": []any{
					map[string]any{"name": "tensorboard", "port": int64(6006), "protocol": "HTTP"},
					map[string]any{"name": "triton", "port": int64(8001), "protocol": "GRPC"},
				},
			},
		},
		"status": map[string]any{"serviceName": "dev"},
	}}
}

func TestDevBoxSSHUsernameIsStableAndBounded(t *testing.T) {
	box := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{
			"name":      strings.Repeat("a", 40),
			"namespace": strings.Repeat("b", 20),
		},
	}}
	first := DevBoxSSHUsername(box)
	if len(first) > 32 {
		t.Fatalf("username %q exceeds 32 characters", first)
	}
	if first != DevBoxSSHUsername(box) {
		t.Fatalf("username is not deterministic")
	}
	if strings.ContainsAny(first, "./") {
		t.Fatalf("username %q contains invalid characters", first)
	}

	other := box.DeepCopy()
	other.SetName(strings.Repeat("a", 39) + "c")
	if DevBoxSSHUsername(other) == first {
		t.Fatalf("boxes sharing a long prefix must not collide on %q", first)
	}

	short := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "dev", "namespace": "team-a"},
	}}
	if got := DevBoxSSHUsername(short); got != "team-a-dev" {
		t.Fatalf("short username = %q, want team-a-dev", got)
	}
}

func TestDevBoxAuthorizedKeysPatchKeepsUserKeysAcrossRotation(t *testing.T) {
	oldKey := "ssh-ed25519 AAAAC3Nza gateway-old"
	newKey := "ssh-ed25519 AAAAC3Nza gateway-new"
	sum := sha256.Sum256([]byte(oldKey))
	box := accessTestBox()
	box.SetAnnotations(map[string]string{AnnotationDevBoxSSHIdentityHash: hex.EncodeToString(sum[:])})
	keys, _, _ := unstructured.NestedStringSlice(box.Object, "spec", "access", "ssh", "authorizedKeys")
	keys = append(keys, oldKey)
	_ = unstructured.SetNestedStringSlice(box.Object, keys, "spec", "access", "ssh", "authorizedKeys")

	patch, userKeys := DevBoxAuthorizedKeysPatch(box, newKey)
	if len(userKeys) != 1 || userKeys[0] != "ssh-ed25519 AAAAC3Nza user@laptop" {
		t.Fatalf("user keys = %v, want only the caller key", userKeys)
	}
	if patch == nil {
		t.Fatal("expected a patch")
	}
	merged, _, _ := unstructured.NestedStringSlice(patch.Object, "spec", "access", "ssh", "authorizedKeys")
	if len(merged) != 2 || merged[0] != "ssh-ed25519 AAAAC3Nza user@laptop" || merged[1] != newKey {
		t.Fatalf("merged keys = %v, want caller key plus the current identity key", merged)
	}
	ann := patch.GetAnnotations()
	if ann[AnnotationDevBoxSSHIdentityHash] != sshKeyHash(newKey) {
		t.Fatalf("identity hash annotation = %q", ann[AnnotationDevBoxSSHIdentityHash])
	}

	// Withdrawing the identity key keeps the caller's own key.
	withdraw, userKeys := DevBoxAuthorizedKeysPatch(box, "")
	if withdraw == nil || len(userKeys) != 1 {
		t.Fatalf("expected a withdraw patch keeping one user key, got %v / %v", withdraw, userKeys)
	}
	remaining, _, _ := unstructured.NestedStringSlice(withdraw.Object, "spec", "access", "ssh", "authorizedKeys")
	if len(remaining) != 1 || remaining[0] != "ssh-ed25519 AAAAC3Nza user@laptop" {
		t.Fatalf("remaining keys = %v", remaining)
	}
}

func TestCompileDevBoxHTTPAccessProjectsPerHostRoutes(t *testing.T) {
	box := accessTestBox()
	opts := DevBoxAccessOptions{
		HTTPEnabled:         true,
		HTTPParentName:      "default",
		HTTPParentNamespace: "gateway-system",
		HTTPSectionName:     "https",
		Domain:              "dev.example.com",
		PublicHTTPSPort:     7443,
	}
	bundle := CompileDevBoxHTTPAccess(box, &opts)
	if len(bundle.HTTPRoutes) != 1 || len(bundle.GRPCRoutes) != 1 {
		t.Fatalf("routes = %d http, %d grpc; want 1/1", len(bundle.HTTPRoutes), len(bundle.GRPCRoutes))
	}
	parents, _, _ := unstructured.NestedSlice(bundle.HTTPRoutes[0].Object, "spec", "parentRefs")
	parent, _ := parents[0].(map[string]any)
	if parent["sectionName"] != "https" {
		t.Fatalf("parentRef sectionName = %v, want https", parent["sectionName"])
	}

	// Disabled HTTP projects nothing even when a domain is configured.
	off := opts
	off.HTTPEnabled = false
	if disabled := CompileDevBoxHTTPAccess(box, &off); len(disabled.HTTPRoutes)+len(disabled.GRPCRoutes) != 0 {
		t.Fatalf("disabled HTTP still projected routes: %+v", disabled)
	}

	byName := map[string]*unstructured.Unstructured{}
	for _, obj := range append(append([]*unstructured.Unstructured{}, bundle.HTTPRoutes...), bundle.GRPCRoutes...) {
		byName[obj.GetName()] = obj
	}
	route := byName["dev-tensorboard"]
	if route == nil {
		t.Fatalf("missing dev-tensorboard route: %v", byName)
	}
	hosts, _, _ := unstructured.NestedStringSlice(route.Object, "spec", "hostnames")
	if len(hosts) != 1 || hosts[0] != "tensorboard-dev-team-a.dev.example.com" {
		t.Fatalf("hostnames = %v", hosts)
	}
	rules, _, _ := unstructured.NestedSlice(route.Object, "spec", "rules")
	backends, _, _ := unstructured.NestedSlice(rules[0].(map[string]any), "backendRefs")
	backend, _ := backends[0].(map[string]any)["name"].(string)
	if backend != "dev" {
		t.Fatalf("backend = %q, want the status.serviceName", backend)
	}
	if owners := route.GetOwnerReferences(); len(owners) != 1 || owners[0].Name != "dev" || owners[0].Controller == nil || *owners[0].Controller {
		t.Fatalf("owner refs = %v", owners)
	}
}

func TestProjectDevBoxViewSynthesizesGatewayEndpoints(t *testing.T) {
	box := accessTestBox()
	route := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "dev", "namespace": "team-a"},
		"status": map[string]any{"parents": []any{map[string]any{
			"conditions": []any{
				map[string]any{"type": "Accepted", "status": "True"},
				map[string]any{"type": "ResolvedRefs", "status": "True"},
			},
		}}},
	}}
	gateway := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "default", "namespace": "sshgw-system"},
		"status":   map[string]any{"addresses": []any{"gw.example.com:2222"}},
	}}
	view := ProjectDevBoxViewWithAccess(box, DevBoxViewAccess{
		SSHRoute:        route,
		SSHGateway:      gateway,
		Domain:          "dev.example.com",
		PublicHTTPSPort: 7443,
	})
	if got := view.Endpoints["ssh"]; got != "team-a-dev@gw.example.com:2222" {
		t.Fatalf("ssh endpoint = %v", got)
	}
	if view.SSHCommand != "ssh team-a-dev@gw.example.com -p 2222" {
		t.Fatalf("ssh command = %q", view.SSHCommand)
	}
	if _, ok := view.Endpoints["jupyter"]; ok {
		t.Fatalf("DevBox must not synthesize a managed Jupyter endpoint: %+v", view.Endpoints)
	}
	ports, _ := view.Endpoints["ports"].(map[string]any)
	if ports["tensorboard"] != "https://tensorboard-dev-team-a.dev.example.com:7443/" {
		t.Fatalf("tensorboard endpoint = %v", ports["tensorboard"])
	}
	if ports["triton"] != "grpcs://triton-dev-team-a.dev.example.com:7443/" {
		t.Fatalf("triton endpoint = %v", ports["triton"])
	}

	// A pending route falls back to the cluster-internal Service.
	pending := route.DeepCopy()
	_ = unstructured.SetNestedSlice(pending.Object, nil, "status", "parents")
	internal := ProjectDevBoxViewWithAccess(box, DevBoxViewAccess{SSHRoute: pending, SSHGateway: gateway})
	if got := internal.Endpoints["ssh"]; got != "root@dev.team-a.svc:22" {
		t.Fatalf("internal ssh endpoint = %v", got)
	}
	if internal.SSHCommand != "ssh root@dev.team-a.svc" {
		t.Fatalf("internal ssh command = %q", internal.SSHCommand)
	}
}

func TestProjectDevBoxViewPrefersPublishedStatusEndpoints(t *testing.T) {
	box := accessTestBox()
	_ = unstructured.SetNestedMap(box.Object, map[string]any{
		"ssh": "root@public.example.com:2222",
		"ports": map[string]any{
			"tensorboard": "https://tensorboard.example.com/box",
			// triton is intentionally absent: the gateway keeps synthesizing it.
		},
	}, "status", "endpoints")

	route := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "dev", "namespace": "team-a"},
		"status": map[string]any{"parents": []any{map[string]any{
			"conditions": []any{
				map[string]any{"type": "Accepted", "status": "True"},
				map[string]any{"type": "ResolvedRefs", "status": "True"},
			},
		}}},
	}}
	gateway := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "default", "namespace": "sshgw-system"},
		"status":   map[string]any{"addresses": []any{"gw.example.com:2222"}},
	}}
	view := ProjectDevBoxViewWithAccess(box, DevBoxViewAccess{
		SSHRoute:        route,
		SSHGateway:      gateway,
		Domain:          "dev.example.com",
		PublicHTTPSPort: 7443,
	})

	if got := view.Endpoints["ssh"]; got != "root@public.example.com:2222" {
		t.Fatalf("ssh endpoint = %v, want the status.endpoints value", got)
	}
	if view.SSHCommand != "ssh root@public.example.com -p 2222" {
		t.Fatalf("ssh command = %q, want it derived from status.endpoints", view.SSHCommand)
	}
	ports, _ := view.Endpoints["ports"].(map[string]any)
	if ports["tensorboard"] != "https://tensorboard.example.com/box" {
		t.Fatalf("tensorboard = %v, want the published value", ports["tensorboard"])
	}
	if ports["triton"] != "grpcs://triton-dev-team-a.dev.example.com:7443/" {
		t.Fatalf("triton = %v, want the gateway-synthesized fallback", ports["triton"])
	}
}
