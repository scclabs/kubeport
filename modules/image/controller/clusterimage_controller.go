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
	"fmt"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	imagev1alpha1 "github.com/scclabs/kubeport/apis/image/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/modules/image/pkg/imagebuild"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// ClusterImageReconciler keeps the curated catalogue honest.
//
// The catalogue is not just a list of strings: a workload that pins a digest
// survives a mutable tag, and a node that has pre-pulled the image starts in
// seconds instead of minutes. Both are status the reconciler maintains.
type ClusterImageReconciler struct {
	client.Client
}

// WarmCacheGVK is the DaemonSet that pre-pulls a curated image.
var WarmCacheGVK = schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "DaemonSet"}

// requeueWarm is how often warm coverage is recomputed; node changes also
// trigger a reconcile, this is the backstop.
const (
	requeueWarm           = 10 * time.Minute
	finalizerClusterImage = "image.scclabs.dev/cleanup"
)

// SetupWithManager registers the catalogue controller.
func (r *ClusterImageReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&imagev1alpha1.ClusterImage{}).
		Watches(&corev1.Node{}, handler.EnqueueRequestsFromMapFunc(r.imagesForNode)).
		Named("clusterimage").
		Complete(r)
}

// Reconcile validates the entry and maintains its warm cache.
func (r *ClusterImageReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var img imagev1alpha1.ClusterImage
	if err := r.Get(ctx, req.NamespacedName, &img); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := img.DeepCopy()

	if !img.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.finalize(ctx, &img)
	}

	if err := validateImage(&img); err != nil {
		img.Status.Phase = phaseInvalid
		kubeutil.SetCondition(&img.Status.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionFalse, Reason: "InvalidSpec",
			Message: err.Error(), ObservedGeneration: img.Generation,
		})
		return ctrl.Result{}, r.writeStatus(ctx, &img, base)
	}
	img.Status.Digest = digestOf(img.Spec.Image)
	kubeutil.SetCondition(&img.Status.Conditions, &metav1.Condition{
		Type: condValid, Status: metav1.ConditionTrue, Reason: "Valid",
		Message: "catalogue entry is valid", ObservedGeneration: img.Generation,
	})

	if err := r.reconcileWarmDaemonSet(ctx, &img, &base); err != nil {
		return ctrl.Result{}, err
	}

	warm, total, err := r.warmCoverage(ctx, &img)
	if err != nil {
		return ctrl.Result{}, err
	}
	img.Status.WarmNodes = warm
	img.Status.TotalNodes = total
	img.Status.Phase = cataloguePhase(warm, total, img.Spec.Warmup.Enabled)
	return ctrl.Result{RequeueAfter: requeueWarm}, r.writeStatus(ctx, &img, base)
}

func buildWarmDaemonSet(img *imagev1alpha1.ClusterImage) *appsv1.DaemonSet {
	spec := imagebuild.WarmDaemonSet(img)
	return &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      spec.Name,
			Namespace: spec.Namespace,
			Labels:    spec.Labels,
		},
		Spec: appsv1.DaemonSetSpec{
			Selector: &metav1.LabelSelector{MatchLabels: spec.Selector()},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: spec.Labels},
				Spec: corev1.PodSpec{
					NodeSelector: spec.NodeSelector,
					Tolerations:  []corev1.Toleration{{Operator: corev1.TolerationOpExists}},
					Containers: []corev1.Container{{
						Name:            "warm",
						Image:           spec.Image,
						ImagePullPolicy: corev1.PullIfNotPresent,
						Command:         []string{"/bin/sh", "-c", "trap 'exit 0' TERM INT; while true; do sleep 3600; done"},
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{
								corev1.ResourceCPU:    kubeutil.MustQuantity("10m"),
								corev1.ResourceMemory: kubeutil.MustQuantity("16Mi"),
							},
							Limits: corev1.ResourceList{
								corev1.ResourceCPU:    kubeutil.MustQuantity("50m"),
								corev1.ResourceMemory: kubeutil.MustQuantity("32Mi"),
							},
						},
					}},
				},
			},
		},
	}
}

func (r *ClusterImageReconciler) reconcileWarmDaemonSet(ctx context.Context, img *imagev1alpha1.ClusterImage, base **imagev1alpha1.ClusterImage) error {
	want := buildWarmDaemonSet(img)
	if !img.Spec.Warmup.Enabled {
		ds := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{
			Name:      want.Name,
			Namespace: want.Namespace,
		}}
		if err := kubeutil.DeleteIfExists(ctx, r.Client, ds); err != nil {
			return fmt.Errorf("delete warm daemonset: %w", err)
		}
		if kubeutil.HasFinalizer(img, finalizerClusterImage) || kubeutil.HasFinalizer(img, wellknown.FinalizerStorage) {
			kubeutil.RemoveFinalizer(img, finalizerClusterImage)
			kubeutil.RemoveFinalizer(img, wellknown.FinalizerStorage)
			if err := r.Patch(ctx, img, client.MergeFrom(*base)); err != nil {
				return fmt.Errorf("remove clusterimage finalizer: %w", err)
			}
			*base = img.DeepCopy()
		}
		return nil
	}

	if kubeutil.AddFinalizer(img, finalizerClusterImage) {
		if err := r.Patch(ctx, img, client.MergeFrom(*base)); err != nil {
			return fmt.Errorf("add clusterimage finalizer: %w", err)
		}
		*base = img.DeepCopy()
	}

	var cur appsv1.DaemonSet
	err := r.Get(ctx, client.ObjectKeyFromObject(want), &cur)
	if apierrors.IsNotFound(err) {
		if err := r.Create(ctx, want); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create warm daemonset: %w", err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("get warm daemonset: %w", err)
	}
	if apiequality.Semantic.DeepEqual(cur.Labels, want.Labels) &&
		apiequality.Semantic.DeepEqual(cur.Spec.Selector, want.Spec.Selector) &&
		apiequality.Semantic.DeepEqual(cur.Spec.Template, want.Spec.Template) {
		return nil
	}
	cur.Labels = want.Labels
	cur.Spec.Selector = want.Spec.Selector
	cur.Spec.Template = want.Spec.Template
	if err := r.Update(ctx, &cur); err != nil {
		return fmt.Errorf("update warm daemonset: %w", err)
	}
	return nil
}

