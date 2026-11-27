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
	"bytes"
	"context"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	imagev1alpha1 "github.com/scclabs/kubeport/apis/image/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

func imageTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	for _, fn := range []func(*runtime.Scheme) error{corev1.AddToScheme, appsv1.AddToScheme, imagev1alpha1.AddToScheme} {
		if err := fn(s); err != nil {
			t.Fatalf("AddToScheme: %v", err)
		}
	}
	return s
}

type fakeHarbor struct {
	user string
	pass string
}

func (f *fakeHarbor) EnsureProject(context.Context, imagev1alpha1.ImageRegistrySpec, *corev1.Secret, string) (int, error) {
	return 1, nil
}
func (f *fakeHarbor) SetQuota(context.Context, imagev1alpha1.ImageRegistrySpec, *corev1.Secret, string, int64) error {
	return nil
}
func (f *fakeHarbor) Robot(context.Context, imagev1alpha1.ImageRegistrySpec, *corev1.Secret, string, string) (username, password string, err error) {
	return f.user, f.pass, nil
}
func (f *fakeHarbor) UsageGiB(context.Context, imagev1alpha1.ImageRegistrySpec, *corev1.Secret, string) (float64, error) {
	return 1.5, nil
}

func TestImageRepositoryPreservesExistingSecretWhenRobotExists(t *testing.T) {
	s := imageTestScheme(t)
	reg := &imagev1alpha1.ImageRegistry{
		ObjectMeta: metav1.ObjectMeta{Name: wellknown.DefaultImageRegistryName},
		Spec:       imagev1alpha1.ImageRegistrySpec{Host: "harbor.example.com"},
	}
	repo := &imagev1alpha1.ImageRepository{
		ObjectMeta: metav1.ObjectMeta{Name: "acme-repo", Namespace: "acme"},
		Spec:       imagev1alpha1.ImageRepositorySpec{Workspace: "acme", QuotaGiB: 100},
	}
	existingSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: wellknown.ImagePullSecretName, Namespace: "acme"},
		Type:       corev1.SecretTypeDockerConfigJson,
		Data:       map[string][]byte{corev1.DockerConfigJsonKey: []byte(`{"auths":{"harbor.example.com":{"auth":"c2VjcmV0"}}}`)},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(repo).WithObjects(reg, repo, existingSecret).Build()
	r := &ImageRepositoryReconciler{
		Client: c,
		Harbor: &fakeHarbor{user: "robot$acme+puller", pass: ""},
	}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(repo)}); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	var gotSecret corev1.Secret
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(existingSecret), &gotSecret); err != nil {
		t.Fatalf("Get secret: %v", err)
	}
	if !bytes.Equal(gotSecret.Data[corev1.DockerConfigJsonKey], existingSecret.Data[corev1.DockerConfigJsonKey]) {
		t.Fatalf("existing pull secret was overwritten: %s", gotSecret.Data[corev1.DockerConfigJsonKey])
	}
	var gotRepo imagev1alpha1.ImageRepository
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(repo), &gotRepo); err != nil {
		t.Fatalf("Get repo: %v", err)
	}
	if gotRepo.Status.Phase != wellknown.PhaseRunning {
		t.Fatalf("repo Phase = %q, want Running", gotRepo.Status.Phase)
	}
}

func TestImageRepositoryFailsWhenExistingRobotHasNoSecret(t *testing.T) {
	s := imageTestScheme(t)
	reg := &imagev1alpha1.ImageRegistry{
		ObjectMeta: metav1.ObjectMeta{Name: wellknown.DefaultImageRegistryName},
		Spec:       imagev1alpha1.ImageRegistrySpec{Host: "harbor.example.com"},
	}
	repo := &imagev1alpha1.ImageRepository{
		ObjectMeta: metav1.ObjectMeta{Name: "acme-repo", Namespace: "acme"},
		Spec:       imagev1alpha1.ImageRepositorySpec{Workspace: "acme", QuotaGiB: 100},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(repo).WithObjects(reg, repo).Build()
	r := &ImageRepositoryReconciler{
		Client: c,
		Harbor: &fakeHarbor{user: "robot$acme+puller", pass: ""},
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(repo)}); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	var gotRepo imagev1alpha1.ImageRepository
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(repo), &gotRepo); err != nil {
		t.Fatalf("Get repo: %v", err)
	}
	if gotRepo.Status.Phase != wellknown.PhaseFailed {
		t.Fatalf("repo Phase = %q, want Failed when robot exists without pull secret", gotRepo.Status.Phase)
	}
}

