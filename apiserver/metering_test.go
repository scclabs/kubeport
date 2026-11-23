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

package apiserver

import "testing"

func TestAddDecimalExactArithmetic(t *testing.T) {
	if got := addDecimal("0.1", "0.2"); got != "0.3" {
		t.Fatalf("addDecimal(0.1, 0.2) = %q, want 0.3", got)
	}
	total := "0"
	for range 1000 {
		total = addDecimal(total, "0.000125")
	}
	if total != "0.125" {
		t.Fatalf("1000 * 0.000125 = %q, want 0.125", total)
	}
	if got := addDecimal("-5", "1.25"); got != "1.25" {
		t.Fatalf("negative input should be ignored, got %q", got)
	}
	if got := addDecimal("1000000.123456", "0.000004"); got != "1000000.12346" {
		t.Fatalf("large decimal sum = %q, want 1000000.12346", got)
	}
}
