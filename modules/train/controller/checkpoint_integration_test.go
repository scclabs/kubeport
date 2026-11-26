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

//go:build integration

package controller_test

import (
	"strings"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"

	trainv1alpha1 "github.com/scclabs/kubeport/apis/train/v1alpha1"
)

// TestCheckpointKeepIsRefusedOnStrictAndPrunedOnLoose pins the removal of
// spec.checkpoint.keep at the API server, where the CRD is what decides.
// A manifest written against the old schema must not silently keep a field
// nobody reads: strict decoding (kubectl apply --validate=strict, the console's
// strict path) refuses it, and loose decoding prunes it and stores the rest.
func TestCheckpointKeepIsRefusedOnStrictAndPrunedOnLoose(t *testing.T) {
	env, ctx, ns := startTrain(t)

	spec := func() map[string]any {
		return map[string]any{
			"workspace": trainWorkspace, "framework": "Torchrun", "image": "busybox:1.36",
			"resourcePool": trainPool, "instanceType": trainInstanceType,
			"command": []any{"true"},
			"checkpoint": map[string]any{
				"volume": "ckpt", "intervalSeconds": 600, "keep": 3,
			},
		}
	}

	strict := unstructuredObject(ns, "ckpt-keep-strict", "TrainJob", spec())
	err := env.Client.Create(ctx, strict, client.FieldValidation("Strict"))
	if err == nil {
		t.Fatal("strict create with checkpoint.keep was accepted; want a strict-decoding refusal")
	}
	if !strings.Contains(err.Error(), "keep") {
		t.Fatalf("strict refusal does not name the field: %v", err)
	}

	loose := unstructuredObject(ns, "ckpt-keep-loose", "TrainJob", spec())
	if err := env.Client.Create(ctx, loose, client.FieldValidation("Ignore")); err != nil {
		t.Fatalf("loose create with checkpoint.keep rejected: %v", err)
	}
	var stored trainv1alpha1.TrainJob
	if err := env.Client.Get(ctx, client.ObjectKeyFromObject(loose), &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Spec.Checkpoint == nil || stored.Spec.Checkpoint.Volume != "ckpt" || stored.Spec.Checkpoint.IntervalSeconds != 600 {
		t.Fatalf("checkpoint did not survive pruning: %+v", stored.Spec.Checkpoint)
	}
	// The pruned object is what the controller sees: a path the user never
	// wrote must come back empty, not the old /mnt/shared/checkpoints literal.
	if stored.Spec.Checkpoint.Path != "" {
		t.Fatalf("spec.checkpoint.path = %q, want empty (the CRD default is gone)", stored.Spec.Checkpoint.Path)
	}
}
