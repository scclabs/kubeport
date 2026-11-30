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
//   - No embedded controller-runtime operators, modules/, or apis/ sub-module.
//   - pkg/ never depends on apiserver/ or cli/.
//   - apiserver/ never depends on cli/.
func TestStatelessDecoupledBoundaries(t *testing.T) {
	root := repoRoot(t)

	for _, forbiddenDir := range []string{"modules", "apis"} {
		if _, err := os.Stat(filepath.Join(root, forbiddenDir)); !os.IsNotExist(err) {
			t.Errorf("%s directory must not exist in pure stateless kp-apiserver/kpctl repo", forbiddenDir)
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

	checkTree := func(dir string, forbiddenPrefixes []string) {
		fset := token.NewFileSet()
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
				return err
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

	checkTree("pkg", []string{modulePath + "/apiserver", modulePath + "/cli"})
	checkTree("pkg/domain", []string{
		"k8s.io/client-go",
		"net/http",
		"os/exec",
		modulePath + "/apiserver",
		modulePath + "/cli",
	})
	checkTree("apiserver", []string{modulePath + "/cli"})
}

// TestDomainOnlySurface ensures the gateway cannot regress into a generic
// Kubernetes proxy: neither the deleted raw/schema packages nor primitive
// routes may reappear in the statically generated contract.
func TestDomainOnlySurface(t *testing.T) {
	root := repoRoot(t)
	for _, removed := range []string{
		filepath.Join("apiserver", "raw"),
		filepath.Join("pkg", "schema"),
	} {
		if _, err := os.Stat(filepath.Join(root, removed)); !os.IsNotExist(err) {
			t.Errorf("%s must remain deleted; the gateway exposes only the domain API", removed)
		}
	}

	doc := api.Build()
	paths, ok := doc["paths"].(map[string]any)
	if !ok {
		t.Fatal("OpenAPI document has no paths")
	}
	for p := range paths {
		if strings.HasPrefix(p, "/v1/raw") || p == "/v1/apply" || strings.HasPrefix(p, "/v1/apply/") ||
			p == "/v1/kinds" || p == "/v1/schema" {
			t.Errorf("primitive route %q must not be documented", p)
		}
	}
	if _, ok := paths["/v1/namespaces/{namespace}/devboxes"]; !ok {
		t.Error("domain contract must document /v1/namespaces/{namespace}/devboxes")
	}
}

// TestChartLeastPrivilegeClusterRole ensures charts/kubeport never grants
// Secrets or RBAC privilege-escalation permissions to kp-apiserver.
func TestChartLeastPrivilegeClusterRole(t *testing.T) {
	root := repoRoot(t)
	raw, err := os.ReadFile(filepath.Join(root, "charts", "kubeport", "templates", "apiserver.yaml"))
	if err != nil {
		t.Fatalf("read apiserver.yaml: %v", err)
	}
	content := string(raw)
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
			// Read-only wildcard resources are allowed only because the
			// apiGroups list is an explicit non-sensitive operator allowlist;
			// write verbs must always name concrete resources.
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
