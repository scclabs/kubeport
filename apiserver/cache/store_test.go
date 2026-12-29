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

package cache

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/rest"

	"github.com/scclabs/kubeport/pkg/domain"
)

func TestStoreCapabilitiesAndPlatformConfig(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/namespaces/kubeport-system/configmaps/workspace-platform":
			_, _ = w.Write([]byte(`{
				"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"workspace-platform","namespace":"kubeport-system"},
				"data":{"config.yaml":"trashRetention: 48h\nstorage:\n  sharedVolume:\n    storageClassName: shared-vast-cs\n    defaultSize: 20Gi\ningress:\n  domain: dev1.example.com\n  port: 7443\n"}
			}`))
		case "/api/v1/namespaces/kubeport-system/configmaps/kp-fileserver-config":
			_, _ = w.Write([]byte(`{
				"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"kp-fileserver-config","namespace":"kubeport-system"},
				"data":{"config.yaml":"fileServer:\n  idleTimeout: 30m\n"}
			}`))
		case "/apis/storage.k8s.io/v1/storageclasses":
			_, _ = w.Write([]byte(`{
				"apiVersion":"storage.k8s.io/v1","kind":"StorageClassList",
				"items":[
					{"metadata":{"name":"shared-vast-cs"},"provisioner":"csi.vastdata.com"},
					{"metadata":{"name":"block-nvme","annotations":{"storageclass.kubernetes.io/is-default-class":"true"}},"provisioner":"rbd.csi.ceph.com"}
				]
			}`))
		case "/apis/sshgw.scclabs.dev/v1alpha1/sshgateways":
			_, _ = w.Write([]byte(`{"apiVersion":"sshgw.scclabs.dev/v1alpha1","kind":"SSHGatewayList","items":[]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	dyn, err := dynamic.NewForConfig(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	cat := domain.NewCatalog(
		domain.Kind{Name: "instancetype", Kind: "InstanceType", Group: "workspace.scclabs.dev", Version: "v1alpha1", Plural: "instancetypes"},
		domain.Kind{Name: "devbox", Kind: "DevBox", Group: "devbox.scclabs.dev", Version: "v1alpha1", Plural: "devboxes", Namespaced: true},
		domain.Kind{Name: "fileserver", Kind: "FileServer", Group: "fileserver.scclabs.dev", Version: "v1alpha1", Plural: "fileservers", Namespaced: true},
	)
	st := NewStore(&StoreConfig{
		ClusterName: "bz1-dev1",
		Kinds:       cat,
		Dynamic:     dyn,
	})

	caps := st.Capabilities(t.Context())
	if caps.Cluster != "bz1-dev1" {
		t.Fatalf("cluster = %q, want bz1-dev1", caps.Cluster)
	}
	if !caps.Modules["workspace"] || !caps.Modules["devbox"] || !caps.Modules["fileserver"] || !caps.Modules["voltrash"] {
		t.Fatalf("expected enabled modules, got %+v", caps.Modules)
	}
	if caps.Modules["inference"] || caps.Modules["training"] || caps.Modules["harbor"] {
		t.Fatalf("expected disabled modules inference/training/harbor, got %+v", caps.Modules)
	}
	if caps.Features["images"] || caps.Features["imageRobots"] {
		t.Fatalf("expected disabled harbor features when HarborEnabled=false, got %+v", caps.Features)
	}
	stHarbor := NewStore(&StoreConfig{
		ClusterName:   "bz1-dev1",
		HarborEnabled: true,
		Kinds:         cat,
		Dynamic:       dyn,
	})
	capsHarbor := stHarbor.Capabilities(t.Context())
	if !capsHarbor.Modules["harbor"] || !capsHarbor.Features["images"] || !capsHarbor.Features["imageRobots"] {
		t.Fatalf("expected harbor module and features enabled, got modules=%+v features=%+v", capsHarbor.Modules, capsHarbor.Features)
	}
	if caps.Defaults.StorageClass != "block-nvme" || caps.Defaults.SharedStorageClass != "shared-vast-cs" || caps.Defaults.TrashRetention != "48h" {
		t.Fatalf("unexpected defaults: %+v", caps.Defaults)
	}
}

func TestSharedStorageClassNeverFallsBackToBlock(t *testing.T) {
	scs := `{
		"apiVersion":"storage.k8s.io/v1","kind":"StorageClassList",
		"items":[
			{"metadata":{"name":"block-nvme","annotations":{"storageclass.kubernetes.io/is-default-class":"true"}},"provisioner":"rbd.csi.ceph.com"},
			{"metadata":{"name":"shared-vast-cs"},"provisioner":"csi.vastdata.com"}
		]
	}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/apis/storage.k8s.io/v1/storageclasses" {
			_, _ = w.Write([]byte(scs))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	dyn, err := dynamic.NewForConfig(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	st := NewStore(&StoreConfig{Dynamic: dyn})
	pc := st.PlatformConfig(t.Context())
	if pc.StorageClass != "block-nvme" {
		t.Fatalf("StorageClass = %q, want block-nvme", pc.StorageClass)
	}
	if pc.SharedStorageClass != "shared-vast-cs" {
		t.Fatalf("SharedStorageClass = %q, want shared-vast-cs (auto-detected RWX)", pc.SharedStorageClass)
	}
	catalog := st.StorageClasses(t.Context())
	if len(catalog) != 2 {
		t.Fatalf("catalog = %+v, want 2 classes", catalog)
	}
	for i := range catalog {
		if catalog[i].Name == "shared-vast-cs" && !catalog[i].IsDefaultShared {
			t.Fatalf("shared-vast-cs should be marked default shared: %+v", catalog[i])
		}
	}
}

func TestSharedStorageClassStaysEmptyWithoutRWX(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/apis/storage.k8s.io/v1/storageclasses" {
			_, _ = w.Write([]byte(`{
				"apiVersion":"storage.k8s.io/v1","kind":"StorageClassList",
				"items":[{"metadata":{"name":"block-nvme","annotations":{"storageclass.kubernetes.io/is-default-class":"true"}},"provisioner":"rbd.csi.ceph.com"}]
			}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	dyn, err := dynamic.NewForConfig(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	st := NewStore(&StoreConfig{Dynamic: dyn})
	pc := st.PlatformConfig(t.Context())
	if pc.StorageClass != "block-nvme" {
		t.Fatalf("StorageClass = %q, want block-nvme", pc.StorageClass)
	}
	if pc.SharedStorageClass != "" {
		t.Fatalf("SharedStorageClass = %q, want empty when no RWX class exists", pc.SharedStorageClass)
	}
}

// TestFeatureRulesAreSingleSourceOfTruth ensures the runtime gate and the
// published capability matrix evaluate the same declarative table. They used
// to be maintained as two parallel switches and could drift silently.
func TestFeatureRulesAreSingleSourceOfTruth(t *testing.T) {
	seen := map[string]bool{}
	var catalog []domain.Kind
	for _, rule := range featureRules {
		if seen[rule.name] {
			t.Fatalf("duplicate feature rule %q", rule.name)
		}
		seen[rule.name] = true
		for _, probe := range rule.probes {
			catalog = append(catalog, domain.Kind{
				Group: probe.group, Version: "v1alpha1", Plural: probe.plural,
			})
		}
	}
	st := NewStore(&StoreConfig{Kinds: domain.NewCatalog(catalog...)})
	caps := st.Capabilities(t.Context())
	if len(caps.Features) != len(featureRules) {
		t.Fatalf("Capabilities published %d features, table declares %d: %+v",
			len(caps.Features), len(featureRules), caps.Features)
	}
	for _, rule := range featureRules {
		got, published := st.FeatureEnabled(t.Context(), rule.name), caps.Features[rule.name]
		if got != published {
			t.Errorf("FeatureEnabled(%q)=%v but Capabilities reports %v", rule.name, got, published)
		}
	}
	if !st.FeatureEnabled(t.Context(), "volumes") || !st.FeatureEnabled(t.Context(), "diagnose") {
		t.Error("core features volumes and diagnose must always be enabled")
	}
	if st.FeatureEnabled(t.Context(), "no-such-feature") {
		t.Error("unknown features must be disabled")
	}
}

func TestShouldCacheResourceAllowlist(t *testing.T) {
	allowed := [][2]string{
		{"workspace.scclabs.dev", "workspaces"},
		{"workspace.scclabs.dev", "instancetypes"},
		{"workspace.scclabs.dev", "resourcepools"},
		{"datadock.scclabs.dev", "datasets"},
		{"devbox.scclabs.dev", "devboxes"},
		{"egress-proxy.scclabs.dev", "egressproxies"},
		{"auth.scclabs.dev", "httpaccesspolicies"},
		{"sshgw.scclabs.dev", "sshroutes"},
		{"fileserver.scclabs.dev", "fileservers"},
		{"imgbuild.scclabs.dev", "imagebuilds"},
		{"modeldock.scclabs.dev", "models"},
		{"training.scclabs.dev", "traintasks"},
		{"inference.scclabs.dev", "inferencedeployments"},
		{"metering.scclabs.dev", "resourceusagesummaries"},
		{"voltrash.scclabs.dev", "trashedvolumes"},
		{"obs.scclabs.dev", "tenantalertrules"},
		{"apps", "deployments"},
		{"apps", "replicasets"},
		{"apps", "statefulsets"},
		{"batch", "jobs"},
		{"kueue.x-k8s.io", "workloads"},
		{"trainer.kubeflow.org", "trainjobs"},
		{"jobset.x-k8s.io", "jobsets"},
		{"leaderworkerset.x-k8s.io", "leaderworkersets"},
	}
	for _, pair := range allowed {
		if !ShouldCacheResource(pair[0], pair[1]) {
			t.Errorf("ShouldCacheResource(%q, %q) = false, want true", pair[0], pair[1])
		}
	}
	// Sibling resources in shared API groups that are NOT granted in kp-apiserver ClusterRole
	// must NEVER start informers (otherwise HasSynced() fails under least-privilege RBAC).
	disallowed := [][2]string{
		{"apps", "daemonsets"},
		{"apps", "controllerrevisions"},
		{"batch", "cronjobs"},
		{"kueue.x-k8s.io", "clusterqueues"},
		{"kueue.x-k8s.io", "cohorts"},
		{"kueue.x-k8s.io", "localqueues"},
		{"kueue.x-k8s.io", "resourceflavors"},
		{"kueue.x-k8s.io", "topologies"},
		{"kueue.x-k8s.io", "admissionchecks"},
		{"trainer.kubeflow.org", "trainingruntimes"},
		{"trainer.kubeflow.org", "clustertrainingruntimes"},
		{"nodehealth.scclabs.dev", "nodereports"},
		{"rbac.authorization.k8s.io", "clusterroles"},
		{"cert-manager.io", "certificates"},
	}
	for _, pair := range disallowed {
		if ShouldCacheResource(pair[0], pair[1]) {
			t.Errorf("ShouldCacheResource(%q, %q) = true, want false", pair[0], pair[1])
		}
	}
}

func TestStoreInformerTransformStripsMetadataAndScopesConfigMaps(t *testing.T) {
	listMapping := map[schema.GroupVersionResource]string{
		GVRNamespaces:   "NamespaceList",
		GVRPods:         "PodList",
		GVRPVCs:         "PersistentVolumeClaimList",
		GVREvents:       "EventList",
		GVRConfigMaps:   "ConfigMapList",
		GVRStorageClass: "StorageClassList",
		GVRReplicaSets:  "ReplicaSetList",
		GVRStatefulSets: "StatefulSetList",
		GVRDeployments:  "DeploymentList",
		GVRJobs:         "JobList",
		GVRDevBoxes:     "DevBoxList",
	}

	pod := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata": map[string]any{
			"name":      "pod-1",
			"namespace": "team-a",
			"managedFields": []any{
				map[string]any{"manager": "kubelet", "operation": "Update"},
			},
			"annotations": map[string]any{
				kubectlLastAppliedAnnotation: `{"big":"json"}`,
				"custom/keep":                "yes",
			},
		},
	}}
	devbox := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "devbox.scclabs.dev/v1alpha1",
		"kind":       "DevBox",
		"metadata": map[string]any{
			"name":      "box-1",
			"namespace": "team-a",
			"managedFields": []any{
				map[string]any{"manager": "kubectl", "operation": "Apply"},
			},
			"annotations": map[string]any{
				kubectlLastAppliedAnnotation: `{"apiVersion":"devbox.scclabs.dev/v1alpha1"}`,
			},
		},
	}}
	sysCM := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata": map[string]any{
			"name":      "workspace-platform",
			"namespace": "kubeport-system",
			"managedFields": []any{
				map[string]any{"manager": "helm"},
			},
		},
		"data": map[string]any{"config.yaml": "trashRetention: 24h\n"},
	}}
	tenantCM := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata": map[string]any{
			"name":      "user-secret-ish-cm",
			"namespace": "team-a",
		},
		"data": map[string]any{"foo": "bar"},
	}}

	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(
		runtime.NewScheme(),
		listMapping,
		pod, sysCM, tenantCM,
	)
	if _, err := dyn.Resource(GVRDevBoxes).Namespace("team-a").Create(t.Context(), devbox, metav1.CreateOptions{}); err != nil {
		t.Fatalf("seed devbox: %v", err)
	}
	cat := domain.NewCatalog(domain.Kind{
		Name: "devbox", Kind: "DevBox", Group: "devbox.scclabs.dev", Version: "v1alpha1", Plural: "devboxes", Namespaced: true,
	})
	st := NewStore(&StoreConfig{
		ClusterName:     "test",
		SystemNamespace: "kubeport-system",
		Kinds:           cat,
		Dynamic:         dyn,
	})

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	st.Start(ctx)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st.mu.RLock()
		podsInf := st.informers[GVRPods]
		dbInf := st.informers[GVRDevBoxes]
		cmInf := st.informers[GVRConfigMaps]
		st.mu.RUnlock()
		if podsInf != nil && podsInf.Informer().HasSynced() &&
			dbInf != nil && dbInf.Informer().HasSynced() &&
			cmInf != nil && cmInf.Informer().HasSynced() {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	gotPod, err := st.Get(ctx, GVRPods, "team-a", "pod-1")
	if err != nil {
		t.Fatalf("Get Pod: %v", err)
	}
	podMeta := gotPod.Object["metadata"].(map[string]any)
	if _, ok := podMeta["managedFields"]; ok {
		t.Fatalf("Pod managedFields should be stripped from informer cache: %+v", podMeta)
	}
	podAnn := gotPod.GetAnnotations()
	if _, ok := podAnn[kubectlLastAppliedAnnotation]; ok {
		t.Fatalf("Pod last-applied-configuration should be stripped: %+v", podAnn)
	}
	if podAnn["custom/keep"] != "yes" {
		t.Fatalf("Pod unrelated annotation should be preserved: %+v", podAnn)
	}

	gotBox, err := st.Get(ctx, GVRDevBoxes, "team-a", "box-1")
	if err != nil {
		t.Fatalf("Get DevBox: %v", err)
	}
	boxMeta := gotBox.Object["metadata"].(map[string]any)
	if _, ok := boxMeta["managedFields"]; ok {
		t.Fatalf("DevBox managedFields should be stripped: %+v", boxMeta)
	}
	if _, ok := boxMeta["annotations"]; ok {
		t.Fatalf("empty DevBox annotations map should be deleted after stripping last-applied-configuration: %+v", boxMeta)
	}

	// ConfigMap informer must be scoped to SystemNamespace only.
	st.mu.RLock()
	cmInf := st.informers[GVRConfigMaps]
	st.mu.RUnlock()
	cachedCMs, err := cmInf.Lister().List(labels.Everything())
	if err != nil {
		t.Fatalf("List cached ConfigMaps: %v", err)
	}
	if len(cachedCMs) != 1 {
		t.Fatalf("cached ConfigMaps count = %d, want 1 (kubeport-system only)", len(cachedCMs))
	}
	gotCM := cachedCMs[0].(*unstructured.Unstructured)
	if gotCM.GetNamespace() != "kubeport-system" || gotCM.GetName() != "workspace-platform" {
		t.Fatalf("unexpected cached ConfigMap: %s/%s", gotCM.GetNamespace(), gotCM.GetName())
	}
	if _, ok := gotCM.Object["managedFields"]; ok {
		t.Fatalf("ConfigMap managedFields should be stripped")
	}
	if _, ok := gotCM.Object["metadata"].(map[string]any)["managedFields"]; ok {
		t.Fatalf("ConfigMap metadata.managedFields should be stripped")
	}
}
