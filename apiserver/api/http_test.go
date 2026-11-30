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

package api

import (
	"strings"
	"testing"

	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
)

func TestUnmarshalBodyStrictRejectsUnknownFields(t *testing.T) {
	var req domainv1.VolumeCreateRequest
	if err := UnmarshalBodyStrict([]byte(`{"name":"data","size":"10Gi"}`), &req); err != nil {
		t.Fatalf("valid body rejected: %v", err)
	}
	err := UnmarshalBodyStrict([]byte(`{"name":"data","size":"10Gi","exposeInS3":true}`), &req)
	if err == nil {
		t.Fatal("unknown field must be rejected instead of silently dropped")
	}
	if !strings.Contains(err.Error(), "exposeInS3") {
		t.Errorf("error should name the unknown field, got %v", err)
	}

	// Removed dead fields must now fail loudly rather than being ignored.
	var train domainv1.TrainTaskCreateRequest
	if err := UnmarshalBodyStrict([]byte(`{"name":"t","image":"img","command":["run"],"preemptible":true}`), &train); err == nil {
		t.Fatal("removed preemptible field must be rejected")
	}

	// Multiple JSON documents in one body are rejected.
	if err := UnmarshalBodyStrict([]byte(`{"name":"a","size":"1Gi"} {"name":"b","size":"1Gi"}`), &req); err == nil {
		t.Fatal("trailing JSON document must be rejected")
	}
}
