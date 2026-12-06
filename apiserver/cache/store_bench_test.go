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
	"fmt"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	toolscache "k8s.io/client-go/tools/cache"

	"github.com/scclabs/kubeport/pkg/kinds"
)

func newSyncedBenchStore(b *testing.B, numPods int) *Store {
	b.Helper()
	objs := make([]runtime.Object, 0, numPods+10)

	cm := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata":   map[string]any{"name": "workspace-platform", "namespace": "kubeport-system", "resourceVersion": "1"},
		"data": map[string]any{
			"config.yaml": "trashRetention: 24h\nstorage:\n  defaultStorageClass: block-nvme\n  sharedVolume:\n    storageClassName: shared-fs\n",
		},
	}}
	sc1 := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion":  "storage.k8s.io/v1",
		"kind":        "StorageClass",
		"metadata":    map[string]any{"name": "block-nvme", "resourceVersion": "1", "annotations": map[string]any{"storageclass.kubernetes.io/is-default-class": "true"}},
		"provisioner": "rbd.csi.ceph.com",
	}}
	sc2 := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion":  "storage.k8s.io/v1",
		"kind":        "StorageClass",
		"metadata":    map[string]any{"name": "shared-fs", "resourceVersion": "1"},
		"provisioner": "csi.vastdata.com",
	}}
	objs = append(objs, cm, sc1, sc2)

	for i := range numPods {
		objs = append(objs, &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "v1",
			"kind":       "Pod",
			"metadata": map[string]any{
				"name":      fmt.Sprintf("pod-%05d", i),
				"namespace": "team-a",
				"ownerReferences": []any{
					map[string]any{"apiVersion": "apps/v1", "kind": "StatefulSet", "name": fmt.Sprintf("sts-%d", i%10)},
				},
			},
			"spec": map[string]any{"containers": []any{map[string]any{"name": "main"}}},
			"status": map[string]any{
				"phase": "Running",
			},
		}})
	}
	objs = append(objs, &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1",
		"kind":       "StatefulSet",
		"metadata": map[string]any{
			"name":      "sts-0",
			"namespace": "team-a",
			"ownerReferences": []any{
				map[string]any{"apiVersion": "devbox.scclabs.dev/v1alpha1", "kind": "DevBox", "name": "box-0"},
			},
		},
	}})

	scheme := runtime.NewScheme()
	listMapping := map[schema.GroupVersionResource]string{
		GVRNamespaces:   "NamespaceList",
		GVRPods:         "PodList",
		GVRServices:     "ServiceList",
		GVRPVCs:         "PersistentVolumeClaimList",
		GVREvents:       "EventList",
		GVRNodes:        "NodeList",
		GVRConfigMaps:   "ConfigMapList",
		GVRStorageClass: "StorageClassList",
		GVRReplicaSets:  "ReplicaSetList",
		GVRStatefulSets: "StatefulSetList",
		GVRDeployments:  "DeploymentList",
		GVRJobs:         "JobList",
		GVRCronJobs:     "CronJobList",
		GVRDevBoxes:     "DevBoxList",
		{Group: "trainer.kubeflow.org", Version: "v1alpha1", Resource: "trainjobs"}:      "TrainJobList",
		{Group: "jobset.x-k8s.io", Version: "v1alpha2", Resource: "jobsets"}:             "JobSetList",
		{Group: "leaderworkerset.x-k8s.io", Version: "v1", Resource: "leaderworkersets"}: "LeaderWorkerSetList",
	}
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(scheme, listMapping, objs...)
	cat := kinds.NewCatalog(
		kinds.Kind{Name: "devbox", Kind: "DevBox", Group: "devbox.scclabs.dev", Version: "v1alpha1", Plural: "devboxes", Namespaced: true},
	)
	st := NewStore(&StoreConfig{
		ClusterName: "bench",
		Kinds:       cat,
		Dynamic:     dyn,
	})
	ctx, cancel := context.WithCancel(b.Context())
	b.Cleanup(cancel)
	st.Start(ctx)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st.mu.RLock()
		podsInf := st.informers[GVRPods]
		cmInf := st.informers[GVRConfigMaps]
		scInf := st.informers[GVRStorageClass]
		stsInf := st.informers[GVRStatefulSets]
		st.mu.RUnlock()
		if podsInf != nil && podsInf.Informer().HasSynced() &&
			cmInf != nil && cmInf.Informer().HasSynced() &&
			scInf != nil && scInf.Informer().HasSynced() &&
			stsInf != nil && stsInf.Informer().HasSynced() {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	return st
}

