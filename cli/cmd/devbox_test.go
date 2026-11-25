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

import (
	"testing"
)

func TestParseDevboxVolumes(t *testing.T) {
	vols, err := parseDevboxVolumes(
		[]string{"team-pvc:/mnt/pvc:ro", "scratch"},
		[]string{"team-fs:/mnt/shared:rw"},
	)
	if err != nil {
		t.Fatalf("parseDevboxVolumes: %v", err)
	}
	if len(vols) != 3 {
		t.Fatalf("got %d volumes, want 3", len(vols))
	}

	if vols[0]["kind"] != "pvc" || vols[0]["claimName"] != "team-pvc" || vols[0]["mountPath"] != "/mnt/pvc" || vols[0]["readOnly"] != true {
		t.Fatalf("vols[0] = %#v", vols[0])
	}
	if vols[1]["kind"] != "pvc" || vols[1]["claimName"] != "scratch" {
		t.Fatalf("vols[1] = %#v", vols[1])
	}
	if _, hasMount := vols[1]["mountPath"]; hasMount {
		t.Fatalf("vols[1] should omit mountPath when not given, got %#v", vols[1])
	}
	if vols[2]["kind"] != "sharedVolume" || vols[2]["name"] != "team-fs" || vols[2]["mountPath"] != "/mnt/shared" {
		t.Fatalf("vols[2] = %#v", vols[2])
	}
	if _, hasRO := vols[2]["readOnly"]; hasRO {
		t.Fatalf("vols[2] should omit readOnly when rw, got %#v", vols[2])
	}
}

func TestParseDevboxVolumesErrors(t *testing.T) {
	badMounts := []string{"", "a:b:invalid", "a:b:c:d"}
	for _, s := range badMounts {
		if _, err := parseVolumeFlag("--pvc", "pvc", s); err == nil {
			t.Fatalf("parseVolumeFlag(%q) expected error", s)
		}
	}
}
