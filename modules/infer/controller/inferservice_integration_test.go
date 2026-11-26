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

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	schedulingv1 "k8s.io/api/scheduling/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	cacheddiscovery "k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/restmapper"
	"k8s.io/client-go/scale"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/scclabs/kubeport/apis/catalog/v1alpha1"
	inferv1alpha1 "github.com/scclabs/kubeport/apis/infer/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	infercontroller "github.com/scclabs/kubeport/modules/infer/controller"
	"github.com/scclabs/kubeport/modules/infer/pkg/inferpack"
	"github.com/scclabs/kubeport/pkg/testenv"
)

func TestInferServiceIntegrationScaleSubresourceCanaryRollbackAndIsolation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	env := testenv.Start(t)
	testenv.Manager(t, env, infercontroller.Register)

	ns := "acme-infer-int"
	if err := env.Client.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}); err != nil {
		t.Fatalf("create ns: %v", err)
	}
	if err := env.Client.Create(ctx, &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: ns}}); err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	pc := &schedulingv1.PriorityClass{
		ObjectMeta: metav1.ObjectMeta{Name: wellknown.PriorityInferHigh},
		Value:      1000000,
	}
	if err := env.Client.Create(ctx, pc); err != nil && !apierrors.IsAlreadyExists(err) {
		t.Fatalf("create priorityclass: %v", err)
	}
	if err := env.Client.Create(ctx, &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "1xgpu-int"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 4, Memory: "16Gi"},
	}); err != nil {
		t.Fatalf("create instancetype: %v", err)
	}
	model := &catalogv1alpha1.Model{
		ObjectMeta: metav1.ObjectMeta{Name: "qwen-int", Namespace: ns},
		Spec:       catalogv1alpha1.ModelSpec{DisplayName: "Qwen2.5-7B", Workspace: ns},
	}
	if err := env.Client.Create(ctx, model); err != nil {
		t.Fatalf("create model: %v", err)
	}
	model.Status.LatestVersion = "qwen-int-v1"
	if err := env.Client.Status().Update(ctx, model); err != nil {
		t.Fatalf("update model status: %v", err)
	}

	svc := &inferv1alpha1.InferService{
		ObjectMeta: metav1.ObjectMeta{Name: "svc-int", Namespace: ns},
		Spec: inferv1alpha1.InferServiceSpec{
			Workspace:    ns,
			Image:        "vllm/vllm-openai:v1",
			Model:        "qwen-int",
			InstanceType: "1xgpu-int",
			Replicas:     2,
			Rollout:      &inferv1alpha1.InferRolloutSpec{Strategy: "Canary", CanaryReplicas: 1, CanaryTrafficPercent: 25},
		},
	}
	if err := env.Client.Create(ctx, svc); err != nil {
		t.Fatalf("create inferservice: %v", err)
	}

	// Wait for initial pods + ControllerRevision + status.selector.
	testenv.WaitFor(ctx, t, 15*time.Second, func(ctx context.Context) (bool, error) {
		var cur inferv1alpha1.InferService
		if err := env.Client.Get(ctx, client.ObjectKeyFromObject(svc), &cur); err != nil {
			return false, err
		}
		if cur.Status.CurrentRevision == "" || len(cur.Status.Revisions) == 0 || cur.Status.Selector == "" {
			return false, nil
		}
		if cur.Status.ResolvedModelVersion != "qwen-int-v1" {
			return false, nil
		}
		var p0, p1 corev1.Pod
		if err := env.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: "svc-int-0"}, &p0); err != nil {
			return false, client.IgnoreNotFound(err)
		}
		if err := env.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: "svc-int-1"}, &p1); err != nil {
			return false, client.IgnoreNotFound(err)
		}
		return true, nil
	})

	// Test Kubernetes /scale subresource natively against the real apiserver.
	dc, err := discovery.NewDiscoveryClientForConfig(env.Config)
	if err != nil {
		t.Fatalf("discovery client: %v", err)
	}
	mapper := restmapper.NewDeferredDiscoveryRESTMapper(cacheddiscovery.NewMemCacheClient(dc))
	scaleClient, err := scale.NewForConfig(env.Config, mapper, dynamic.LegacyAPIPathResolverFunc, scale.NewDiscoveryScaleKindResolver(dc))
	if err != nil {
		t.Fatalf("scale client: %v", err)
	}
	gr := schema.GroupResource{Group: inferv1alpha1.GroupVersion.Group, Resource: "inferservices"}
	scObj, err := scaleClient.Scales(ns).Get(ctx, gr, "svc-int", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("Get /scale failed: %v", err)
	}
	if scObj.Spec.Replicas != 2 {
		t.Fatalf("/scale spec.replicas = %d, want 2", scObj.Spec.Replicas)
	}
	scObj.Spec.Replicas = 1
	if _, err := scaleClient.Scales(ns).Update(ctx, gr, scObj, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("Update /scale failed: %v", err)
	}
	testenv.WaitFor(ctx, t, 15*time.Second, func(ctx context.Context) (bool, error) {
		var pods corev1.PodList
		if err := env.Client.List(ctx, &pods, client.InNamespace(ns), client.MatchingLabels{wellknown.LabelInferService: "svc-int"}); err != nil {
			return false, err
		}
		return len(pods.Items) == 1, nil
	})

	// Mark svc-int-0 Ready so Canary staging triggers when image updates to v2.
	var pod0 corev1.Pod
	if err := env.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: "svc-int-0"}, &pod0); err != nil {
		t.Fatal(err)
	}
	pod0.Status.Phase = corev1.PodRunning
	pod0.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
	if err := env.Client.Status().Update(ctx, &pod0); err != nil {
		t.Fatal(err)
	}

	if err := env.Client.Get(ctx, client.ObjectKeyFromObject(svc), svc); err != nil {
		t.Fatal(err)
	}
	revV1 := svc.Status.CurrentRevision
	svc.Spec.Image = "vllm/vllm-openai:v2"
	if err := env.Client.Update(ctx, svc); err != nil {
		t.Fatal(err)
	}

	testenv.WaitFor(ctx, t, 15*time.Second, func(ctx context.Context) (bool, error) {
		var cur inferv1alpha1.InferService
		if err := env.Client.Get(ctx, client.ObjectKeyFromObject(svc), &cur); err != nil {
			return false, err
		}
		if cur.Status.RolloutState != inferpack.RolloutStateCanary || cur.Status.CanaryService != "svc-int-canary" {
			return false, nil
		}
		var cSvc, sSvc corev1.Service
		if err := env.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: "svc-int-canary"}, &cSvc); err != nil {
			return false, client.IgnoreNotFound(err)
		}
		if err := env.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: "svc-int-stable"}, &sSvc); err != nil {
			return false, client.IgnoreNotFound(err)
		}
		return true, nil
	})

	// Declarative isolation: add svc-int-0 to spec.isolatedPods -> controller patches serving=false.
	if err := env.Client.Get(ctx, client.ObjectKeyFromObject(svc), svc); err != nil {
		t.Fatal(err)
	}
	svc.Spec.IsolatedPods = []string{"svc-int-0"}
	if err := env.Client.Update(ctx, svc); err != nil {
		t.Fatal(err)
	}
	testenv.WaitFor(ctx, t, 15*time.Second, func(ctx context.Context) (bool, error) {
		var p corev1.Pod
		if err := env.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: "svc-int-0"}, &p); err != nil {
			return false, err
		}
		return p.Labels[wellknown.LabelInferServing] == "false" && p.Labels[wellknown.LabelInferIsolated] == "true", nil
	})

	// Rollback to v1 revision via annotation.
	if err := env.Client.Get(ctx, client.ObjectKeyFromObject(svc), svc); err != nil {
		t.Fatal(err)
	}
	if svc.Annotations == nil {
		svc.Annotations = map[string]string{}
	}
	svc.Annotations[wellknown.AnnotationInferRollbackTo] = revV1
	if err := env.Client.Update(ctx, svc); err != nil {
		t.Fatal(err)
	}
	testenv.WaitFor(ctx, t, 15*time.Second, func(ctx context.Context) (bool, error) {
		var cur inferv1alpha1.InferService
		if err := env.Client.Get(ctx, client.ObjectKeyFromObject(svc), &cur); err != nil {
			return false, err
		}
		var revs appsv1.ControllerRevisionList
		_ = env.Client.List(ctx, &revs, client.InNamespace(ns))
		return cur.Spec.Image == "vllm/vllm-openai:v1" && len(revs.Items) >= 2 && cur.Status.RolloutState == inferpack.RolloutStateIdle, nil
	})
}