func TestClusterImageWarmDaemonSetAndNodeSelector(t *testing.T) {
	s := imageTestScheme(t)
	img := &imagev1alpha1.ClusterImage{
		ObjectMeta: metav1.ObjectMeta{Name: "pytorch"},
		Spec: imagev1alpha1.ClusterImageSpec{
			Image: "registry.example.com/pytorch:2.4@sha256:0123456789abcdef",
			Warmup: imagev1alpha1.ImageWarmupSpec{
				Enabled:      true,
				NodeSelector: map[string]string{"gpu": "true"},
			},
		},
	}
	gpuNode := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "gpu-1", Labels: map[string]string{
			"gpu":                               "true",
			"kubeport.scclabs.dev/warm-pytorch": "true",
		}},
	}
	cpuNode := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "cpu-1", Labels: map[string]string{"gpu": "false"}},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(img).WithObjects(img, gpuNode, cpuNode).Build()
	r := &ClusterImageReconciler{Client: c}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "pytorch"}}); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}

	var ds appsv1.DaemonSet
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: wellknown.SystemNamespace, Name: "kp-warm-pytorch"}, &ds); err != nil {
		t.Fatalf("expected warm DaemonSet: %v", err)
	}
	var gotImg imagev1alpha1.ClusterImage
	if err := c.Get(context.Background(), types.NamespacedName{Name: "pytorch"}, &gotImg); err != nil {
		t.Fatalf("Get img: %v", err)
	}
	if !kubeutil.HasFinalizer(&gotImg, wellknown.FinalizerClusterImage) {
		t.Fatalf("expected finalizer %q, got %v", wellknown.FinalizerClusterImage, gotImg.Finalizers)
	}
	if gotImg.Status.TotalNodes != 1 || gotImg.Status.WarmNodes != 1 {
		t.Fatalf("coverage = %d/%d, want 1/1 (filtered by NodeSelector)", gotImg.Status.WarmNodes, gotImg.Status.TotalNodes)
	}

	// Delete should clean up DaemonSet and remove finalizer.
	if err := c.Delete(context.Background(), &gotImg); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "pytorch"}}); err != nil {
		t.Fatalf("Reconcile finalize: %v", err)
	}
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: wellknown.SystemNamespace, Name: "kp-warm-pytorch"}, &ds); !apierrors.IsNotFound(err) {
		t.Fatalf("expected warm DaemonSet to be deleted, err=%v", err)
	}
}

func TestImageBuildTerminalAndTenantIsolation(t *testing.T) {
	if !isTerminal(&imagev1alpha1.ImageBuild{Status: imagev1alpha1.ImageBuildStatus{Phase: "Canceled"}}) {
		t.Fatal("Canceled must be terminal")
	}
	s := imageTestScheme(t)
	build := &imagev1alpha1.ImageBuild{
		ObjectMeta: metav1.ObjectMeta{Name: "b1", Namespace: "acme"},
		Spec: imagev1alpha1.ImageBuildSpec{
			Workspace:   "other",
			Mode:        imagev1alpha1.BuildModeBuildKit,
			TargetImage: "harbor.example.com/acme/app:v1",
			BuildContext: &imagev1alpha1.ImageBuildContext{
				Type:        "Inline",
				InlineFiles: map[string]string{"Dockerfile": "FROM alpine"},
			},
		},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(build).WithObjects(build).Build()
	r := &ImageBuildReconciler{Client: c}
	// First reconcile adds finalizer; second enforces workspace isolation.
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(build)}); err != nil {
		t.Fatalf("Reconcile 1: %v", err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(build)}); err != nil {
		t.Fatalf("Reconcile 2: %v", err)
	}
	var got imagev1alpha1.ImageBuild
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(build), &got); err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Status.Phase != wellknown.PhaseFailed {
		t.Fatalf("Phase = %q, want Failed", got.Status.Phase)
	}
}

