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

// Package integration exercises the whole module set the way kp-all-in-one
// composes it. It lives outside modules/ on purpose: the architecture rule
// forbids one module importing another, and this is the composition point that
// makes an exception unnecessary.
package integration_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	schedulingv1 "k8s.io/api/scheduling/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/scclabs/kubeport/apis/catalog/v1alpha1"
	devboxv1alpha1 "github.com/scclabs/kubeport/apis/devbox/v1alpha1"
	gatewayv1alpha1 "github.com/scclabs/kubeport/apis/gateway/v1alpha1"
	imagev1alpha1 "github.com/scclabs/kubeport/apis/image/v1alpha1"
	inferv1alpha1 "github.com/scclabs/kubeport/apis/infer/v1alpha1"
	meteringv1alpha1 "github.com/scclabs/kubeport/apis/metering/v1alpha1"
	rlv1alpha1 "github.com/scclabs/kubeport/apis/rl/v1alpha1"
	sandboxv1alpha1 "github.com/scclabs/kubeport/apis/sandbox/v1alpha1"
	storagev1alpha1 "github.com/scclabs/kubeport/apis/storage/v1alpha1"
	trainv1alpha1 "github.com/scclabs/kubeport/apis/train/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"

	catalogcontroller "github.com/scclabs/kubeport/modules/catalog/controller"
	devboxcontroller "github.com/scclabs/kubeport/modules/devbox/controller"
	gatewaycontroller "github.com/scclabs/kubeport/modules/gateway/controller"
	imagecontroller "github.com/scclabs/kubeport/modules/image/controller"
	infercontroller "github.com/scclabs/kubeport/modules/infer/controller"
	meteringcontroller "github.com/scclabs/kubeport/modules/metering/controller"
	rlcontroller "github.com/scclabs/kubeport/modules/rl/controller"
	sandboxcontroller "github.com/scclabs/kubeport/modules/sandbox/controller"
	storagecontroller "github.com/scclabs/kubeport/modules/storage/controller"
	traincontroller "github.com/scclabs/kubeport/modules/train/controller"
	workspacecontroller "github.com/scclabs/kubeport/modules/workspace/controller"
	"github.com/scclabs/kubeport/pkg/testenv"
)