func BenchmarkStoreListPods_Scale100(b *testing.B) {
	st := newSyncedBenchStore(b, 100)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		items, err := st.List(b.Context(), GVRPods, "team-a")
		if err != nil {
			b.Fatal(err)
		}
		if len(items) != 100 {
			b.Fatalf("got %d", len(items))
		}
	}
}

func BenchmarkStoreListPods_Scale10000(b *testing.B) {
	st := newSyncedBenchStore(b, 10000)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		items, err := st.List(b.Context(), GVRPods, "team-a")
		if err != nil {
			b.Fatal(err)
		}
		if len(items) != 10000 {
			b.Fatalf("got %d", len(items))
		}
	}
}

func BenchmarkStoreCountPods_Scale100(b *testing.B) {
	st := newSyncedBenchStore(b, 100)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		n, err := st.Count(b.Context(), GVRPods, "team-a")
		if err != nil {
			b.Fatal(err)
		}
		if n != 100 {
			b.Fatalf("got %d", n)
		}
	}
}

func BenchmarkStoreCountPods_Scale10000(b *testing.B) {
	st := newSyncedBenchStore(b, 10000)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		n, err := st.Count(b.Context(), GVRPods, "team-a")
		if err != nil {
			b.Fatal(err)
		}
		if n != 10000 {
			b.Fatalf("got %d", n)
		}
	}
}

func BenchmarkStoreStorageClasses(b *testing.B) {
	st := newSyncedBenchStore(b, 10)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		_ = st.StorageClasses(b.Context())
	}
}

func BenchmarkOwnerGraphResolvePods_Scale100(b *testing.B) {
	st := newSyncedBenchStore(b, 100)
	k := &kinds.Kind{Name: "devbox", Kind: "DevBox", Group: "devbox.scclabs.dev", Version: "v1alpha1", Plural: "devboxes", Namespaced: true}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		pods, err := st.ResolveWorkloadPods(b.Context(), nil, k, "box-0", "team-a")
		if err != nil {
			b.Fatal(err)
		}
		if len(pods) == 0 {
			b.Fatal("expected pods")
		}
	}
}

func BenchmarkOwnerGraphResolvePods_Scale10000(b *testing.B) {
	st := newSyncedBenchStore(b, 10000)
	k := &kinds.Kind{Name: "devbox", Kind: "DevBox", Group: "devbox.scclabs.dev", Version: "v1alpha1", Plural: "devboxes", Namespaced: true}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		pods, err := st.ResolveWorkloadPods(b.Context(), nil, k, "box-0", "team-a")
		if err != nil {
			b.Fatal(err)
		}
		if len(pods) == 0 {
			b.Fatal("expected pods")
		}
	}
}

