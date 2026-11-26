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

// TestChartRBACMinimalLeastPrivilege verifies that the Helm chart keeps operator
// and kp-apiserver ClusterRoles least-privilege without Kubernetes RBAC role
// management or user impersonation (multi-tenant RBAC lives in kubeport-cloud).
func TestChartRBACMinimalLeastPrivilege(t *testing.T) {
	root := repoRoot(t)

	rbacPath := filepath.Join(root, "charts", "kp-cluster", "templates", "rbac.yaml")
	rbacRaw, err := os.ReadFile(rbacPath)
	if err != nil {
		t.Fatalf("read %s: %v", rbacPath, err)
	}
	rbacText := string(rbacRaw)
	for _, forbidden := range []string{"kp:platform-admin", "kubeport:relay", "rbac.authorization.k8s.io", `"escalate"`, `"bind"`} {
		// Note: "rbac.authorization.k8s.io" appears in ClusterRole/ClusterRoleBinding apiVersion; check rule apiGroups instead.
		if forbidden == "rbac.authorization.k8s.io" {
			if strings.Contains(rbacText, `apiGroups: ["rbac.authorization.k8s.io"]`) {
				t.Errorf("%s must not grant operator writes on rbac.authorization.k8s.io", rbacPath)
			}
			continue
		}
		if strings.Contains(rbacText, forbidden) {
			t.Errorf("%s must not contain %q", rbacPath, forbidden)
		}
	}

	// Split YAML documents so the operator ClusterRole can be inspected independently.
	docs := strings.Split(rbacText, "\n---\n")
	var operatorDoc string
	for _, doc := range docs {
		if strings.Contains(doc, "kind: ClusterRoleBinding") {
			continue
		}
		if strings.Contains(doc, "kind: ClusterRole\n") && strings.Contains(doc, "-operator\n") {
			operatorDoc = doc
		}
	}
	if operatorDoc == "" {
		t.Fatalf("expected operator ClusterRole in %s", rbacPath)
	}
	for _, forbidden := range []string{`verbs: ["impersonate"]`, "- pods/exec", "- pods/portforward"} {
		if strings.Contains(operatorDoc, forbidden) {
			t.Errorf("operator ClusterRole in %s must not contain %q", rbacPath, forbidden)
		}
	}
	for _, want := range []string{`"backendtrafficpolicies"`, `"resourcequotas"`, `"networkpolicies"`} {
		if !strings.Contains(rbacText, want) {
			t.Errorf("%s missing expected RBAC permission token %q", rbacPath, want)
		}
	}

	apiPath := filepath.Join(root, "charts", "kp-cluster", "templates", "apiserver.yaml")
	apiRaw, err := os.ReadFile(apiPath)
	if err != nil {
		t.Fatalf("read %s: %v", apiPath, err)
	}
	apiText := string(apiRaw)
	if strings.Contains(apiText, `"impersonate"`) {
		t.Errorf("%s must not grant impersonation verbs", apiPath)
	}
	for _, want := range []string{
		"workspace.scclabs.dev",
		"devbox.scclabs.dev",
		`resources: ["pods/exec", "pods/portforward", "pods/attach"]`,
		`resources: ["services/proxy"]`,
		`"patch"`,
	} {
		if !strings.Contains(apiText, want) {
			t.Errorf("%s missing required RBAC permission token %q", apiPath, want)
		}
	}
}
