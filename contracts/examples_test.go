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

	// Verify ObjectRef fields are maps (not strings) on infer CRDs.
	lb := ExampleObject(byPlural["lorabindings"])["spec"].(map[string]any)
	if _, ok := lb["targetBaseServiceRef"].(map[string]any); !ok {
		t.Fatalf("lorabindings targetBaseServiceRef = %T, want map", lb["targetBaseServiceRef"])
	}
	mr := ExampleObject(byPlural["modelroutes"])["spec"].(map[string]any)
	backends := mr["backends"].([]any)
	if _, ok := backends[0].(map[string]any)["serviceRef"].(map[string]any); !ok {
		t.Fatalf("modelroutes backends[0].serviceRef = %T, want map", backends[0].(map[string]any)["serviceRef"])
	}
	rc := ExampleObject(byPlural["rolloutchannels"])["spec"].(map[string]any)
	if _, ok := rc["trainTaskRef"].(map[string]any); !ok {
		t.Fatalf("rolloutchannels trainTaskRef = %T, want map", rc["trainTaskRef"])
	}

	// Verify BenchmarkSuite nests template and TrainTaskGroup sets sweep.
	bs := ExampleObject(byPlural["benchmarksuites"])["spec"].(map[string]any)
	if tmpl, ok := bs["template"].(map[string]any); !ok || tmpl["image"] == "" {
		t.Fatalf("benchmarksuites spec.template missing image: %#v", bs)
	}
	tg := ExampleObject(byPlural["traintaskgroups"])["spec"].(map[string]any)
	if _, ok := tg["sweep"].(map[string]any); !ok {
		t.Fatalf("traintaskgroups spec.sweep missing: %#v", tg)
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
}
