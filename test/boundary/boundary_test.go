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
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/cache"
)

const modulePath = "github.com/scclabs/kubeport"

// TestStatelessDecoupledBoundaries enforces the architecture of pure stateless
// kp-apiserver (with kpctl retired in favor of kubectl + kubectl-* plugins):
//   - No embedded controller-runtime operators, modules/, apis/, reconciler/,
//     ssa/, deprecation/, cli/, or cmd/kpctl/ packages.
//   - pkg/ never depends on apiserver/ or cli/.
//   - apiserver/ never depends on cli/.
func TestStatelessDecoupledBoundaries(t *testing.T) {
	root := repoRoot(t)

	for _, forbiddenDir := range []string{
		"modules",
		"apis",
		"cli",
		filepath.Join("cmd", "kpctl"),
		filepath.Join("apiserver", "reconciler"),
		filepath.Join("apiserver", "ssa"),
		filepath.Join("apiserver", "deprecation"),
		filepath.Join("apiserver", "raw"),
		filepath.Join("apiserver", "server"),
		filepath.Join("apiserver", "handlers"),
		filepath.Join("pkg", "schema"),
		filepath.Join("pkg", "kinds"),
		filepath.Join("pkg", "domain", "v1"),
		filepath.Join("pkg", "domain", "compiler"),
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
	checkTree("apiserver", []string{modulePath + "/cli"})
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
			p == "/v1/namespaces/{namespace}/volumes" ||
			p == "/v1/namespaces/{namespace}/volumes/{name}:diagnose" ||
			p == "/v1/namespaces/{namespace}/usage" {
			t.Errorf("retired route %q must not be documented", p)
		}
	}
	for _, want := range []string{
		"/.well-known/jwks.json",
		"/v1/.well-known/jwks.json",
		"/v1/capabilities",
		"/v1/namespaces/{namespace}/instancetypes",
		"/v1/namespaces/{namespace}/storageclasses",
		"/v1/namespaces/{namespace}/resourceusagesummaries",
		"/v1/namespaces/{namespace}/devboxes",
		"/v1/namespaces/{namespace}/devboxes/{name}:diagnose",
		"/v1/namespaces/{namespace}/persistentvolumeclaims",
		"/v1/namespaces/{namespace}/persistentvolumeclaims/{name}:diagnose",
		"/v1/workspaces",
		"/v1/k8s/{path}",
	} {
		if _, ok := paths[want]; !ok {
			t.Errorf("gateway contract must document %q", want)
		}
	}
}

// TestChartLeastPrivilegeClusterRole renders charts/kubeport via `helm template`
// and proves kp-apiserver's ClusterRole never grants Secrets, Nodes, Services,
// cluster-wide ConfigMaps/ServiceAccounts, RBAC privilege escalation, Leases,
// or wildcard resources/verbs.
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

	rendered := renderRootChartOffline(t, root, "--set", "api.enabled=true", "--set", "api.impersonation.enabled=true")
	if rendered == "" {
		return
	}

	type policyRule struct {
		APIGroups       []string `json:"apiGroups"`
		Resources       []string `json:"resources"`
		Verbs           []string `json:"verbs"`
		NonResourceURLs []string `json:"nonResourceURLs"`
	}
	type rbacDoc struct {
		Kind     string `json:"kind"`
		Metadata struct {
			Name      string `json:"name"`
			Namespace string `json:"namespace"`
		} `json:"metadata"`
		Rules []policyRule `json:"rules"`
	}

	foundClusterRole := false
	foundSysConfigRole := false
	foundIdentityRoles := 0
	grantedWatchable := map[string]bool{}

	for rawDoc := range strings.SplitSeq(rendered, "\n---") {
		if strings.TrimSpace(rawDoc) == "" {
			continue
		}
		var doc rbacDoc
		if err := yaml.Unmarshal([]byte(rawDoc), &doc); err != nil {
			t.Fatalf("parse rendered manifest: %v\n%s", err, rawDoc)
		}
		switch doc.Kind {
		case "ClusterRole":
			if doc.Metadata.Name == "kp-kp-apiserver" {
				foundClusterRole = true
				for _, rule := range doc.Rules {
					if slices.Contains(rule.Verbs, "get") && slices.Contains(rule.Verbs, "list") && slices.Contains(rule.Verbs, "watch") {
						for _, g := range rule.APIGroups {
							for _, res := range rule.Resources {
								grantedWatchable[g+"/"+res] = true
							}
						}
					}
				}
			}
			for _, rule := range doc.Rules {
				if slices.Contains(rule.APIGroups, "*") || slices.Contains(rule.APIGroups, "rbac.authorization.k8s.io") || slices.Contains(rule.APIGroups, "coordination.k8s.io") {
					t.Errorf("ClusterRole %s has forbidden apiGroups: %v", doc.Metadata.Name, rule.APIGroups)
				}
				if slices.Contains(rule.Resources, "*") {
					t.Errorf("ClusterRole %s must not use wildcard resources: %+v", doc.Metadata.Name, rule)
				}
				if slices.Contains(rule.Verbs, "*") {
					t.Errorf("ClusterRole %s must not use wildcard verbs: %+v", doc.Metadata.Name, rule)
				}
				for _, forbiddenRes := range []string{"secrets", "nodes", "services", "leases", "clusterroles", "clusterrolebindings", "roles", "rolebindings", "configmaps", "serviceaccounts"} {
					if slices.Contains(rule.Resources, forbiddenRes) {
						t.Errorf("ClusterRole %s must not grant cluster-wide %q", doc.Metadata.Name, forbiddenRes)
					}
				}
			}
		case "Role":
			switch {
			case strings.HasSuffix(doc.Metadata.Name, "-system-config"):
				foundSysConfigRole = true
				if doc.Metadata.Namespace != "kubeport-system" {
					t.Errorf("system-config Role namespace = %q, want kubeport-system", doc.Metadata.Namespace)
				}
			case strings.HasSuffix(doc.Metadata.Name, "-identity-reader"):
				foundIdentityRoles++
			}
		}
	}

	if !foundClusterRole {
		t.Fatal("rendered chart missing kp-kp-apiserver ClusterRole")
	}
	for _, target := range cache.CacheableResources() {
		if !grantedWatchable[target] {
			t.Errorf("informer target %q is missing get/list/watch in kp-kp-apiserver ClusterRole", target)
		}
	}
	if !foundSysConfigRole || foundIdentityRoles < 2 {
		t.Fatalf("expected namespace-scoped system-config Role and 2 identity-reader Roles, got sys=%v identity=%d",
			foundSysConfigRole, foundIdentityRoles)
	}
}

