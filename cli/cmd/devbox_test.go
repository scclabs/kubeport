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

func TestParseDevboxObjectVolumes(t *testing.T) {
	vols, err := parseDevboxObjectVolumes(
		[]string{"team-bucket:/mnt/s3:ro", "scratch"},
		[]string{
			"endpoint=https://s3.amazonaws.com,bucket=my-data,prefix=v1,region=us-east-1,secret=s3-creds,mountPath=/mnt/data,type=S3,ro=true,cacheGiB=15,memoryLimitMB=2048",
		},
	)
	if err != nil {
		t.Fatalf("parseDevboxObjectVolumes: %v", err)
	}
	if len(vols) != 3 {
		t.Fatalf("got %d volumes, want 3", len(vols))
	}

	if vols[0]["kind"] != "objectMount" || vols[0]["name"] != "team-bucket" || vols[0]["mountPath"] != "/mnt/s3" || vols[0]["readOnly"] != true {
		t.Fatalf("vols[0] = %#v", vols[0])
	}
	if vols[1]["kind"] != "objectMount" || vols[1]["name"] != "scratch" {
		t.Fatalf("vols[1] = %#v", vols[1])
	}
	if _, hasMount := vols[1]["mountPath"]; hasMount {
		t.Fatalf("vols[1] should omit mountPath when not given, got %#v", vols[1])
	}

	if vols[2]["kind"] != "objectStorage" || vols[2]["name"] != "my-data" || vols[2]["mountPath"] != "/mnt/data" || vols[2]["readOnly"] != true {
		t.Fatalf("vols[2] = %#v", vols[2])
	}
	cfg, ok := vols[2]["objectStorage"].(map[string]any)
	if !ok {
		t.Fatalf("vols[2].objectStorage missing or wrong type: %#v", vols[2]["objectStorage"])
	}
	if cfg["endpoint"] != "https://s3.amazonaws.com" || cfg["bucket"] != "my-data" ||
		cfg["prefix"] != "v1" || cfg["region"] != "us-east-1" ||
		cfg["credentialSecretRef"] != "s3-creds" || cfg["type"] != "S3" ||
		cfg["cacheSizeGiB"] != int32(15) || cfg["memoryLimitMB"] != int32(2048) {
		t.Fatalf("vols[2].objectStorage = %#v", cfg)
	}
}

func TestParseDevboxObjectVolumesErrors(t *testing.T) {
	badMounts := []string{"", "a:b:invalid", "a:b:c:d"}
	for _, s := range badMounts {
		if _, err := parseObjectMountFlag(s); err == nil {
			t.Fatalf("parseObjectMountFlag(%q) expected error", s)
		}
	}

	badStorages := []string{
		"endpoint=https://s3.amazonaws.com",
		"bucket=only-bucket",
		"endpoint=https://s3.amazonaws.com,bucket=b,unknown=1",
		"endpoint=https://s3.amazonaws.com,bucket=b,cacheGiB=-1",
		"endpoint=https://s3.amazonaws.com,bucket=b,ro=maybe",
		"not-a-kv",
	}
	for _, s := range badStorages {
		if _, err := parseObjectStorageFlag(s); err == nil {
			t.Fatalf("parseObjectStorageFlag(%q) expected error", s)
		}
	}
}
