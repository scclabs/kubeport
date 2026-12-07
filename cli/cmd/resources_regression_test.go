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

package cmd

import "testing"

func TestSplitKindNameAndRemoteVolumePath(t *testing.T) {
	k, n := splitKindName([]string{"devbox/my-box"})
	if k != "devbox" || n != "my-box" {
		t.Fatalf("splitKindName(devbox/my-box) = (%q, %q)", k, n)
	}
	k2, n2 := splitKindName([]string{"devbox", "my-box"})
	if k2 != "devbox" || n2 != "my-box" {
		t.Fatalf("splitKindName(devbox, my-box) = (%q, %q)", k2, n2)
	}
	if got := splitRemoteVolumePath("datasets:/scripts/train.py"); got != "datasets/scripts/train.py" {
		t.Fatalf("splitRemoteVolumePath = %q, want datasets/scripts/train.py", got)
	}
	if got := splitRemoteVolumePath("datasets:train.py"); got != "datasets/train.py" {
		t.Fatalf("splitRemoteVolumePath (no slash) = %q, want datasets/train.py", got)
	}
}
