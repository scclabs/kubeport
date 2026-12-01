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

package wellknown

import "testing"

func TestSanitizeNameAndCloneStringMap(t *testing.T) {
	if got := SanitizeName("My_Box 01!"); got != "my-box-01" {
		t.Fatalf("SanitizeName = %q, want my-box-01", got)
	}
	if got := CloneStringMap(nil); got != nil {
		t.Fatalf("CloneStringMap(nil) = %v, want nil", got)
	}
	orig := map[string]string{"a": "1"}
	cp := CloneStringMap(orig)
	cp["b"] = "2"
	if _, mutated := orig["b"]; mutated {
		t.Fatal("CloneStringMap mutated input map")
	}
}
