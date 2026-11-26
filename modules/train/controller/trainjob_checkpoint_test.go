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
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	storagev1alpha1 "github.com/scclabs/kubeport/apis/storage/v1alpha1"
	trainv1alpha1 "github.com/scclabs/kubeport/apis/train/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// C2b (third consumer): a Running job reports the same directory the pod's
// KP_CHECKPOINT_PATH carries, whether path was left empty or set explicitly.
func TestTrainJobLatestCheckpointMatchesTheEffectivePath(t *testing.T) {
	cases := []struct {
		name, path, want string
	}{
		{name: "ckpt-default", path: "", want: "/mnt/shared/checkpoints/ckpt-default"},
		{name: "ckpt-explicit", path: "/mnt/shared/ckpt/a", want: "/mnt/shared/ckpt/a"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scheme := testScheme(t)
			job := &trainv1alpha1.TrainJob{
				ObjectMeta: metav1.ObjectMeta{
					Name:       tc.name,
					Namespace:  "acme",
					UID:        types.UID("uid-" + tc.name),
					Finalizers: []string{wellknown.FinalizerTrainJob},
				},
				Spec: trainv1alpha1.TrainJobSpec{
					Workspace:    "acme",
					Framework:    trainv1alpha1.FrameworkTorch,
					Image:        "pytorch:latest",
					ResourcePool: "elastic-h800",
					InstanceType: "1xh800",
					Workers:      1,
					Checkpoint:   &trainv1alpha1.TrainCheckpoint{Volume: "ckpt", Path: tc.path},
				},
				Status: trainv1alpha1.TrainJobStatus{Phase: wellknown.PhaseRunning},
			}
			// One rank already Running, so the phase derives to Running.
			rank0 := &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:            tc.name + "-0",
					Namespace:       "acme",
					Labels:          map[string]string{"kubeport.scclabs.dev/job": tc.name},
					OwnerReferences: []metav1.OwnerReference{kubeutil.OwnerRef(job)},
				},
				Status: corev1.PodStatus{Phase: corev1.PodRunning},
			}
			it := &workspacev1alpha1.InstanceType{
				ObjectMeta: metav1.ObjectMeta{Name: "1xh800"},
				Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 8, Memory: "32Gi"},
			}
			ws := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
			pool := &workspacev1alpha1.ResourcePool{ObjectMeta: metav1.ObjectMeta{Name: "elastic-h800"}}
			// The checkpoint volume must resolve, or the reconcile parks the job
			// in SharedVolumePending before it ever reaches the phase we assert on.
			sv := &storagev1alpha1.SharedVolume{ObjectMeta: metav1.ObjectMeta{Name: "ckpt"}}
			c := fake.NewClientBuilder().WithScheme(scheme).
				WithObjects(it, ws, pool, sv, job, rank0).WithStatusSubresource(job).Build()
			r := &TrainJobReconciler{Client: c}

			if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job)}); err != nil {
				t.Fatalf("Reconcile: %v", err)
			}
			var got trainv1alpha1.TrainJob
			if err := c.Get(context.Background(), client.ObjectKeyFromObject(job), &got); err != nil {
				t.Fatal(err)
			}
			if got.Status.Phase != wellknown.PhaseRunning {
				t.Fatalf("phase = %q, want Running", got.Status.Phase)
			}
			if got.Status.LatestCheckpoint != tc.want {
				t.Fatalf("latestCheckpoint = %q, want %q", got.Status.LatestCheckpoint, tc.want)
			}
		})
	}
}
