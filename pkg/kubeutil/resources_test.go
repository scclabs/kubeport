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

package kubeutil

import "testing"

// TestMergeMapsAlwaysWritable pins the nil-map trap: a pool with no env and a
// pod shape with no env used to merge to nil, and the very next assignment
// ("HOME") panicked inside the sandbox reconciler. controller-runtime recovers
// that panic, so the symptom was a pool that never warmed and no error at all.
func TestMergeMapsAlwaysWritable(t *testing.T) {
	if got := MergeMaps(nil, nil); got == nil {
		t.Fatal("MergeMaps(nil, nil) = nil; callers assign into the result")
	}
	got := MergeMaps(nil, nil)
	got["HOME"] = "/root"
	if got["HOME"] != "/root" {
		t.Fatalf("wrote HOME into merged map, read back %q", got["HOME"])
	}

	// The ordinary cases still behave: src wins, and neither input map is mutated.
	dst := map[string]string{"A": "1", "B": "dst"}
	merged := MergeMaps(dst, map[string]string{"B": "src"})
	if merged["B"] != "src" || merged["A"] != "1" {
		t.Fatalf("merge = %v, want A=1 B=src", merged)
	}
	if dst["B"] != "dst" {
		t.Fatalf("MergeMaps mutated caller dst map: %v", dst)
	}
	if emptyMerged := MergeMaps(dst, nil); emptyMerged["A"] != "1" {
		t.Fatalf("merge with empty src = %v, want A=1", emptyMerged)
	}
}
