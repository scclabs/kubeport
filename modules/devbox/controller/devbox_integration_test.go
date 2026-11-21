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

//go:build integration

package controller_test

import (
	"context"
	"slices"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	devboxv1alpha1 "github.com/scclabs/kubeport/apis/devbox/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/devbox/controller"
	"github.com/scclabs/kubeport/modules/devbox/pkg/devboxpack"
	"github.com/scclabs/kubeport/pkg/testenv"
)

// TestDevBoxPreservesSSHEnabledFalse verifies that attaching the DevBox
// finalizer via MergeFrom patch does not re-serialize omitted bool fields and
// trigger the CRD OpenAPI default (sshEnabled: true).
func TestDevBoxPreservesSSHEnabledFalse(t *testing.T) {
	env := testenv.Start(t)
	testenv.Manager(t, env, controller.Register)
	ctx := context.Background()

	ns := wellknown.WorkspaceNamespace("devbox-test")
	if err := env.Client.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}); err != nil {
		t.Fatalf("create namespace: %v", err)
	}
	if err := env.Client.Create(ctx, &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "small"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 1, Memory: "1Gi"},
	}); err != nil {
		t.Fatalf("create instancetype: %v", err)
	}

	// Create via unstructured so sshEnabled: false is sent explicitly on the
	// wire just like `kubectl apply` on a YAML manifest.
	raw := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": devboxv1alpha1.GroupVersion.String(),
			"kind":       "DevBox",
			"metadata": map[string]any{
				"name":      "no-ssh-box",
				"namespace": ns,
			},
			"spec": map[string]any{
				"workspace":    "devbox-test",
				"resourcePool": "default",
				"instanceType": "small",
				"image":        "busybox:1.36",
				"sshEnabled":   false,
			},
		},
	}
	raw.SetGroupVersionKind(schema.GroupVersionKind{
		Group:   devboxv1alpha1.GroupVersion.Group,
		Version: devboxv1alpha1.GroupVersion.Version,
		Kind:    "DevBox",
	})
	if err := env.Client.Create(ctx, raw); err != nil {
		t.Fatalf("create devbox: %v", err)
	}

	key := types.NamespacedName{Namespace: ns, Name: "no-ssh-box"}
	var db devboxv1alpha1.DevBox
	var pod corev1.Pod
	testenv.WaitFor(ctx, t, 15*time.Second, func(ctx context.Context) (bool, error) {
		if err := env.Client.Get(ctx, key, &db); err != nil {
			return false, err
		}
		if !slices.Contains(db.Finalizers, wellknown.FinalizerDevbox) {
			return false, nil
		}
		podKey := types.NamespacedName{Namespace: ns, Name: devboxpack.PodName(&db)}
		if err := env.Client.Get(ctx, podKey, &pod); err != nil {
			if apierrors.IsNotFound(err) {
				return false, nil
			}
			return false, err
		}
		return true, nil
	})

	if db.Spec.SSHEnabled {
		t.Fatalf("spec.sshEnabled flipped to true after finalizer patch")
	}
	if len(pod.Spec.Containers) == 0 {
		t.Fatalf("expected devbox pod container")
	}
	if !slices.Equal(pod.Spec.Containers[0].Command, devboxpack.DefaultShell) {
		t.Fatalf("pod command = %v, want DefaultShell %v", pod.Spec.Containers[0].Command, devboxpack.DefaultShell)
	}

	if err := env.Client.Delete(ctx, &db); err != nil {
		t.Fatalf("delete devbox: %v", err)
	}
	testenv.WaitFor(ctx, t, 15*time.Second, func(ctx context.Context) (bool, error) {
		err := env.Client.Get(ctx, key, &devboxv1alpha1.DevBox{})
		if apierrors.IsNotFound(err) {
			return true, nil
		}
		return false, err
	})
}
