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

func TestExtractAndApplyExternalLabels(t *testing.T) {
	if got := ExtractExternalLabels(nil); got != nil {
		t.Fatalf("ExtractExternalLabels(nil) = %v, want nil", got)
	}

	ann := map[string]string{
		AnnotationExternalLabels:                   `{"order_id":"ord-1","product_id":"paratera-ai"}`,
		ExternalLabelAnnotationPrefix + "tier":     "enterprise",
		ExternalLabelAnnotationPrefix + "order_id": "ord-override",
		"unrelated/key":                            "ignore",
	}
	got := ExtractExternalLabels(ann)
	if len(got) != 3 || got["product_id"] != "paratera-ai" || got["tier"] != "enterprise" || got["order_id"] != "ord-override" {
		t.Fatalf("ExtractExternalLabels = %v", got)
	}

	orig := map[string]string{"existing": "1"}
	merged := ApplyExternalLabels(orig, map[string]string{"cost_center": "rd-llm", "end_user_id": "u-42"})
	if _, mutated := orig[ExternalLabelAnnotationPrefix+"cost_center"]; mutated {
		t.Fatal("ApplyExternalLabels mutated input map")
	}
	roundTrip := ExtractExternalLabels(merged)
	if roundTrip["cost_center"] != "rd-llm" || roundTrip["end_user_id"] != "u-42" {
		t.Fatalf("roundTrip = %v", roundTrip)
	}
}

func TestValidateExternalLabelsAndSanitizeName(t *testing.T) {
	if err := ValidateExternalLabels(map[string]string{"order_id": "ord-123"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := ValidateExternalLabels(map[string]string{"bad/key": "v"}); err == nil {
		t.Fatal("expected invalid key error")
	}
	if got := SanitizeName("My_Box 01!"); got != "my-box-01" {
		t.Fatalf("SanitizeName = %q, want my-box-01", got)
	}
	if FieldManagerCore == FieldManagerInstanceType || FieldManagerInstanceType == FieldManagerProjection {
		t.Fatal("SSA field managers must be distinct")
	}
}
