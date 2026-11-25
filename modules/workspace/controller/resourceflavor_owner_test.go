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

package controller

import (
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/workspace/pkg/tenancy"
)

// flavorOwnedByPool reports whether the ResourceFlavor names the pool as its
// owner. A flavor with no owner is never removed when its pool is deleted.
func flavorOwnedByPool(rf *unstructured.Unstructured, pool string, uid types.UID) bool {
	for _, ref := range rf.GetOwnerReferences() {
		if ref.Kind == "ResourcePool" && ref.Name == pool && ref.UID == uid {
			return true
		}
	}
	return false
}

func flavorTestSetup(t *testing.T, extra ...client.Object) (*fake.ClientBuilder, meta.RESTMapper, *workspacev1alpha1.ResourcePool, *workspacev1alpha1.Queue) {
	t.Helper()
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{{Group: "kueue.x-k8s.io", Version: "v1beta2"}})
	mapper.Add(tenancy.VersionsFor("v1beta2").ResourceFlavor, meta.RESTScopeRoot)
	mapper.Add(tenancy.VersionsFor("v1beta2").ClusterQueue, meta.RESTScopeRoot)
	mapper.Add(tenancy.VersionsFor("v1beta2").LocalQueue, meta.RESTScopeNamespace)
	pool := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "h100", UID: types.UID("uid-h100")},
		Spec:       workspacev1alpha1.ResourcePoolSpec{NodeSelector: map[string]string{"pool": "h100"}},
	}
	q := &workspacev1alpha1.Queue{
		ObjectMeta: metav1.ObjectMeta{Name: "q-train", Namespace: "acme"},
		Spec:       workspacev1alpha1.QueueSpec{Workspace: "acme", ResourcePool: "h100", NominalQuota: 8},
	}
	objs := append([]client.Object{pool, q}, extra...)
	return fake.NewClientBuilder().WithScheme(workspaceTestScheme(t)).WithStatusSubresource(q).WithObjects(objs...), mapper, pool, q
}

// A ResourceFlavor is shared by every queue on its pool, so the pool owns it.
// Deleting the pool then lets the garbage collector remove the flavor. Without
// an owner the flavor outlives its pool, which the live cluster showed.
func TestResourceFlavorIsOwnedByItsPool(t *testing.T) {
	b, mapper, _, q := flavorTestSetup(t)
	c := b.Build()
	qr := &QueueReconciler{Client: c, RESTMapper: mapper}
	if _, err := qr.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(q)}); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	var rf unstructured.Unstructured
	rf.SetGroupVersionKind(tenancy.VersionsFor("v1beta2").ResourceFlavor)
	if err := c.Get(t.Context(), client.ObjectKey{Name: "h100"}, &rf); err != nil {
		t.Fatalf("expected ResourceFlavor h100: %v", err)
	}
	if !flavorOwnedByPool(&rf, "h100", types.UID("uid-h100")) {
		t.Fatalf("ResourceFlavor has no ResourcePool owner: %v", rf.GetOwnerReferences())
	}
}

// Flavors created before the owner rule exist without an owner. The next
// reconcile of any queue on the pool must adopt them, or the leak remains.
func TestResourceFlavorOrphanIsAdoptedByPool(t *testing.T) {
	orphan := &unstructured.Unstructured{}
	orphan.SetGroupVersionKind(tenancy.VersionsFor("v1beta2").ResourceFlavor)
	orphan.SetName("h100")
	orphan.SetLabels(map[string]string{"app.kubernetes.io/managed-by": "kubeport"})
	orphan.Object["spec"] = map[string]any{"nodeLabels": map[string]any{"pool": "h100"}}

	b, mapper, _, q := flavorTestSetup(t, orphan)
	c := b.Build()
	qr := &QueueReconciler{Client: c, RESTMapper: mapper}
	if _, err := qr.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(q)}); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	var rf unstructured.Unstructured
	rf.SetGroupVersionKind(tenancy.VersionsFor("v1beta2").ResourceFlavor)
	if err := c.Get(t.Context(), client.ObjectKey{Name: "h100"}, &rf); err != nil {
		t.Fatal(err)
	}
	if !flavorOwnedByPool(&rf, "h100", types.UID("uid-h100")) {
		t.Fatalf("orphan ResourceFlavor was not adopted by its pool: %v", rf.GetOwnerReferences())
	}
}

// A queue whose pool is gone must not recreate the pool's flavor. Queues are
// re-reconciled when a pool is deleted, and a flavor created here would have no
// owner and no node selector: it would outlive the pool and admit any node.
func TestResourceFlavorNotRecreatedForMissingPool(t *testing.T) {
	b, mapper, pool, q := flavorTestSetup(t)
	c := b.WithObjects().Build()
	if err := c.Delete(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	qr := &QueueReconciler{Client: c, RESTMapper: mapper}
	if _, err := qr.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(q)}); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	var rf unstructured.Unstructured
	rf.SetGroupVersionKind(tenancy.VersionsFor("v1beta2").ResourceFlavor)
	if err := c.Get(t.Context(), client.ObjectKey{Name: "h100"}, &rf); err == nil {
		t.Fatalf("ResourceFlavor h100 recreated for a missing pool with owners %v", rf.GetOwnerReferences())
	}
}