func makeRawPodWithBookkeeping(i int) unstructured.Unstructured {
	lastApplied := `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"pod","labels":{"app":"demo","tier":"worker"}},"spec":{"containers":[{"name":"main","image":"registry.example.com/scclabs/worker:v1.2.3","resources":{"limits":{"cpu":"4","memory":"16Gi"}}}]}}` + strings.Repeat(" ", 64)
	return unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata": map[string]any{
			"name":            fmt.Sprintf("pod-%05d", i),
			"namespace":       "team-a",
			"resourceVersion": "1",
			"uid":             fmt.Sprintf("uid-%05d", i),
			"annotations": map[string]any{
				kubectlLastAppliedAnnotation: lastApplied,
				"prometheus.io/scrape":       "true",
			},
			"managedFields": []any{
				map[string]any{
					"manager":    "kube-controller-manager",
					"operation":  "Update",
					"apiVersion": "v1",
					"fieldsType": "FieldsV1",
					"fieldsV1": map[string]any{
						"f:metadata": map[string]any{"f:labels": map[string]any{"f:app": map[string]any{}, "f:tier": map[string]any{}}},
						"f:spec":     map[string]any{"f:containers": map[string]any{"k:{\"name\":\"main\"}": map[string]any{"f:image": map[string]any{}, "f:resources": map[string]any{}}}},
					},
				},
				map[string]any{
					"manager":    "kubelet",
					"operation":  "Update",
					"apiVersion": "v1",
					"fieldsType": "FieldsV1",
					"fieldsV1": map[string]any{
						"f:status": map[string]any{"f:phase": map[string]any{}, "f:conditions": map[string]any{}, "f:containerStatuses": map[string]any{}},
					},
				},
			},
		},
		"spec": map[string]any{
			"containers": []any{map[string]any{"name": "main", "image": "worker:v1"}},
		},
		"status": map[string]any{"phase": "Running"},
	}}
}

func benchmarkInformerTransformScale(b *testing.B, count int, withTransform bool) {
	b.Helper()
	b.ReportAllocs()
	var totalRetainedBytes uint64

	for range b.N {
		b.StopTimer()
		goruntime.GC()
		var before, after goruntime.MemStats
		goruntime.ReadMemStats(&before)

		list := &unstructured.UnstructuredList{Items: make([]unstructured.Unstructured, count)}
		for i := range list.Items {
			list.Items[i] = makeRawPodWithBookkeeping(i)
		}
		fakeWatch := watch.NewFake()
		lw := &toolscache.ListWatch{
			ListWithContextFunc: func(context.Context, metav1.ListOptions) (runtime.Object, error) {
				out := list
				list = nil
				return out, nil
			},
			WatchFuncWithContext: func(context.Context, metav1.ListOptions) (watch.Interface, error) {
				return fakeWatch, nil
			},
		}
		inf := toolscache.NewSharedIndexInformer(
			lw,
			&unstructured.Unstructured{},
			0,
			toolscache.Indexers{toolscache.NamespaceIndex: toolscache.MetaNamespaceIndexFunc},
		)
		if withTransform {
			if err := inf.SetTransform(trimCachedObject); err != nil {
				b.Fatal(err)
			}
		}

		ctx, cancel := context.WithCancel(b.Context())
		b.StartTimer()
		go inf.RunWithContext(ctx)
		if !toolscache.WaitForCacheSync(ctx.Done(), inf.HasSynced) {
			b.Fatal("informer failed to sync")
		}
		b.StopTimer()

		goruntime.GC()
		goruntime.ReadMemStats(&after)
		if after.HeapAlloc > before.HeapAlloc {
			totalRetainedBytes += after.HeapAlloc - before.HeapAlloc
		}
		goruntime.KeepAlive(inf)
		fakeWatch.Stop()
		cancel()
	}

	b.ReportMetric(float64(totalRetainedBytes)/float64(b.N), "retained_heap_B/op")
	b.ReportMetric(float64(totalRetainedBytes)/float64(b.N)/float64(count), "retained_heap_B/obj")
}

func BenchmarkStoreInformerTransform_Scale1000(b *testing.B) {
	b.Run("WithoutTransform", func(b *testing.B) {
		benchmarkInformerTransformScale(b, 1000, false)
	})
	b.Run("WithTransform", func(b *testing.B) {
		benchmarkInformerTransformScale(b, 1000, true)
	})
}

func BenchmarkStoreInformerTransform_Scale10000(b *testing.B) {
	b.Run("WithoutTransform", func(b *testing.B) {
		benchmarkInformerTransformScale(b, 10000, false)
	})
	b.Run("WithTransform", func(b *testing.B) {
		benchmarkInformerTransformScale(b, 10000, true)
	})
}