func TestImageRepositoryMirrorsPullSecretToBuildNamespaceAndClusterImageDaemonSetReady(t *testing.T) {
	s := imageTestScheme(t)
	reg := &imagev1alpha1.ImageRegistry{
		ObjectMeta: metav1.ObjectMeta{Name: wellknown.DefaultImageRegistryName},
		Spec:       imagev1alpha1.ImageRegistrySpec{Host: "harbor.example.com"},
	}
	repo := &imagev1alpha1.ImageRepository{
		ObjectMeta: metav1.ObjectMeta{Name: "acme-repo", Namespace: "acme"},
		Spec:       imagev1alpha1.ImageRepositorySpec{Workspace: "acme", QuotaGiB: 10},
	}
	img := &imagev1alpha1.ClusterImage{
		ObjectMeta: metav1.ObjectMeta{Name: "cuda12"},
		Spec: imagev1alpha1.ClusterImageSpec{
			Image:  "registry.example.com/cuda:12",
			Warmup: imagev1alpha1.ImageWarmupSpec{Enabled: true},
		},
	}
	ds := buildWarmDaemonSet(img)
	ds.Status.DesiredNumberScheduled = 3
	ds.Status.NumberReady = 3

	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(repo, img).WithObjects(reg, repo, img, ds).Build()
	rr := &ImageRepositoryReconciler{
		Client: c,
		Harbor: &fakeHarbor{user: "robot$acme+puller", pass: "tok-123"},
	}
	if _, err := rr.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(repo)}); err != nil {
		t.Fatalf("ImageRepository Reconcile: %v", err)
	}
	var buildSec corev1.Secret
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: wellknown.BuildNamespace("acme"), Name: wellknown.ImagePullSecretName}, &buildSec); err != nil {
		t.Fatalf("expected pull secret mirrored into build namespace: %v", err)
	}

	cr := &ClusterImageReconciler{Client: c}
	if _, err := cr.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(img)}); err != nil {
		t.Fatalf("ClusterImage Reconcile: %v", err)
	}
	var gotImg imagev1alpha1.ClusterImage
	_ = c.Get(context.Background(), client.ObjectKeyFromObject(img), &gotImg)
	if gotImg.Status.Phase != wellknown.PhaseRunning || gotImg.Status.WarmNodes != 3 || gotImg.Status.TotalNodes != 3 {
		t.Fatalf("ClusterImage status = %+v, want Running 3/3 from DaemonSet status", gotImg.Status)
	}
}

func TestImageRepositoryHonorsSpecDefaultRegistry(t *testing.T) {
	s := imageTestScheme(t)
	reg := &imagev1alpha1.ImageRegistry{
		ObjectMeta: metav1.ObjectMeta{Name: "corp-harbor"},
		Spec:       imagev1alpha1.ImageRegistrySpec{Host: "harbor.corp.local", Default: true},
	}
	repo := &imagev1alpha1.ImageRepository{
		ObjectMeta: metav1.ObjectMeta{Name: "acme-repo", Namespace: "acme"},
		Spec:       imagev1alpha1.ImageRepositorySpec{Workspace: "acme", QuotaGiB: 10},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(repo).WithObjects(reg, repo).Build()
	r := &ImageRepositoryReconciler{
		Client: c,
		Harbor: &fakeHarbor{user: "robot$acme+puller", pass: "tok-123"},
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(repo)}); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	var got imagev1alpha1.ImageRepository
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(repo), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != wellknown.PhaseRunning {
		t.Fatalf("phase = %q, want Running from spec.default registry", got.Status.Phase)
	}
}
