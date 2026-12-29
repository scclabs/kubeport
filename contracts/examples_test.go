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

	// Verify ObjectRef fields are maps (not strings) on inference CRDs.
	idObj := ExampleObject(byPlural["inferencedeployments"])
	if idObj["apiVersion"] != "inference.scclabs.dev/v1alpha1" {
		t.Fatalf("inferencedeployments apiVersion = %v, want inference.scclabs.dev/v1alpha1", idObj["apiVersion"])
	}
	idSpec := idObj["spec"].(map[string]any)
	if _, ok := idSpec["flavorRef"].(map[string]any); !ok {
		t.Fatalf("inferencedeployments flavorRef = %T, want map", idSpec["flavorRef"])
	}
	ir := ExampleObject(byPlural["inferenceroutes"])["spec"].(map[string]any)
	backends := ir["backends"].([]any)
	if _, ok := backends[0].(map[string]any)["deploymentRef"].(map[string]any); !ok {
		t.Fatalf("inferenceroutes backends[0].deploymentRef = %T, want map", backends[0].(map[string]any)["deploymentRef"])
	}
	if byPlural["clusterinferenceflavors"].HasStatus {
		t.Fatal("clusterinferenceflavors has subresources: {} so HasStatus must be false")
	}

	// Verify TrainTask uses training.scclabs.dev/v1alpha1 and preserves spec.image.
	ttObj := ExampleObject(byPlural["traintasks"])
	if ttObj["apiVersion"] != "training.scclabs.dev/v1alpha1" {
		t.Fatalf("traintasks apiVersion = %v, want training.scclabs.dev/v1alpha1", ttObj["apiVersion"])
	}
	if ttSpec, ok := ttObj["spec"].(map[string]any); !ok || ttSpec["image"] == "" {
		t.Fatalf("traintasks spec missing image: %#v", ttObj["spec"])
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