// TestEveryModuleReconciles is the composition check for the whole module set:
// one manager, all eleven modules, one object per module, and the requirement
// that each reconciler actually writes status for it.
//
// It exists because a module whose reconciler panics looks exactly like a
// module that is merely slow: controller-runtime recovers the panic, requeues,
// and logs nothing a test can see. That is how the sandbox module shipped with
// a nil client — every reconcile panicked, and only an envtest that watched for
// a status write caught it. This test asks every module the same question at
// once, so the next one cannot ship the same way.
func TestEveryModuleReconciles(t *testing.T) {
	env := testenv.Start(t)
	testenv.Manager(t, env, registerAll)
	ctx := context.Background()

	ns := wellknown.WorkspaceNamespace("tenant-comp")
	if err := env.Client.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}); err != nil {
		t.Fatalf("create tenant namespace: %v", err)
	}

	// The substrate every workload module references: a tenant, one flavor, one
	// pool, and platform PriorityClasses (created by Helm/NodeHardwareProbe in a
	// real cluster). Creating these first means a failure below is the module
	// under test, not a missing dependency it was asked to resolve.
	preemptLower := corev1.PreemptLowerPriority
	preemptNever := corev1.PreemptNever
	substrate := []client.Object{
		&schedulingv1.PriorityClass{ObjectMeta: metav1.ObjectMeta{Name: wellknown.PriorityInferHigh},
			Value: 10000, PreemptionPolicy: &preemptLower},
		&schedulingv1.PriorityClass{ObjectMeta: metav1.ObjectMeta{Name: wellknown.PriorityDevBox},
			Value: 5000, PreemptionPolicy: &preemptLower},
		&schedulingv1.PriorityClass{ObjectMeta: metav1.ObjectMeta{Name: wellknown.PriorityTrain},
			Value: 1000, PreemptionPolicy: &preemptLower},
		&schedulingv1.PriorityClass{ObjectMeta: metav1.ObjectMeta{Name: wellknown.PrioritySpotOpportunistic},
			Value: -1000, PreemptionPolicy: &preemptNever},
		&workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "tenant-comp"},
			Spec: workspacev1alpha1.WorkspaceSpec{DisplayName: "composition"}},
		&workspacev1alpha1.InstanceType{ObjectMeta: metav1.ObjectMeta{Name: "2c4g"},
			Spec: workspacev1alpha1.InstanceTypeSpec{CPU: 2, Memory: "4Gi"}},
		&workspacev1alpha1.ResourcePool{ObjectMeta: metav1.ObjectMeta{Name: "default"},
			Spec: workspacev1alpha1.ResourcePoolSpec{DisplayName: "default"}},
		// A price list is what makes a UsageRecord priceable; a BillingRule has
		// no status of its own, so it belongs here rather than in the set below.
		&meteringv1alpha1.BillingRule{ObjectMeta: metav1.ObjectMeta{Name: "gpu-hour"},
			Spec: meteringv1alpha1.BillingRuleSpec{Metric: "gpu-hour", UnitPrice: "0.5"}},
	}
	for _, obj := range substrate {
		if err := env.Client.Create(ctx, obj); err != nil {
			t.Fatalf("create %T: %v", obj, err)
		}
	}

	// One object per module. Required fields come from the CRD schemas, so a
	// rejected object names the field the module's user would also have to set.
	objects := []client.Object{
		&workspacev1alpha1.Queue{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "training"},
			Spec: workspacev1alpha1.QueueSpec{
				Workspace: "tenant-comp", ResourcePool: "default", NominalQuota: 2,
			},
		},
		&storagev1alpha1.CloudDisk{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "scratch"},
			Spec:       storagev1alpha1.CloudDiskSpec{Workspace: "tenant-comp", Size: "10Gi"},
		},
		&catalogv1alpha1.Model{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "qwen"},
			Spec:       catalogv1alpha1.ModelSpec{DisplayName: "Qwen"},
		},
		&imagev1alpha1.ClusterImage{
			ObjectMeta: metav1.ObjectMeta{Name: "pytorch"},
			Spec:       imagev1alpha1.ClusterImageSpec{DisplayName: "PyTorch", Image: "pytorch/pytorch:2.4"},
		},
		&gatewayv1alpha1.SSHGateway{
			ObjectMeta: metav1.ObjectMeta{Name: "ssh"},
			Spec:       gatewayv1alpha1.SSHGatewaySpec{Host: "ssh.kubeport.dev"},
		},
		&devboxv1alpha1.DevBox{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "box"},
			Spec: devboxv1alpha1.DevBoxSpec{
				Image: "pytorch/pytorch:2.4",
				Resources: devboxv1alpha1.DevBoxResources{
					CPU:    "2",
					Memory: "4Gi",
				},
			},
		},
		&trainv1alpha1.TrainJob{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "train"},
			Spec: trainv1alpha1.TrainJobSpec{
				Workspace: "tenant-comp", Framework: "Torchrun", Image: "pytorch/pytorch:2.4",
				ResourcePool: "default", InstanceType: "2c4g", Workers: 1,
				Command: []string{"python", "train.py"},
			},
		},
		&inferv1alpha1.InferService{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "serve"},
			Spec: inferv1alpha1.InferServiceSpec{
				Workspace: "tenant-comp", Image: "vllm/vllm:latest",
				ResourcePool: "default", InstanceType: "2c4g", Replicas: 1,
			},
		},
		&rlv1alpha1.RLJob{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "grpo"},
			Spec: rlv1alpha1.RLJobSpec{
				Workspace: "tenant-comp", Framework: "verl",
				Rollout: rlv1alpha1.RLRolloutRoleSpec{
					Image: "vllm/vllm:latest", ResourcePool: "default", InstanceType: "2c4g", Replicas: 1,
				},
				Trainer: rlv1alpha1.RLTrainerRoleSpec{
					Image: "verl/verl:latest", ResourcePool: "default", InstanceType: "2c4g", Nodes: 1,
				},
			},
		},
		&sandboxv1alpha1.SandboxPool{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "eval"},
			Spec: sandboxv1alpha1.SandboxPoolSpec{
				Workspace: "tenant-comp", Image: "busybox:1.36",
				WarmPoolSize: 1, MaxPoolSize: 2, InstanceType: "2c4g",
			},
		},
	}
	for _, obj := range objects {
		if err := env.Client.Create(ctx, obj); err != nil {
			t.Fatalf("create %T %s: %v", obj, obj.GetName(), err)
		}
	}

	// Every module writes status for its object: observedGeneration once it has
	// looked, a condition when it refused, a phase when it has one. Requiring
	// only that something moved keeps this a composition test rather than a
	// second copy of each module's own acceptance test.
	pending := make(map[string]client.Object, len(objects))
	for _, obj := range objects {
		pending[fmt.Sprintf("%T %s", obj, obj.GetName())] = obj
	}
	deadline := time.Now().Add(90 * time.Second)
	for len(pending) > 0 && time.Now().Before(deadline) {
		for label, obj := range pending {
			live := obj.DeepCopyObject().(client.Object)
			if err := env.Client.Get(ctx, client.ObjectKeyFromObject(obj), live); err != nil {
				t.Fatalf("get %s: %v", label, err)
			}
			if observed(live) {
				delete(pending, label)
			}
		}
		if len(pending) > 0 {
			time.Sleep(200 * time.Millisecond)
		}
	}
	if len(pending) > 0 {
		labels := make([]string, 0, len(pending))
		for label := range pending {
			labels = append(labels, label)
		}
		t.Fatalf("no module wrote status within 90s for: %s", strings.Join(labels, ", "))
	}

	// Metering is the one module whose result is a spec write rather than a
	// status one: pricing a closed record fills in unitPrice and amount on the
	// record itself, because a bill is an immutable fact about a window. The
	// assertion is the same shape — did anything the module owns change.
	rec := &meteringv1alpha1.UsageRecord{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "train-window"},
		Spec: meteringv1alpha1.UsageRecordSpec{
			Workspace: "tenant-comp", Cluster: "az1", Metric: "gpu-hour",
			Quantity: "2", WindowStart: metav1.NewTime(time.Now().Add(-time.Hour)),
		},
	}
	if err := env.Client.Create(ctx, rec); err != nil {
		t.Fatalf("create usagerecord: %v", err)
	}
	deadline = time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if err := env.Client.Get(ctx, client.ObjectKeyFromObject(rec), rec); err != nil {
			t.Fatalf("get usagerecord: %v", err)
		}
		if rec.Spec.Amount != "" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if rec.Spec.Amount != "1" {
		t.Fatalf("usagerecord amount = %q, want 1 (2 gpu-hours at 0.5)", rec.Spec.Amount)
	}
}

