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
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	devboxv1alpha1 "github.com/scclabs/kubeport/apis/devbox/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	devboxcontroller "github.com/scclabs/kubeport/modules/devbox/controller"
	"github.com/scclabs/kubeport/modules/devbox/pkg/devboxpack"
	"github.com/scclabs/kubeport/pkg/testenv"
)

func TestDevBoxIntegrationStandaloneLifecycle(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	env := testenv.Start(t)
	testenv.Manager(t, env, devboxcontroller.Register)

	ns := "acme-devbox-int"
	if err := env.Client.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}); err != nil {
		t.Fatalf("create namespace: %v", err)
	}

	db := &devboxv1alpha1.DevBox{
		ObjectMeta: metav1.ObjectMeta{Name: "int-box", Namespace: ns},
		Spec: devboxv1alpha1.DevBoxSpec{
			Image: "ubuntu:24.04",
			Resources: devboxv1alpha1.DevBoxResources{
				CPU:    "2",
				Memory: "4Gi",
			},
			Volumes: []devboxv1alpha1.DevBoxVolume{{
				ClaimName: "team-data",
				MountPath: "/data",
				SubPath:   "datasets",
				ReadOnly:  true,
			}},
		},
	}
	if err := env.Client.Create(ctx, db); err != nil {
		t.Fatalf("create DevBox: %v", err)
	}

	testenv.WaitFor(ctx, t, 15*time.Second, func(ctx context.Context) (bool, error) {
		var pod corev1.Pod
		if err := env.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: "int-box"}, &pod); err != nil {
			if apierrors.IsNotFound(err) {
				return false, nil
			}
			return false, err
		}
		var pvc corev1.PersistentVolumeClaim
		if err := env.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: wellknown.DevBoxSystemDiskClaim("int-box")}, &pvc); err != nil {
			if apierrors.IsNotFound(err) {
				return false, nil
			}
			return false, err
		}
		var sec corev1.Secret
		if err := env.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: "int-box-hostkey"}, &sec); err != nil {
			if apierrors.IsNotFound(err) {
				return false, nil
			}
			return false, err
		}
		var svc corev1.Service
		if err := env.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: "int-box"}, &svc); err != nil {
			if apierrors.IsNotFound(err) {
				return false, nil
			}
			return false, err
		}
		if len(pod.Spec.InitContainers) != 1 || pod.Spec.InitContainers[0].Name != devboxpack.InitContainerName {
			return false, nil
		}
		return true, nil
	})
}
