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
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/scclabs/kubeport/apiserver/api"
)

const modulePath = "github.com/scclabs/kubeport"

// TestStatelessDecoupledBoundaries enforces the architecture of pure stateless
// kp-apiserver + kpctl:
//   - No embedded controller-runtime operators, modules/, apis/, reconciler/,
//     ssa/, or deprecation/ packages.
//   - pkg/ never depends on apiserver/ or cli/.
//   - apiserver/ never depends on cli/.
func TestStatelessDecoupledBoundaries(t *testing.T) {
	root := repoRoot(t)

	for _, forbiddenDir := range []string{
		"modules",
		"apis",
		filepath.Join("apiserver", "reconciler"),
		filepath.Join("apiserver", "ssa"),
		filepath.Join("apiserver", "deprecation"),
		filepath.Join("apiserver", "raw"),
		filepath.Join("pkg", "schema"),
	} {
		if _, err := os.Stat(filepath.Join(root, forbiddenDir)); !os.IsNotExist(err) {
			t.Errorf("%s directory must not exist in pure stateless management gateway", forbiddenDir)
		}
	}

	goModRaw, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}
	goMod := string(goModRaw)
	for _, forbiddenDep := range []string{
		"sigs.k8s.io/controller-runtime",
		"github.com/scclabs/kubeport/apis",
	} {
		if strings.Contains(goMod, forbiddenDep) {
			t.Errorf("go.mod must not depend on %s", forbiddenDep)
		}
	}

	checkTreeOpts := func(dir string, forbiddenPrefixes []string, skipTests bool) {
		fset := token.NewFileSet()
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
				return err
			}
			if skipTests && strings.HasSuffix(path, "_test.go") {
				return nil
			}
			f, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
			if parseErr != nil {
				return parseErr
			}
			rel, _ := filepath.Rel(root, path)
			for _, spec := range f.Imports {
				imp := strings.Trim(spec.Path.Value, `"`)
				for _, prefix := range forbiddenPrefixes {
					if imp == prefix || strings.HasPrefix(imp, prefix+"/") {
						t.Errorf("%s imports %s, violating boundary %s", rel, imp, prefix)
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
	}

	checkTree := func(dir string, forbiddenPrefixes []string) { checkTreeOpts(dir, forbiddenPrefixes, false) }

	checkTree("pkg", []string{modulePath + "/apiserver", modulePath + "/cli"})
	checkTree("contracts", []string{modulePath + "/apiserver", modulePath + "/cli"})
	checkTree("pkg/domain", []string{
		"k8s.io/client-go",
		"net/http",
		"os/exec",
		modulePath + "/apiserver",
		modulePath + "/cli",
	})
	checkTree("apiserver", []string{modulePath + "/cli", modulePath + "/vmgw"})
	// vmgw tests may import apiserver/sts to prove token interop; production code may not.
	checkTreeOpts("vmgw", []string{modulePath + "/apiserver", modulePath + "/cli"}, true)
}

// TestManagementOnlySurface ensures the gateway stays free of legacy primitive
// routes and translated business-domain DTOs while documenting management,
// troubleshooting, and auto-generated native CRD aggregation routes.
func TestManagementOnlySurface(t *testing.T) {
	doc := api.Build()
	paths, ok := doc["paths"].(map[string]any)
	if !ok {
		t.Fatal("OpenAPI document has no paths")
	}
	for p := range paths {
		if strings.HasPrefix(p, "/v1/raw") || p == "/v1/apply" || strings.HasPrefix(p, "/v1/apply/") ||
			p == "/v1/kinds" || p == "/v1/schema" ||
			p == "/v1/auth/login" || strings.HasPrefix(p, "/v1/admin/users") ||
			p == "/v1/namespaces/{namespace}/volumes" || p == "/v1/namespaces/{namespace}/models" {
			t.Errorf("retired route %q must not be documented", p)
		}
	}
	for _, want := range []string{
		"/v1/capabilities",
		"/v1/namespaces/{namespace}/instancetypes",
		"/v1/namespaces/{namespace}/storageclasses",
		"/v1/namespaces/{namespace}/usage",
		"/v1/namespaces/{namespace}/devboxes",
		"/v1/namespaces/{namespace}/devboxes/{name}:diagnose",
		"/v1/namespaces/{namespace}/persistentvolumeclaims",
		"/v1/workspaces",
		"/v1/k8s/{path}",
	} {
		if _, ok := paths[want]; !ok {
			t.Errorf("gateway contract must document %q", want)
		}
	}
}

// TestChartLeastPrivilegeClusterRole ensures charts/kubeport never grants
// Secrets, RBAC privilege-escalation, or reconciler Lease permissions to kp-apiserver.
func TestChartLeastPrivilegeClusterRole(t *testing.T) {
	root := repoRoot(t)
	raw, err := os.ReadFile(filepath.Join(root, "charts", "kubeport", "templates", "apiserver.yaml"))
	if err != nil {
		t.Fatalf("read apiserver.yaml: %v", err)
	}
	content := string(raw)
	for _, removed := range []string{"sshgw-identity", "coordination.k8s.io", "leader-elect"} {
		if strings.Contains(content, removed) {
			t.Errorf("apiserver.yaml must not contain retired reconciler/secret artifact %q", removed)
		}
	}
	if strings.Contains(content, "rules:") {
		parts := strings.SplitN(content, "rules:", 2)
		if len(parts) == 2 {
			docEnd := strings.Index(parts[1], "\n---")
			rulesBody := parts[1]
			if docEnd >= 0 {
				rulesBody = rulesBody[:docEnd]
			}
			for _, forbidden := range []string{"secrets", "rbac.authorization.k8s.io", "clusterroles", "clusterrolebindings"} {
				if strings.Contains(rulesBody, forbidden) {
					t.Errorf("apiserver ClusterRole rules must not reference %q", forbidden)
				}
			}
			if strings.Contains(rulesBody, "verbs: [\"*\"]") {
				t.Error("apiserver ClusterRole must not grant wildcard verbs")
			}
		}
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the test directory")
		}
		dir = parent
	}
}