// warmCoverage reports how many nodes currently hold the warm image.
// It prefers the live warm DaemonSet's status (DesiredNumberScheduled /
// NumberReady) when present and falls back to matching node labels when
// DaemonSet status has not been populated yet.
func (r *ClusterImageReconciler) warmCoverage(ctx context.Context, img *imagev1alpha1.ClusterImage) (warm, total int32, err error) {
	if img.Spec.Warmup.Enabled {
		var ds appsv1.DaemonSet
		dsKey := client.ObjectKey{Namespace: wellknown.SystemNamespace, Name: imagebuild.WarmDaemonSet(img).Name}
		if getErr := r.Get(ctx, dsKey, &ds); getErr == nil {
			if ds.Status.DesiredNumberScheduled > 0 {
				ready := ds.Status.NumberReady
				if ready > ds.Status.DesiredNumberScheduled {
					ready = ds.Status.DesiredNumberScheduled
				}
				if ready < 0 {
					ready = 0
				}
				return ready, ds.Status.DesiredNumberScheduled, nil
			}
		} else if !apierrors.IsNotFound(getErr) {
			return 0, 0, fmt.Errorf("get warm daemonset: %w", getErr)
		}
	}

	var nodes corev1.NodeList
	if err := r.List(ctx, &nodes); err != nil {
		return 0, 0, fmt.Errorf("list nodes: %w", err)
	}
	sel := labels.SelectorFromSet(img.Spec.Warmup.NodeSelector)
	key := "kubeport.scclabs.dev/warm-" + wellknown.SanitizeName(img.Name)
	for i := range nodes.Items {
		if !sel.Matches(labels.Set(nodes.Items[i].Labels)) {
			continue
		}
		total++
		if img.Spec.Warmup.Enabled && nodes.Items[i].Labels[key] == "true" {
			warm++
		}
	}
	return warm, total, nil
}

// finalize removes the warm daemonset.
func (r *ClusterImageReconciler) finalize(ctx context.Context, img *imagev1alpha1.ClusterImage) error {
	hasNew := kubeutil.HasFinalizer(img, finalizerClusterImage)
	hasLegacy := kubeutil.HasFinalizer(img, wellknown.FinalizerStorage)
	if !hasNew && !hasLegacy {
		return nil
	}
	ds := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{
		Name:      imagebuild.WarmDaemonSet(img).Name,
		Namespace: wellknown.SystemNamespace,
	}}
	if err := kubeutil.DeleteIfExists(ctx, r.Client, ds); err != nil {
		return err
	}
	base := img.DeepCopy()
	kubeutil.RemoveFinalizer(img, finalizerClusterImage)
	kubeutil.RemoveFinalizer(img, wellknown.FinalizerStorage)
	return r.Patch(ctx, img, client.MergeFrom(base))
}

// validateImage checks the entry an agent can most easily get wrong.
func validateImage(img *imagev1alpha1.ClusterImage) error {
	if strings.TrimSpace(img.Spec.Image) == "" {
		return fmt.Errorf("spec.image is required")
	}
	if !strings.Contains(img.Spec.Image, "/") {
		return fmt.Errorf("spec.image %q must be a fully qualified reference", img.Spec.Image)
	}
	for _, s := range img.Spec.Scopes {
		switch s {
		case "devbox", "train", "infer", "rl", "sandbox":
		default:
			return fmt.Errorf("spec.scopes: %q is not a workload kind", s)
		}
	}
	return nil
}

// digestOf returns the pinned digest when the reference carries one, and ""
// for a mutable tag. The catalogue reports what it was told rather than
// guessing, because resolving a tag needs a registry round-trip the operator
// can do through the build path instead.
func digestOf(ref string) string {
	if _, digest, ok := strings.Cut(ref, "@"); ok {
		return digest
	}
	return ""
}

func (r *ClusterImageReconciler) writeStatus(ctx context.Context, img, base *imagev1alpha1.ClusterImage) error {
	img.Status.ObservedGeneration = img.Generation
	if err := r.Status().Patch(ctx, img, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch clusterimage status: %w", err)
	}
	return nil
}

// imagesForNode re-reconciles every warm image when a node joins or leaves,
// because coverage is a property of the node set, not of any one image.
func (r *ClusterImageReconciler) imagesForNode(ctx context.Context, _ client.Object) []reconcile.Request {
	var images imagev1alpha1.ClusterImageList
	if err := r.List(ctx, &images); err != nil {
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(images.Items))
	for i := range images.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&images.Items[i])})
	}
	return reqs
}

// cataloguePhase reports catalogue health.
//
// A curated image is Ready once it is valid; warm coverage is a separate
// number rather than a phase, because an image nobody has pulled yet is still
// perfectly usable on first pull.
func cataloguePhase(warm, total int32, warmup bool) string {
	if !warmup {
		return wellknown.PhaseRunning
	}
	switch {
	case total == 0 || warm == 0:
		return wellknown.PhasePending
	case warm < total:
		return "Warming"
	default:
		return wellknown.PhaseRunning
	}
}