// observed reports whether a reconciler has looked at this object.
//
// It reads the fields through unstructured JSON rather than a per-kind type
// assertion: the question is the same for every module, and a new module's
// status shape should not force an edit here.
func observed(obj client.Object) bool {
	if obj.GetGeneration() == 0 {
		return false
	}
	m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	if err != nil {
		return false
	}
	status, _ := m["status"].(map[string]any)
	if status == nil {
		return false
	}
	if gen, ok := status["observedGeneration"].(int64); ok && gen == obj.GetGeneration() {
		return true
	}
	if conds, ok := status["conditions"].([]any); ok && len(conds) > 0 {
		return true
	}
	if phase, ok := status["phase"].(string); ok && phase != "" {
		return true
	}
	return false
}

// registerAll installs every module the way kp-all-in-one does.
func registerAll(mgr ctrl.Manager) error {
	for _, register := range []func(ctrl.Manager) error{
		workspacecontroller.Register,
		storagecontroller.Register,
		catalogcontroller.Register,
		imagecontroller.Register,
		meteringcontroller.Register,
		gatewaycontroller.Register,
		devboxcontroller.Register,
		traincontroller.Register,
		infercontroller.Register,
		rlcontroller.Register,
		sandboxcontroller.Register,
	} {
		if err := register(mgr); err != nil {
			return err
		}
	}
	return nil
}
