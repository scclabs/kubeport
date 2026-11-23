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

package boundary

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestChartRBACCoversImpersonationGroupsAndSpecSync verifies that the Helm chart
// binds real Kubernetes RBAC rules for kp:platform-admin, kubeport:relay,
// services/proxy, and InstanceType create/update on the kp-apiserver service
// account so real clusters match envtest behavior.
func TestChartRBACCoversImpersonationGroupsAndSpecSync(t *testing.T) {
	root := repoRoot(t)

	rbacPath := filepath.Join(root, "charts", "kp-cluster", "templates", "rbac.yaml")
	rbacRaw, err := os.ReadFile(rbacPath)
	if err != nil {
		t.Fatalf("read %s: %v", rbacPath, err)
	}
	rbacText := string(rbacRaw)
	for _, want := range []string{"kp:platform-admin", "kubeport:relay", "services/proxy"} {
		if !strings.Contains(rbacText, want) {
			t.Errorf("%s missing required RBAC grant %q", rbacPath, want)
		}
	}

	apiPath := filepath.Join(root, "charts", "kp-cluster", "templates", "apiserver.yaml")
	apiRaw, err := os.ReadFile(apiPath)
	if err != nil {
		t.Fatalf("read %s: %v", apiPath, err)
	}
	apiText := string(apiRaw)
	for _, want := range []string{`resources: ["instancetypes"]`, `"create"`, `"update"`} {
		if !strings.Contains(apiText, want) {
			t.Errorf("%s missing InstanceType sync permission token %q", apiPath, want)
		}
	}
}
