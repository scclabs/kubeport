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

package inferpack

import (
	"slices"
	"testing"

	inferv1alpha1 "github.com/scclabs/kubeport/apis/infer/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
)

func TestControllerRevisionSnapshotAndRestore(t *testing.T) {
	svc := testService()
	svc.Spec.Command = []string{"vllm", "serve"}
	svc.Spec.AllowPreemptible = true
	svc.Spec.IsolatedPods = []string{"qwen-0"}
	svc.Spec.LLMRouting = &inferv1alpha1.InferLLMRoutingSpec{Enabled: true}

	rev, err := BuildControllerRevision(svc, "abc123", 4)
	if err != nil {
		t.Fatalf("BuildControllerRevision: %v", err)
	}
	if rev.Name != "qwen-rev-abc123" || rev.Revision != 4 || rev.Labels[wellknown.LabelInferRevision] != "abc123" {
		t.Fatalf("unexpected ControllerRevision metadata: %+v", rev.ObjectMeta)
	}

	snap, err := ParseRevisionSnapshot(rev)
	if err != nil {
		t.Fatalf("ParseRevisionSnapshot: %v", err)
	}
	if snap.Image != svc.Spec.Image || !snap.AllowPreemptible || !slices.Equal(snap.Command, []string{"vllm", "serve"}) {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}

	mutated := svc.DeepCopy()
	mutated.Spec.Image = "vllm:broken"
	mutated.Spec.Command = []string{"bad"}
	mutated.Spec.Replicas = 5
	mutated.Spec.IsolatedPods = []string{"qwen-1"}
	ApplyRevisionSnapshot(mutated, snap)

	if mutated.Spec.Image != svc.Spec.Image || !slices.Equal(mutated.Spec.Command, svc.Spec.Command) {
		t.Fatalf("snapshot did not restore template fields: %+v", mutated.Spec)
	}
	if mutated.Spec.Replicas != 5 || !slices.Equal(mutated.Spec.IsolatedPods, []string{"qwen-1"}) {
		t.Fatalf("rollback must preserve non-template runtime fields (replicas=%d isolated=%v)", mutated.Spec.Replicas, mutated.Spec.IsolatedPods)
	}
}

func TestRolloutSizingHelpers(t *testing.T) {
	svc := testService()
	if RevisionHistoryLimit(svc) != DefaultRevisionHistoryLimit {
		t.Fatalf("default history limit = %d", RevisionHistoryLimit(svc))
	}
	limit := int32(3)
	svc.Spec.Rollout = &inferv1alpha1.InferRolloutSpec{
		Strategy:             "ManualBatch",
		CanaryReplicas:       2,
		CanaryTrafficPercent: 25,
		RevisionHistoryLimit: &limit,
		BatchSize:            3,
	}
	if RevisionHistoryLimit(svc) != 3 || CanaryReplicas(svc) != 2 || CanaryTrafficPercent(svc) != 25 || ManualBatchSize(svc) != 3 {
		t.Fatalf("unexpected rollout helpers")
	}
}