func renderRootChartOffline(t *testing.T, root string, extraArgs ...string) string {
	t.Helper()
	helmBin, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm binary not in PATH")
		return ""
	}
	srcChart := filepath.Join(root, "charts", "kubeport")
	tmpChart := filepath.Join(t.TempDir(), "kubeport")
	if err := os.MkdirAll(filepath.Join(tmpChart, "templates"), 0o755); err != nil {
		t.Fatalf("mkdir temp chart: %v", err)
	}
	// Strip OCI subchart dependencies block for fast offline root-chart verification.
	rawChartYAML, err := os.ReadFile(filepath.Join(srcChart, "Chart.yaml"))
	if err != nil {
		t.Fatalf("read Chart.yaml: %v", err)
	}
	chartMeta := string(rawChartYAML)
	if idx := strings.Index(chartMeta, "\ndependencies:"); idx >= 0 {
		chartMeta = chartMeta[:idx+1]
	}
	if err := os.WriteFile(filepath.Join(tmpChart, "Chart.yaml"), []byte(chartMeta), 0o600); err != nil {
		t.Fatalf("write temp Chart.yaml: %v", err)
	}
	for _, fname := range []string{"values.yaml", "values.schema.json"} {
		data, readErr := os.ReadFile(filepath.Join(srcChart, fname))
		if readErr != nil {
			t.Fatalf("read %s: %v", fname, readErr)
		}
		if writeErr := os.WriteFile(filepath.Join(tmpChart, fname), data, 0o600); writeErr != nil {
			t.Fatalf("write temp %s: %v", fname, writeErr)
		}
	}
	tmplEntries, err := os.ReadDir(filepath.Join(srcChart, "templates"))
	if err != nil {
		t.Fatalf("read templates dir: %v", err)
	}
	for _, e := range tmplEntries {
		if e.IsDir() {
			continue
		}
		data, readErr := os.ReadFile(filepath.Join(srcChart, "templates", e.Name()))
		if readErr != nil {
			t.Fatalf("read template %s: %v", e.Name(), readErr)
		}
		if writeErr := os.WriteFile(filepath.Join(tmpChart, "templates", e.Name()), data, 0o600); writeErr != nil {
			t.Fatalf("write temp template %s: %v", e.Name(), writeErr)
		}
	}

	// Validate values.yaml + values.schema.json + templates via helm lint first.
	lintCmd := exec.CommandContext(t.Context(), helmBin, append([]string{"lint", tmpChart}, extraArgs...)...)
	if lintOut, lintErr := lintCmd.CombinedOutput(); lintErr != nil {
		t.Fatalf("helm lint failed: %v\n%s", lintErr, lintOut)
	}

	args := append([]string{"template", "kp", tmpChart, "-n", "kubeport-system"}, extraArgs...)
	cmd := exec.CommandContext(t.Context(), helmBin, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("helm template failed: %v\n%s", err, out)
	}
	return string(out)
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
