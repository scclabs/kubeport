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

func TestBuildVolumeCreateRequestOnlySendsExplicitExpose(t *testing.T) {
	// Default flag value must not be sent: the server derives it from the
	// StorageClass access mode.
	req := buildVolumeCreateRequest("datasets", "10Gi", "", "", true, false)
	if req.ExposeInFileServer != nil {
		t.Fatalf("exposeInFileServer must be omitted unless --expose was set, got %v", *req.ExposeInFileServer)
	}

	yes := buildVolumeCreateRequest("datasets", "10Gi", "ceph-fs", "ReadWriteMany", true, true)
	if yes.ExposeInFileServer == nil || !*yes.ExposeInFileServer {
		t.Fatalf("explicit --expose=true must be forwarded, got %v", yes.ExposeInFileServer)
	}

	no := buildVolumeCreateRequest("scratch", "10Gi", "block", "ReadWriteOnce", false, true)
	if no.ExposeInFileServer == nil || *no.ExposeInFileServer {
		t.Fatalf("explicit --expose=false must be forwarded, got %v", no.ExposeInFileServer)
	}
}
