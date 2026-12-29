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
	"sort"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/k8sproxy"
	"github.com/scclabs/kubeport/contracts"
)

type chartMetadata struct {
	Dependencies []struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"dependencies"`
}

type crdManifest struct {
	Charts map[string]string   `json:"charts"`
	CRDs   map[string][]string `json:"crds"`
}

// crdIdentity is the minimal slice of a CustomResourceDefinition the contract
// test needs; the gateway intentionally carries no apiextensions Go dependency.
type crdIdentity struct {
	Kind     string `json:"kind"`
	Metadata struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Spec struct {
		Group    string `json:"group"`
		Scope    string `json:"scope"`
		Versions []struct {
			Name    string `json:"name"`
			Served  bool   `json:"served"`
			Storage bool   `json:"storage"`
		} `json:"versions"`
	} `json:"spec"`
}

// TestCRDContractsArePinned guards the Scheme C write contract: contracts/crds
// must contain every CRD pinned by charts/kubeport/Chart.yaml, and the snapshot
// versions recorded in the manifest must never drift from the umbrella chart.
func TestCRDContractsArePinned(t *testing.T) {
	root := repoRoot(t)

	chartRaw, err := os.ReadFile(filepath.Join(root, "charts", "kubeport", "Chart.yaml"))
	if err != nil {
		t.Fatalf("read Chart.yaml: %v", err)
	}
	var chart chartMetadata
	if err := yaml.Unmarshal(chartRaw, &chart); err != nil {
		t.Fatalf("parse Chart.yaml: %v", err)
	}
	if len(chart.Dependencies) == 0 {
		t.Fatal("Chart.yaml declares no subchart dependencies")
	}

	manifestPath := filepath.Join(root, "contracts", "crds", "manifest.yaml")
	manifestRaw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read %s (run 'make sync-crds'): %v", manifestPath, err)
	}
	var manifest crdManifest
	if err := yaml.Unmarshal(manifestRaw, &manifest); err != nil {
		t.Fatalf("parse manifest.yaml: %v", err)
	}

	declared := map[string]string{}
	for _, dep := range chart.Dependencies {
		declared[dep.Name] = dep.Version
		if got, ok := manifest.Charts[dep.Name]; !ok {
			t.Errorf("contracts/crds/manifest.yaml is missing subchart %q; run 'make sync-crds'", dep.Name)
		} else if got != dep.Version {
			t.Errorf("contracts/crds/manifest.yaml pins %s=%s but Chart.yaml requires %s; run 'make sync-crds'",
				dep.Name, got, dep.Version)
		}
	}
	for name := range manifest.Charts {
		if _, ok := declared[name]; !ok {
			t.Errorf("contracts/crds/manifest.yaml pins unknown subchart %q", name)
		}
	}

	listed := map[string]bool{}
	crdGroups := map[string]bool{}
	for subchart, names := range manifest.CRDs {
		dir := filepath.Join(root, "contracts", "crds", subchart)
		for _, name := range names {
			path := filepath.Join(dir, name+".yaml")
			listed[path] = true
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Errorf("manifest lists %s but the snapshot is missing: %v", name, err)
				continue
			}
			var crd crdIdentity
			if err := yaml.Unmarshal(raw, &crd); err != nil {
				t.Errorf("parse %s: %v", path, err)
				continue
			}
			if crd.Kind != "CustomResourceDefinition" {
				t.Errorf("%s kind = %q, want CustomResourceDefinition", path, crd.Kind)
			}
			if crd.Metadata.Name != name {
				t.Errorf("%s metadata.name = %q, want %q", path, crd.Metadata.Name, name)
			}
			if !strings.HasSuffix(crd.Spec.Group, ".scclabs.dev") {
				t.Errorf("%s group = %q, want a *.scclabs.dev API group", path, crd.Spec.Group)
			}
			crdGroups[crd.Spec.Group] = true
		}
	}
	if len(listed) == 0 {
		t.Fatal("contracts/crds/manifest.yaml lists no CRDs")
	}

	// Every snapshot on disk must be accounted for by the manifest so a hand
	// edit cannot smuggle in an unverified contract.
	entries, err := os.ReadDir(filepath.Join(root, "contracts", "crds"))
	if err != nil {
		t.Fatalf("read contracts/crds: %v", err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		files, err := os.ReadDir(filepath.Join(root, "contracts", "crds", entry.Name()))
		if err != nil {
			t.Fatalf("read contracts/crds/%s: %v", entry.Name(), err)
		}
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".yaml") {
				continue
			}
			path := filepath.Join(root, "contracts", "crds", entry.Name(), f.Name())
			if !listed[path] {
				t.Errorf("%s exists but is not listed in manifest.yaml; run 'make sync-crds'", path)
			}
		}
	}

	wantGroups := []string{
		"workspace.scclabs.dev", "datadock.scclabs.dev", "devbox.scclabs.dev", "sshgw.scclabs.dev",
		"egress-proxy.scclabs.dev", "auth.scclabs.dev",
		"fileserver.scclabs.dev", "imgbuild.scclabs.dev", "modeldock.scclabs.dev",
		"metering.scclabs.dev", "training.scclabs.dev", "inference.scclabs.dev", "voltrash.scclabs.dev",
		"obs.scclabs.dev",
	}
	for _, group := range wantGroups {
		if !crdGroups[group] {
			t.Errorf("contracts/crds is missing CRDs for API group %s", group)
		}
	}
	got := make([]string, 0, len(crdGroups))
	for group := range crdGroups {
		got = append(got, group)
	}
	sort.Strings(got)
	t.Logf("pinned CRD groups: %s", strings.Join(got, ", "))
}

// TestK8sProxyTableCoversCRDContracts forces an explicit classification for
// every pinned CRD in the optional native passthrough (D1=B). A new subchart
// CRD fails this test until k8sproxy.Rules lists it as read-only or writable,
// and a stale table entry fails once the CRD disappears.
func TestK8sProxyTableCoversCRDContracts(t *testing.T) {
	root := repoRoot(t)
	manifestRaw, err := os.ReadFile(filepath.Join(root, "contracts", "crds", "manifest.yaml"))
	if err != nil {
		t.Fatalf("read manifest.yaml: %v", err)
	}
	var manifest crdManifest
	if err := yaml.Unmarshal(manifestRaw, &manifest); err != nil {
		t.Fatalf("parse manifest.yaml: %v", err)
	}

	type gvr struct{ group, version, resource string }
	pinned := map[gvr]bool{}
	for subchart, names := range manifest.CRDs {
		for _, name := range names {
			path := filepath.Join(root, "contracts", "crds", subchart, name+".yaml")
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v", path, err)
			}
			var crd crdIdentity
			if err := yaml.Unmarshal(raw, &crd); err != nil {
				t.Fatalf("parse %s: %v", path, err)
			}
			resource, _, ok := strings.Cut(crd.Metadata.Name, ".")
			if !ok {
				t.Fatalf("%s metadata.name %q is not <plural>.<group>", path, crd.Metadata.Name)
			}
			version := ""
			for _, v := range crd.Spec.Versions {
				if v.Storage || version == "" {
					version = v.Name
				}
				if v.Storage {
					break
				}
			}
			if version == "" {
				t.Fatalf("%s declares no served version", path)
			}
			rule, exposed := k8sproxy.Lookup(crd.Spec.Group, version, resource)
			if !exposed {
				t.Errorf("CRD %s is not classified in apiserver/k8sproxy rules; mark it read-only or writable", crd.Metadata.Name)
				continue
			}
			if wantNamespaced := crd.Spec.Scope == "Namespaced"; rule.Namespaced != wantNamespaced {
				t.Errorf("k8sproxy rule %s/%s namespaced=%v, CRD scope=%s",
					crd.Spec.Group, resource, rule.Namespaced, crd.Spec.Scope)
			}
			pinned[gvr{crd.Spec.Group, version, resource}] = true
		}
	}

	for _, rule := range k8sproxy.Rules() {
		if rule.Group == "" {
			// Core resources (PVC) have no *.scclabs.dev contract entry.
			continue
		}
		if !pinned[gvr{rule.Group, rule.Version, rule.Resource}] {
			t.Errorf("k8sproxy rule %s/%s %s has no pinned CRD; remove it or run 'make sync-crds'",
				rule.Group, rule.Version, rule.Resource)
		}
	}
}

// TestOpenAPICoversAllPinnedCRDsAndMatchesProxyRules guarantees that the
// auto-generated OpenAPI 3.1 contract stays in lockstep with both
// contracts/crds/ and apiserver/k8sproxy.Rules(): every whitelisted resource
// has concise REST routes + native schemas, and read-only vs writable verbs
// match the enforcement table.
func TestOpenAPICoversAllPinnedCRDsAndMatchesProxyRules(t *testing.T) {
	crds, err := contracts.LoadCRDs()
	if err != nil {
		t.Fatalf("contracts.LoadCRDs: %v", err)
	}
	doc := api.Build()
	paths := doc["paths"].(map[string]any)
	schemas := doc["components"].(map[string]any)["schemas"].(map[string]any)

	for _, crd := range crds {
		if _, ok := schemas[crd.Kind]; !ok {
			t.Errorf("OpenAPI missing schema for CRD kind %s", crd.Kind)
		}
		if _, ok := schemas[crd.ListKind]; !ok {
			t.Errorf("OpenAPI missing list schema %s", crd.ListKind)
		}
	}

	for _, rule := range k8sproxy.Rules() {
		colPath := "/v1/" + rule.Resource
		if rule.Namespaced {
			colPath = "/v1/namespaces/{namespace}/" + rule.Resource
		}
		colRaw, ok := paths[colPath]
		if !ok {
			t.Errorf("OpenAPI missing concise collection path %s for k8sproxy rule %s/%s", colPath, rule.Group, rule.Resource)
			continue
		}
		col := colRaw.(map[string]any)
		if _, hasGet := col["get"]; !hasGet {
			t.Errorf("OpenAPI %s missing GET", colPath)
		}
		_, hasPost := col["post"]
		if hasPost != rule.Writes {
			t.Errorf("OpenAPI %s POST=%v disagrees with k8sproxy rule Writes=%v", colPath, hasPost, rule.Writes)
		}

		itemPath := colPath + "/{name}"
		itemRaw, ok := paths[itemPath]
		if !ok {
			t.Errorf("OpenAPI missing item path %s", itemPath)
			continue
		}
		item := itemRaw.(map[string]any)
		for _, m := range []string{"put", "patch", "delete"} {
			_, has := item[m]
			if has != rule.Writes {
				t.Errorf("OpenAPI %s %s=%v disagrees with k8sproxy rule Writes=%v", itemPath, strings.ToUpper(m), has, rule.Writes)
			}
		}
	}
}

// TestRenderedApiserverClusterRoleMatchesResourcePolicy renders charts/kubeport
// via `helm template` and ensures kp-apiserver's exact per-group ClusterRole
// rules stay in 1:1 lockstep with contracts.Resources() (zero cross-group
// Cartesian products, read-only metering CRDs never get write RBAC, and
// k8sProxy.enabled=false drops CRD/PVC write verbs).
func TestRenderedApiserverClusterRoleMatchesResourcePolicy(t *testing.T) {
	root := repoRoot(t)
	crds, err := contracts.LoadCRDs()
	if err != nil {
		t.Fatalf("LoadCRDs: %v", err)
	}
	hasStatus := map[string]bool{"/persistentvolumeclaims": true}
	for _, c := range crds {
		hasStatus[c.Group+"/"+c.Plural] = c.HasStatus
	}

	checkMode := func(proxyEnabled bool) {
		flagVal := "false"
		if proxyEnabled {
			flagVal = "true"
		}
		rendered := renderRootChartOffline(t, root, "--set", "api.enabled=true", "--set", "api.k8sProxy.enabled="+flagVal)
		if rendered == "" {
			return
		}
		type rbacDoc struct {
			Kind     string `json:"kind"`
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Rules []struct {
				APIGroups []string `json:"apiGroups"`
				Resources []string `json:"resources"`
				Verbs     []string `json:"verbs"`
			} `json:"rules"`
		}
		got := map[string]map[string]bool{}
		for rawDoc := range strings.SplitSeq(rendered, "\n---") {
			var doc rbacDoc
			if yaml.Unmarshal([]byte(rawDoc), &doc) != nil || doc.Kind != "ClusterRole" || doc.Metadata.Name != "kp-kp-apiserver" {
				continue
			}
			for _, r := range doc.Rules {
				for _, g := range r.APIGroups {
					for _, res := range r.Resources {
						key := g + "/" + res
						if got[key] == nil {
							got[key] = map[string]bool{}
						}
						for _, v := range r.Verbs {
							got[key][v] = true
						}
					}
				}
			}
		}

		for _, p := range contracts.Resources() {
			key := p.Group + "/" + p.Resource
			verbs := got[key]
			if !verbs["get"] || !verbs["list"] || !verbs["watch"] {
				t.Errorf("k8sProxy=%v: ClusterRole missing get/list/watch on %s (got %v)", proxyEnabled, key, verbs)
			}
			wantWrite := proxyEnabled && p.Writes
			if verbs["create"] != wantWrite || verbs["delete"] != wantWrite || verbs["update"] != wantWrite {
				t.Errorf("k8sProxy=%v: ClusterRole write verbs on %s = %v, wantWrite=%v", proxyEnabled, key, verbs, wantWrite)
			}
			if hasStatus[key] && !got[key+"/status"]["get"] {
				t.Errorf("k8sProxy=%v: ClusterRole missing status get on %s/status", proxyEnabled, key)
			}
			if !hasStatus[key] && len(got[key+"/status"]) > 0 {
				t.Errorf("k8sProxy=%v: ClusterRole grants phantom %s/status", proxyEnabled, key)
			}
		}
	}

	checkMode(true)
	checkMode(false)
}

// TestTenantRBACMatchesResourcePolicy keeps the impersonated tenant ClusterRole
// (charts/kubeport/templates/tenant-rbac.yaml) an exact mirror of
// contracts.Resources(): tenant-writable namespaced resources get write verbs,
// AdminWriteOnly and read-only ones get read verbs only, status is readable,
// and nothing else (no wildcards, no cluster-scoped or unlisted resources).
// It is the second line of defense when kp-apiserver impersonates a tenant.
func TestTenantRBACMatchesResourcePolicy(t *testing.T) {
	root := repoRoot(t)
	raw, err := os.ReadFile(filepath.Join(root, "charts", "kubeport", "templates", "tenant-rbac.yaml"))
	if err != nil {
		t.Fatalf("read tenant-rbac.yaml: %v", err)
	}
	// Keep only the rules: block; template directives sit outside of it.
	var body []string
	inRules := false
	for _, line := range strings.Split(string(raw), "\n") {
		switch {
		case strings.HasPrefix(line, "rules:"):
			inRules = true
		case inRules && strings.HasPrefix(strings.TrimSpace(line), "{{"):
			inRules = false
		case inRules:
			body = append(body, line)
		}
	}
	var rules []struct {
		APIGroups []string `json:"apiGroups"`
		Resources []string `json:"resources"`
		Verbs     []string `json:"verbs"`
	}
	if err := yaml.Unmarshal([]byte(strings.Join(body, "\n")), &rules); err != nil {
		t.Fatalf("parse tenant-rbac.yaml rules: %v", err)
	}

	got := map[string]string{} // group/resource -> sorted verbs
	for _, r := range rules {
		verbs := append([]string(nil), r.Verbs...)
		sort.Strings(verbs)
		for _, g := range r.APIGroups {
			for _, res := range r.Resources {
				if g == "*" || res == "*" || strings.HasSuffix(res, "/*") {
					t.Errorf("tenant-rbac.yaml must not use wildcards (group %q resource %q)", g, res)
				}
				key := g + "/" + res
				if _, dup := got[key]; dup {
					t.Errorf("tenant-rbac.yaml grants %s more than once", key)
				}
				got[key] = strings.Join(verbs, ",")
			}
		}
	}

	crds, err := contracts.LoadCRDs()
	if err != nil {
		t.Fatalf("LoadCRDs: %v", err)
	}
	hasStatus := map[string]bool{"/persistentvolumeclaims": true}
	for _, c := range crds {
		hasStatus[c.Group+"/"+c.Plural] = c.HasStatus
	}

	const (
		readVerbs  = "get,list,watch"
		writeVerbs = "create,delete,get,list,patch,update,watch"
	)
	want := map[string]string{
		// Workload :logs/:exec/:diagnose run as the tenant.
		"/pods":      readVerbs,
		"/pods/log":  readVerbs,
		"/events":    readVerbs,
		"/pods/exec": "create,get",
	}
	for _, p := range contracts.Resources() {
		if !p.Namespaced {
			continue // cluster-scoped resources are cluster-admin only at the gateway
		}
		key := p.Group + "/" + p.Resource
		if p.Writes && !p.AdminWriteOnly {
			want[key] = writeVerbs
		} else {
			want[key] = readVerbs
		}
		if hasStatus[key] {
			want[key+"/status"] = "get"
		}
	}

	for key, verbs := range want {
		if got[key] != verbs {
			t.Errorf("tenant-rbac.yaml %s verbs = %q, want %q (contracts/policy.go)", key, got[key], verbs)
		}
	}
	for key := range got {
		if _, ok := want[key]; !ok {
			t.Errorf("tenant-rbac.yaml grants %s, which contracts/policy.go does not expose to tenants", key)
		}
	}
}

// TestTenantAdminRBACMatchesResourcePolicy keeps the impersonated
// workspace-admin ClusterRole (charts/kubeport/templates/tenant-rbac-admin.yaml)
// limited to exactly the AdminWriteOnly namespaced resources of
// contracts/policy.go: the extra grant on top of kubeport:namespace-member must
// never widen to tenant-writable or cluster-scoped kinds.
func TestTenantAdminRBACMatchesResourcePolicy(t *testing.T) {
	root := repoRoot(t)
	raw, err := os.ReadFile(filepath.Join(root, "charts", "kubeport", "templates", "tenant-rbac-admin.yaml"))
	if err != nil {
		t.Fatalf("read tenant-rbac-admin.yaml: %v", err)
	}
	var body []string
	inRules := false
	for _, line := range strings.Split(string(raw), "\n") {
		switch {
		case strings.HasPrefix(line, "rules:"):
			inRules = true
		case inRules && strings.HasPrefix(strings.TrimSpace(line), "{{"):
			inRules = false
		case inRules:
			body = append(body, line)
		}
	}
	var rules []struct {
		APIGroups []string `json:"apiGroups"`
		Resources []string `json:"resources"`
		Verbs     []string `json:"verbs"`
	}
	if err := yaml.Unmarshal([]byte(strings.Join(body, "\n")), &rules); err != nil {
		t.Fatalf("parse tenant-rbac-admin.yaml rules: %v", err)
	}

	writeVerbs := []string{"create", "delete", "get", "list", "patch", "update", "watch"}
	sort.Strings(writeVerbs)
	got := map[string]string{}
	for _, r := range rules {
		verbs := append([]string(nil), r.Verbs...)
		sort.Strings(verbs)
		for _, g := range r.APIGroups {
			for _, res := range r.Resources {
				if g == "*" || res == "*" {
					t.Errorf("tenant-rbac-admin.yaml must not use wildcards (group %q resource %q)", g, res)
				}
				got[g+"/"+res] = strings.Join(verbs, ",")
			}
		}
	}

	want := map[string]string{}
	for _, p := range contracts.Resources() {
		if p.Namespaced && p.Writes && p.AdminWriteOnly {
			want[p.Group+"/"+p.Resource] = strings.Join(writeVerbs, ",")
		}
	}
	for key, verbs := range want {
		if got[key] != verbs {
			t.Errorf("tenant-rbac-admin.yaml %s verbs = %q, want %q (contracts/policy.go)", key, got[key], verbs)
		}
	}
	for key := range got {
		if _, ok := want[key]; !ok {
			t.Errorf("tenant-rbac-admin.yaml grants %s, which is not an admin-writable namespaced kind in contracts/policy.go", key)
		}
	}
}

// TestTenantViewerRBACMatchesResourcePolicy keeps kubeport:namespace-viewer
// strictly read-only across namespaced whitelisted kinds, with zero write verbs
// and zero pods/exec.
func TestTenantViewerRBACMatchesResourcePolicy(t *testing.T) {
	root := repoRoot(t)
	raw, err := os.ReadFile(filepath.Join(root, "charts", "kubeport", "templates", "tenant-rbac-view.yaml"))
	if err != nil {
		t.Fatalf("read tenant-rbac-view.yaml: %v", err)
	}
	var body []string
	inRules := false
	for _, line := range strings.Split(string(raw), "\n") {
		switch {
		case strings.HasPrefix(line, "rules:"):
			inRules = true
		case inRules && strings.HasPrefix(strings.TrimSpace(line), "{{"):
			inRules = false
		case inRules:
			body = append(body, line)
		}
	}
	var rules []struct {
		APIGroups []string `json:"apiGroups"`
		Resources []string `json:"resources"`
		Verbs     []string `json:"verbs"`
	}
	if err := yaml.Unmarshal([]byte(strings.Join(body, "\n")), &rules); err != nil {
		t.Fatalf("parse tenant-rbac-view.yaml rules: %v", err)
	}

	got := map[string]string{}
	for _, r := range rules {
		verbs := append([]string(nil), r.Verbs...)
		sort.Strings(verbs)
		for _, g := range r.APIGroups {
			for _, res := range r.Resources {
				if g == "*" || res == "*" {
					t.Errorf("tenant-rbac-view.yaml must not use wildcards (group %q resource %q)", g, res)
				}
				key := g + "/" + res
				if _, dup := got[key]; dup {
					t.Errorf("tenant-rbac-view.yaml grants %s more than once", key)
				}
				got[key] = strings.Join(verbs, ",")
			}
		}
	}

	crds, err := contracts.LoadCRDs()
	if err != nil {
		t.Fatalf("LoadCRDs: %v", err)
	}
	hasStatus := map[string]bool{"/persistentvolumeclaims": true}
	for _, c := range crds {
		hasStatus[c.Group+"/"+c.Plural] = c.HasStatus
	}

	const readVerbs = "get,list,watch"
	want := map[string]string{
		"/pods":     readVerbs,
		"/pods/log": readVerbs,
		"/events":   readVerbs,
	}
	for _, p := range contracts.Resources() {
		if !p.Namespaced {
			continue
		}
		key := p.Group + "/" + p.Resource
		want[key] = readVerbs
		if hasStatus[key] {
			want[key+"/status"] = "get"
		}
	}
	for key, verbs := range want {
		if got[key] != verbs {
			t.Errorf("tenant-rbac-view.yaml %s verbs = %q, want %q", key, got[key], verbs)
		}
	}
	for key := range got {
		if _, ok := want[key]; !ok {
			t.Errorf("tenant-rbac-view.yaml grants %s, which must not be granted to read-only viewers", key)
		}
	}
}

// TestAgentFriendlyCRDContracts enforces baseline Agent usability on core
// tenant workload CRDs: concise `kubectl get` printer columns and non-empty
// descriptions on required spec fields (including nested objects) so
// `kubectl explain` produces actionable guidance for coding/ops agents.
func TestAgentFriendlyCRDContracts(t *testing.T) {
	root := repoRoot(t)
	coreCRDs := []string{
		filepath.Join("training", "traintasks.training.scclabs.dev.yaml"),
		filepath.Join("devbox", "devboxes.devbox.scclabs.dev.yaml"),
		filepath.Join("inference", "inferencedeployments.inference.scclabs.dev.yaml"),
		filepath.Join("modeldock", "models.modeldock.scclabs.dev.yaml"),
		filepath.Join("datadock", "datasets.datadock.scclabs.dev.yaml"),
	}

	type printerCol struct {
		Name     string `json:"name"`
		JSONPath string `json:"jsonPath"`
	}
	type rawCRD struct {
		Spec struct {
			Versions []struct {
				Name                     string         `json:"name"`
				Storage                  bool           `json:"storage"`
				AdditionalPrinterColumns []printerCol   `json:"additionalPrinterColumns"`
				Schema                   map[string]any `json:"schema"`
			} `json:"versions"`
		} `json:"spec"`
	}

	// Known upstream nested required fields currently missing descriptions in
	// pinned subchart CRDs (contracts/crds/ is generated and must not be
	// hand-edited). This ratchet prevents any new undocumented required field
	// from regressing and forces cleanup as upstream CRDs add descriptions.
	knownMissingNested := map[string]bool{
		"inference/inferencedeployments.inference.scclabs.dev.yaml:spec.autoscaling.cronSchedules[].endHourUTC":                        true,
		"inference/inferencedeployments.inference.scclabs.dev.yaml:spec.autoscaling.cronSchedules[].name":                              true,
		"inference/inferencedeployments.inference.scclabs.dev.yaml:spec.autoscaling.cronSchedules[].startHourUTC":                      true,
		"inference/inferencedeployments.inference.scclabs.dev.yaml:spec.autoscaling.maxReplicas":                                       true,
		"inference/inferencedeployments.inference.scclabs.dev.yaml:spec.engine.image":                                                  true,
		"inference/inferencedeployments.inference.scclabs.dev.yaml:spec.extraPorts[].name":                                             true,
		"inference/inferencedeployments.inference.scclabs.dev.yaml:spec.extraPorts[].port":                                             true,
		"inference/inferencedeployments.inference.scclabs.dev.yaml:spec.networkPolicy.extraIngressRules[].ports[].name":                true,
		"inference/inferencedeployments.inference.scclabs.dev.yaml:spec.networkPolicy.extraIngressRules[].ports[].port":                true,
		"inference/inferencedeployments.inference.scclabs.dev.yaml:spec.topology.decodePool.autoscaling.cronSchedules[].endHourUTC":    true,
		"inference/inferencedeployments.inference.scclabs.dev.yaml:spec.topology.decodePool.autoscaling.cronSchedules[].name":          true,
		"inference/inferencedeployments.inference.scclabs.dev.yaml:spec.topology.decodePool.autoscaling.cronSchedules[].startHourUTC":  true,
		"inference/inferencedeployments.inference.scclabs.dev.yaml:spec.topology.decodePool.autoscaling.maxReplicas":                   true,
		"inference/inferencedeployments.inference.scclabs.dev.yaml:spec.topology.prefillPool.autoscaling.cronSchedules[].endHourUTC":   true,
		"inference/inferencedeployments.inference.scclabs.dev.yaml:spec.topology.prefillPool.autoscaling.cronSchedules[].name":         true,
		"inference/inferencedeployments.inference.scclabs.dev.yaml:spec.topology.prefillPool.autoscaling.cronSchedules[].startHourUTC": true,
		"inference/inferencedeployments.inference.scclabs.dev.yaml:spec.topology.prefillPool.autoscaling.maxReplicas":                  true,
		"inference/inferencedeployments.inference.scclabs.dev.yaml:spec.volumes[].mountPath":                                           true,
		"inference/inferencedeployments.inference.scclabs.dev.yaml:spec.volumes[].name":                                                true,
		"modeldock/models.modeldock.scclabs.dev.yaml:spec.versions[].lineage.evaluations[].benchmark":                                  true,
		"modeldock/models.modeldock.scclabs.dev.yaml:spec.versions[].lineage.evaluations[].score":                                      true,
	}
	seenKnownMissing := map[string]bool{}

	var checkRequiredDescriptions func(crdFile, path string, schema map[string]any)
	checkRequiredDescriptions = func(crdFile, path string, schema map[string]any) {
		props, _ := schema["properties"].(map[string]any)
		if len(props) == 0 {
			return
		}
		reqSet := map[string]bool{}
		if reqRaw, ok := schema["required"].([]any); ok {
			for _, item := range reqRaw {
				if s, ok := item.(string); ok {
					reqSet[s] = true
				}
			}
		}
		for k, rawChild := range props {
			child, ok := rawChild.(map[string]any)
			if !ok {
				continue
			}
			childPath := path + "." + k
			if reqSet[k] {
				desc, _ := child["description"].(string)
				if strings.TrimSpace(desc) == "" {
					key := filepath.ToSlash(crdFile) + ":" + childPath
					if knownMissingNested[key] {
						seenKnownMissing[key] = true
					} else {
						t.Errorf("%s required field %s is missing a description (needed for kubectl explain)", crdFile, childPath)
					}
				}
			}
			checkRequiredDescriptions(crdFile, childPath, child)
			if items, ok := child["items"].(map[string]any); ok {
				checkRequiredDescriptions(crdFile, childPath+"[]", items)
			}
		}
	}

	for _, rel := range coreCRDs {
		full := filepath.Join(root, "contracts", "crds", rel)
		raw, err := os.ReadFile(full)
		if err != nil {
			t.Fatalf("read %s: %v", full, err)
		}
		var doc rawCRD
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("parse %s: %v", full, err)
		}
		foundStorage := false
		for _, v := range doc.Spec.Versions {
			if !v.Storage && len(doc.Spec.Versions) > 1 {
				continue
			}
			foundStorage = true
			if len(v.AdditionalPrinterColumns) < 2 {
				t.Errorf("%s (%s) must declare at least 2 additionalPrinterColumns for concise kubectl get output", rel, v.Name)
			}
			hasStatusCol := false
			for _, col := range v.AdditionalPrinterColumns {
				if strings.HasPrefix(col.JSONPath, ".status.") {
					hasStatusCol = true
					break
				}
			}
			if !hasStatusCol {
				t.Errorf("%s (%s) must expose at least one .status.* additionalPrinterColumn", rel, v.Name)
			}
			oapi, _ := v.Schema["openAPIV3Schema"].(map[string]any)
			props, _ := oapi["properties"].(map[string]any)
			if specSchema, ok := props["spec"].(map[string]any); ok {
				checkRequiredDescriptions(rel, "spec", specSchema)
			}
		}
		if !foundStorage {
			t.Errorf("%s has no storage version", rel)
		}
	}
	for key := range knownMissingNested {
		if !seenKnownMissing[key] {
			t.Errorf("upstream CRD now documents %s; remove it from knownMissingNested ratchet", key)
		}
	}
}

// TestAgentSkillExamplesMatchContracts ensures skills/kubeport/SKILL.md and its
// generated examples stay in lockstep with contracts/examples.go and satisfy
// required fields of the pinned CRD OpenAPI schemas.
func TestAgentSkillExamplesMatchContracts(t *testing.T) {
	root := repoRoot(t)
	skillPath := filepath.Join(root, "skills", "kubeport", "SKILL.md")
	if info, err := os.Stat(skillPath); err != nil || info.Size() == 0 {
		t.Fatalf("missing or empty %s: %v", skillPath, err)
	}

	crds, err := contracts.LoadCRDs()
	if err != nil {
		t.Fatalf("contracts.LoadCRDs: %v", err)
	}
	examplesDir := filepath.Join(root, "skills", "kubeport", "examples")
	expected := map[string]bool{}

	for i := range crds {
		c := &crds[i]
		p, ok := contracts.LookupResource(c.Group, c.Version, c.Plural)
		if !ok || !p.Namespaced || !p.Writes || p.AdminWriteOnly {
			continue
		}
		fname := c.Plural + ".yaml"
		expected[fname] = true
		path := filepath.Join(examplesDir, fname)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("missing skill example %s (run `make sync-skills`): %v", path, err)
			continue
		}
		var doc map[string]any
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			t.Errorf("parse %s: %v", path, err)
			continue
		}
		wantAPIVersion := c.Group + "/" + c.Version
		if doc["apiVersion"] != wantAPIVersion {
			t.Errorf("%s apiVersion = %v, want %s", fname, doc["apiVersion"], wantAPIVersion)
		}
		if doc["kind"] != c.Kind {
			t.Errorf("%s kind = %v, want %s", fname, doc["kind"], c.Kind)
		}
		specObj, _ := doc["spec"].(map[string]any)
		props, _ := c.Schema["properties"].(map[string]any)
		specSchema, _ := props["spec"].(map[string]any)
		if reqRaw, ok := specSchema["required"].([]any); ok {
			for _, item := range reqRaw {
				reqField, _ := item.(string)
				if reqField != "" {
					if _, present := specObj[reqField]; !present {
						t.Errorf("%s missing required spec field %q", fname, reqField)
					}
				}
			}
		}
	}

	entries, err := os.ReadDir(examplesDir)
	if err != nil {
		t.Fatalf("read %s: %v", examplesDir, err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		if !expected[e.Name()] {
			t.Errorf("stale skill example %s (run `make sync-skills`)", filepath.Join(examplesDir, e.Name()))
		}
	}
}
