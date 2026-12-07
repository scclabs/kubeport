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

package server

import "testing"

func TestIsActionTailAllowsResourcesNamedLogsExecDiagnose(t *testing.T) {
	for _, tail := range []string{"logs", "exec", "diagnose", "logs/", "my-box", "my-box/status"} {
		if isActionTail(tail) {
			t.Errorf("isActionTail(%q) = true, want false (resource CRUD path)", tail)
		}
	}
	for _, tail := range []string{
		"my-box/logs", "my-box/exec", "my-box/diagnose",
		"logs/logs", "exec/diagnose",
		"my-box:logs", "my-box:exec", "my-box:diagnose", "logs:logs",
	} {
		if !isActionTail(tail) {
			t.Errorf("isActionTail(%q) = false, want true (action path)", tail)
		}
	}
}
