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

package contracts

import "testing"

func TestCuratedExamplesMatchPinnedCRDSchemas(t *testing.T) {
	crds, err := LoadCRDs()
	if err != nil {
		t.Fatal(err)
	}
	byPlural := make(map[string]*CRDContract, len(crds))
	for i := range crds {
		byPlural[crds[i].Plural] = &crds[i]
	}

	// Verify InferenceDeployment uses roles[] and spec.suspend patch semantics.
	idObj := ExampleObject(byPlural["inferencedeployments"])
	if idObj["apiVersion"] != "inference.scclabs.dev/v1alpha1" {
		t.Fatalf("inferencedeployments apiVersion = %v, want inference.scclabs.dev/v1alpha1", idObj["apiVersion"])
	}
	idSpec := idObj["spec"].(map[string]any)
	idRoles, ok := idSpec["roles"].([]any)
	if !ok || len(idRoles) == 0 {
		t.Fatalf("inferencedeployments spec.roles = %#v, want non-empty slice", idSpec["roles"])
	}
	if role0, ok := idRoles[0].(map[string]any); !ok || role0["image"] == "" {
		t.Fatalf("inferencedeployments roles[0] missing image: %#v", idRoles[0])
	}
	if idPatch := PatchExampleObject(byPlural["inferencedeployments"]); idPatch["spec"].(map[string]any)["suspend"] != true {
		t.Fatalf("inferencedeployments patch example = %#v, want spec.suspend=true", idPatch)
	}

	// Verify TrainTask uses training.scclabs.dev/v1alpha1 with spec.roles[] and spec.image.
	ttObj := ExampleObject(byPlural["traintasks"])
	if ttObj["apiVersion"] != "training.scclabs.dev/v1alpha1" {
		t.Fatalf("traintasks apiVersion = %v, want training.scclabs.dev/v1alpha1", ttObj["apiVersion"])
	}
	ttSpec, ok := ttObj["spec"].(map[string]any)
	if !ok || ttSpec["image"] == "" {
		t.Fatalf("traintasks spec missing image: %#v", ttObj["spec"])
	}
	if ttRoles, ok := ttSpec["roles"].([]any); !ok || len(ttRoles) == 0 {
		t.Fatalf("traintasks spec.roles = %#v, want non-empty slice", ttSpec["roles"])
	}

	// Verify ClusterModel & ClusterDataset defaultVersion has state=Ready.
	for _, plural := range []string{"clustermodels", "clusterdatasets"} {
		spec := ExampleObject(byPlural[plural])["spec"].(map[string]any)
		vers := spec["versions"].([]any)
		first := vers[0].(map[string]any)
		if first["state"] != "Ready" {
			t.Fatalf("%s versions[0].state = %v, want Ready", plural, first["state"])
		}
	}

	// Verify SSHRoute backendRefs has username.
	sr := ExampleObject(byPlural["sshroutes"])["spec"].(map[string]any)
	br := sr["rules"].([]any)[0].(map[string]any)["backendRefs"].([]any)[0].(map[string]any)
	if br["username"] != "dev" {
		t.Fatalf("sshroutes backendRefs[0].username = %v, want dev", br["username"])
	}

	// Verify TrainTask patch example uses spec.suspend.
	ttPatch := PatchExampleObject(byPlural["traintasks"])
	if sp, ok := ttPatch["spec"].(map[string]any); !ok || sp["suspend"] != true {
		t.Fatalf("traintasks patch example = %#v, want spec.suspend=true", ttPatch)
	}

	// Verify HasStatus reflects CRD subresources.
	if byPlural["instancetypes"].HasStatus {
		t.Fatal("instancetypes has subresources: {} so HasStatus must be false")
	}
	if byPlural["devboxtemplates"].HasStatus {
		t.Fatal("devboxtemplates has subresources: {} so HasStatus must be false")
	}
	if !byPlural["trashedvolumes"].HasStatus {
		t.Fatal("trashedvolumes has subresources.status so HasStatus must be true")
	}
	if !byPlural["devboxes"].HasStatus {
		t.Fatal("devboxes has subresources.status so HasStatus must be true")
	}
	if !byPlural["egressproxies"].HasStatus {
		t.Fatal("egressproxies has subresources.status so HasStatus must be true")
	}
	if byPlural["httpaccesspolicies"].HasStatus {
		t.Fatal("httpaccesspolicies has no status subresource so HasStatus must be false")
	}

	epObj := ExampleObject(byPlural["egressproxies"])
	if epObj["apiVersion"] != "egress-proxy.scclabs.dev/v1alpha1" {
		t.Fatalf("egressproxies apiVersion = %v, want egress-proxy.scclabs.dev/v1alpha1", epObj["apiVersion"])
	}
	if epSpec, ok := epObj["spec"].(map[string]any); !ok || epSpec["workload"] == nil {
		t.Fatalf("egressproxies spec missing workload: %#v", epObj["spec"])
	}

	hapObj := ExampleObject(byPlural["httpaccesspolicies"])
	if hapObj["apiVersion"] != "auth.scclabs.dev/v1alpha1" {
		t.Fatalf("httpaccesspolicies apiVersion = %v, want auth.scclabs.dev/v1alpha1", hapObj["apiVersion"])
	}
	if hapSpec, ok := hapObj["spec"].(map[string]any); !ok || hapSpec["mode"] != "AllowList" {
		t.Fatalf("httpaccesspolicies spec mode = %#v, want AllowList", hapObj["spec"])
	}
}
