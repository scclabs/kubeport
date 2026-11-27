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

package operators

import (
	"testing"

	"github.com/scclabs/kubeport/pkg/version"
)

// TestBuildIdentityFieldsReadsTheVersionPackage pins the startup log to
// pkg/version's variables rather than to copies of their values.
//
// The distinction is the entire point of the log line: -ldflags -X writes
// those three variables, and an operator image only carries a commit because
// this code reads them. A hardcoded "unknown" would pass a test that merely
// compared against the defaults, and would ship an image whose commit is still
// missing — so the values below are sentinels, never the defaults.
func TestBuildIdentityFieldsReadsTheVersionPackage(t *testing.T) {
	origVersion, origCommit, origBuildDate := version.Version, version.Commit, version.BuildDate
	t.Cleanup(func() {
		version.Version, version.Commit, version.BuildDate = origVersion, origCommit, origBuildDate
	})

	version.Version = "v9.9.9-probe"
	version.Commit = "abcdef0"
	version.BuildDate = "2026-11-27T00:00:00Z"

	fields := buildIdentityFields()
	if len(fields)%2 != 0 {
		t.Fatalf("buildIdentityFields() returned %d values, want an even number of key/value pairs: %v", len(fields), fields)
	}

	got := map[string]string{}
	for i := 0; i < len(fields); i += 2 {
		key, ok := fields[i].(string)
		if !ok {
			t.Fatalf("field %d is %T, want a string key", i, fields[i])
		}
		value, ok := fields[i+1].(string)
		if !ok {
			t.Fatalf("field %d (%s) is %T, want a string value", i+1, key, fields[i+1])
		}
		if _, dup := got[key]; dup {
			t.Errorf("buildIdentityFields() repeats the key %q", key)
		}
		got[key] = value
	}

	// Comparing against the variables rather than against literals is what
	// catches a rewrite that returns constants.
	want := map[string]string{
		"version":   version.Version,
		"commit":    version.Commit,
		"buildDate": version.BuildDate,
	}
	for key, wantValue := range want {
		if got[key] != wantValue {
			t.Errorf("buildIdentityFields()[%q] = %q, want %q", key, got[key], wantValue)
		}
	}
	if len(got) != len(want) {
		t.Errorf("buildIdentityFields() reported %d keys (%v), want %d (%v)", len(got), got, len(want), want)
	}
}
