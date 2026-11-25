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

	// Split YAML documents so each ClusterRole can be inspected independently.
	docs := strings.Split(rbacText, "\n---\n")
	var operatorDoc, platformAdminDoc, relayReaderDoc string
	for _, doc := range docs {
		if strings.Contains(doc, "kind: ClusterRoleBinding") {
			continue
		}
		switch {
		case strings.Contains(doc, "kind: ClusterRole\n") && strings.Contains(doc, "-operator\n"):
			operatorDoc = doc
		case strings.Contains(doc, "kind: ClusterRole\n") && strings.Contains(doc, "-platform-admin\n"):
			platformAdminDoc = doc
		case strings.Contains(doc, "kind: ClusterRole\n") && strings.Contains(doc, "-relay-cluster-reader\n"):
			relayReaderDoc = doc
		}
	}
	if operatorDoc == "" || platformAdminDoc == "" || relayReaderDoc == "" {
		t.Fatalf("expected operator, platform-admin, and relay-cluster-reader ClusterRoles in %s", rbacPath)
	}
	for _, forbidden := range []string{`verbs: ["impersonate"]`, "- pods/exec", "- pods/portforward"} {
		if strings.Contains(operatorDoc, forbidden) {
			t.Errorf("operator ClusterRole in %s must not contain %q", rbacPath, forbidden)
		}
	}
	for _, want := range []string{`"backendtrafficpolicies"`, `"delete"`, `"patch"`} {
		if !strings.Contains(rbacText, want) {
			t.Errorf("%s missing expected RBAC permission token %q", rbacPath, want)
		}
	}
	wantProxyRule := "    resources: [\"services/proxy\"]\n    verbs: [\"get\", \"create\", \"update\", \"patch\", \"delete\"]"
	if !strings.Contains(platformAdminDoc, wantProxyRule) {
		t.Errorf("platform-admin ClusterRole in %s must allow patch and delete on services/proxy", rbacPath)
	}
	if strings.Contains(relayReaderDoc, `apiGroups: ["gateway.scclabs.dev"]`) {
		t.Errorf("relay-cluster-reader ClusterRole in %s must not grant direct cluster reads on gateway.scclabs.dev resources", rbacPath)
	}

	apiPath := filepath.Join(root, "charts", "kp-cluster", "templates", "apiserver.yaml")
	apiRaw, err := os.ReadFile(apiPath)
	if err != nil {
		t.Fatalf("read %s: %v", apiPath, err)
	}
	apiText := string(apiRaw)
	for _, want := range []string{
		`resources: ["resourcepools", "instancetypes"]`,
		`resources: ["workspaces"]`,
		`"patch"`,
		`resources: ["httpgateways", "sshgateways"]`,
		`resources: ["sharedvolumes"]`,
	} {
		if !strings.Contains(apiText, want) {
			t.Errorf("%s missing required RBAC permission token %q", apiPath, want)
		}
	}
}
