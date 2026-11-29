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
	schedulingv1 "k8s.io/api/scheduling/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	devboxv1alpha1 "github.com/scclabs/kubeport/apis/devbox/v1alpha1"
	imagev1alpha1 "github.com/scclabs/kubeport/apis/image/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	devboxcontroller "github.com/scclabs/kubeport/modules/devbox/controller"
	"github.com/scclabs/kubeport/modules/devbox/pkg/devboxpack"
	"github.com/scclabs/kubeport/pkg/testenv"
)

func TestDevBoxIntegrationLifecycle(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	env := testenv.Start(t)
	testenv.Manager(t, env, devboxcontroller.Register)

	ns := "acme-devbox-int"
	if err := env.Client.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}); err != nil {
		t.Fatalf("create namespace: %v", err)
	}
	if err := env.Client.Create(ctx, &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: ns},
		Spec:       workspacev1alpha1.WorkspaceSpec{DisplayName: "DevBox Int"},
	}); err != nil {
		t.Fatalf("create Workspace: %v", err)
	}
	pc := &schedulingv1.PriorityClass{
		ObjectMeta: metav1.ObjectMeta{Name: wellknown.PriorityDevBox},
		Value:      5000,
	}
	if err := env.Client.Create(ctx, pc); err != nil && !apierrors.IsAlreadyExists(err) {
		t.Fatalf("create PriorityClass: %v", err)
	}
	if err := env.Client.Create(ctx, &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "cpu-2c4g-int"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 2, Memory: "4Gi"},
	}); err != nil {
		t.Fatalf("create InstanceType: %v", err)
	}
	if err := env.Client.Create(ctx, &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "cpu-pool-int"},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			DisplayName:   "Int CPU Pool",
			InstanceTypes: []string{"cpu-2c4g-int"},
		},
	}); err != nil {
		t.Fatalf("create ResourcePool: %v", err)
	}
	if err := env.Client.Create(ctx, &imagev1alpha1.ClusterImage{
		ObjectMeta: metav1.ObjectMeta{Name: "ubuntu-int"},
		Spec: imagev1alpha1.ClusterImageSpec{
			DisplayName: "Ubuntu",
			Image:       "ubuntu:24.04",
			Scopes:      []string{"devbox"},
		},
	}); err != nil {
		t.Fatalf("create ClusterImage: %v", err)
	}

	db := &devboxv1alpha1.DevBox{
		ObjectMeta: metav1.ObjectMeta{Name: "int-box", Namespace: ns},
		Spec: devboxv1alpha1.DevBoxSpec{
			Workspace: ns,
			SystemDisk: &devboxv1alpha1.SystemDiskSpec{
				SizeGiB:          100,
				StorageClassName: "fast-nvme",
			},
			Access: &devboxv1alpha1.DevBoxAccess{
				Ports: []devboxv1alpha1.DevBoxPort{
					{Name: "web", Port: 8080, Protocol: "HTTP"},
					{Name: "rpc", Port: 9090, Protocol: "GRPC"},
				},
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

	var svc corev1.Service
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
		if err := env.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: "int-box"}, &svc); err != nil {
			if apierrors.IsNotFound(err) {
				return false, nil
			}
			return false, err
		}
		var latest devboxv1alpha1.DevBox
		if err := env.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: "int-box"}, &latest); err != nil {
			return false, err
		}
		if latest.Status.Endpoints == nil || latest.Status.Endpoints.Ports["web"] == "" || latest.Status.Endpoints.Ports["rpc"] == "" {
			return false, nil
		}
		if len(pod.Spec.InitContainers) != 1 || pod.Spec.InitContainers[0].Name != devboxpack.InitContainerName {
			return false, nil
		}
		return true, nil
	})

	if len(svc.Spec.Ports) != 3 || svc.Spec.Ports[0].Name != "ssh" ||
		svc.Spec.Ports[1].Name != "web" || svc.Spec.Ports[1].AppProtocol == nil || *svc.Spec.Ports[1].AppProtocol != "http" ||
		svc.Spec.Ports[2].Name != "rpc" || svc.Spec.Ports[2].AppProtocol == nil || *svc.Spec.Ports[2].AppProtocol != "kubernetes.io/h2c" {
		t.Fatalf("unexpected service ports: %+v", svc.Spec.Ports)
	}

	// CEL validation: storageClassName is immutable, sizeGiB cannot shrink, env blocks KP_*/KUBEPORT_*, and ports enforce unique numbers + no 'ssh' name.
	var cur devboxv1alpha1.DevBox
	if err := env.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: "int-box"}, &cur); err != nil {
		t.Fatalf("get int-box for CEL check: %v", err)
	}
	scMutated := cur.DeepCopy()
	scMutated.Spec.SystemDisk.StorageClassName = "slow-nfs"
	if err := env.Client.Update(ctx, scMutated); err == nil {
		t.Fatalf("expected CEL validation error when mutating systemDisk.storageClassName")
	}
	shrunk := cur.DeepCopy()
	shrunk.Spec.SystemDisk.SizeGiB = 50
	if err := env.Client.Update(ctx, shrunk); err == nil {
		t.Fatalf("expected CEL validation error when shrinking systemDisk.sizeGiB")
	}
	reservedEnv := cur.DeepCopy()
	reservedEnv.Spec.Env = map[string]string{"KP_FOO": "bar"}
	if err := env.Client.Update(ctx, reservedEnv); err == nil {
		t.Fatalf("expected CEL validation error for reserved KP_ env var")
	}
	reservedPortName := cur.DeepCopy()
	reservedPortName.Spec.Access.Ports = []devboxv1alpha1.DevBoxPort{{Name: "ssh", Port: 2222}}
	if err := env.Client.Update(ctx, reservedPortName); err == nil {
		t.Fatalf("expected CEL validation error for reserved port name ssh")
	}
	dupPort := cur.DeepCopy()
	dupPort.Spec.Access.Ports = []devboxv1alpha1.DevBoxPort{{Name: "a", Port: 8080}, {Name: "b", Port: 8080}}
	if err := env.Client.Update(ctx, dupPort); err == nil {
		t.Fatalf("expected CEL validation error for duplicate port numbers")
	}
	grown := cur.DeepCopy()
	grown.Spec.SystemDisk.SizeGiB = 200
	if err := env.Client.Update(ctx, grown); err != nil {
		t.Fatalf("expected growing systemDisk.sizeGiB to succeed, got: %v", err)
	}
}
