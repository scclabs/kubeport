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
	"io"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	imagev1alpha1 "github.com/scclabs/kubeport/apis/image/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/modules/image/pkg/imagebuild"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// ImageBuildReconciler executes one image production request.
//
// A build is a pod, not a Job: the build controller wants its own pod-level
// timeout, its own log-tail capture into status, and no retry storm — a failed
// build is a user error far more often than a transient one, and re-running a
// 40-minute build because the pod was evicted wastes more than it saves.
type ImageBuildReconciler struct {
	client.Client
	// Logs reads a pod's container log; it is injected so the controller does
	// not need the REST config and so tests can fake build output.
	Logs PodLogReader
}

// PodLogReader reads a pod container's log tail.
type PodLogReader func(ctx context.Context, namespace, pod, container string) (string, error)

// requeueBuild is the poll interval while a build pod runs.
const requeueBuild = 10 * time.Second

// SetupWithManager registers the build controller, watching both same-namespace
// owned pods and cross-namespace isolated build pods via LabelImageBuildName.
func (r *ImageBuildReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&imagev1alpha1.ImageBuild{}).
		Owns(&corev1.Pod{}).
		Watches(&corev1.Pod{}, handler.EnqueueRequestsFromMapFunc(func(_ context.Context, obj client.Object) []reconcile.Request {
			labels := obj.GetLabels()
			name := labels[wellknown.LabelImageBuildName]
			ns := labels[wellknown.LabelImageBuildNamespace]
			if name == "" || ns == "" {
				return nil
			}
			return []reconcile.Request{{NamespacedName: types.NamespacedName{Name: name, Namespace: ns}}}
		})).
		Named("imagebuild").
		Complete(r)
}

// Reconcile runs the build pod to completion and records the result.
func (r *ImageBuildReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var build imagev1alpha1.ImageBuild
	if err := r.Get(ctx, req.NamespacedName, &build); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !build.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.finalize(ctx, &build)
	}
	base := build.DeepCopy()
	if isTerminal(&build) {
		return ctrl.Result{}, nil
	}
	if build.Spec.Workspace != "" && wellknown.WorkspaceNamespace(build.Spec.Workspace) != build.Namespace {
		return r.finish(ctx, &build, base, wellknown.PhaseFailed, "InvalidSpec",
			fmt.Sprintf("spec.workspace %q does not match namespace %q", build.Spec.Workspace, build.Namespace))
	}
	if !kubeutil.HasFinalizer(&build, wellknown.FinalizerImageBuild) {
		kubeutil.AddFinalizer(&build, wellknown.FinalizerImageBuild)
		if err := r.Patch(ctx, &build, client.MergeFrom(base)); err != nil {
			return ctrl.Result{}, fmt.Errorf("add finalizer: %w", err)
		}
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}
	if build.Status.StartTime != nil && timedOut(&build) {
		return r.finish(ctx, &build, base, wellknown.PhaseFailed, "Timeout", "build exceeded spec.timeoutSeconds")
	}

	source, err := r.resolveSource(ctx, &build)
	if err != nil {
		return r.finish(ctx, &build, base, wellknown.PhaseFailed, "InvalidSpec", err.Error())
	}
	want, err := imagebuild.BuildPod(&build, source)
	if err != nil {
		return r.finish(ctx, &build, base, wellknown.PhaseFailed, "InvalidSpec", err.Error())
	}
	if err := r.ensureBuildNamespace(ctx, &build); err != nil {
		return ctrl.Result{}, err
	}
	if err := r.ensureBuildContextConfigMap(ctx, &build); err != nil {
		return ctrl.Result{}, err
	}

	var pod corev1.Pod
	getErr := r.Get(ctx, client.ObjectKeyFromObject(want), &pod)
	if apierrors.IsNotFound(getErr) {
		// Only attach ControllerReference when the pod runs in the same
		// namespace as the ImageBuild; cross-namespace isolated pods in
		// {workspace}-build are garbage-collected via FinalizerImageBuild.
		if want.Namespace == build.Namespace {
			if err := controllerutil.SetControllerReference(&build, want, r.Scheme()); err != nil {
				return ctrl.Result{}, fmt.Errorf("own build pod: %w", err)
			}
		}
		if err := r.Create(ctx, want); err != nil && !apierrors.IsAlreadyExists(err) {
			return ctrl.Result{}, fmt.Errorf("create build pod: %w", err)
		}
		now := metav1.Now()
		build.Status.StartTime = &now
		build.Status.Phase = phaseBuilding
		kubeutil.SetCondition(&build.Status.Conditions, &metav1.Condition{
			Type: condBuild, Status: metav1.ConditionFalse, Reason: "Running",
			Message: "build pod started", ObservedGeneration: build.Generation,
		})
		return ctrl.Result{RequeueAfter: requeueBuild}, r.writeStatus(ctx, &build, base)
	}
	if getErr != nil {
		return ctrl.Result{}, fmt.Errorf("get build pod: %w", getErr)
	}

	switch pod.Status.Phase {
	case corev1.PodSucceeded:
		log := r.logTail(ctx, &pod)
		result, ok := imagebuild.ParseResult(log)
		if !ok {
			return r.finish(ctx, &build, base, wellknown.PhaseFailed, "NoResult",
				"build finished without a result line; log tail: "+log)
		}
		build.Status.Image = result.Image
		build.Status.Digest = result.Digest
		build.Status.SizeBytes = result.SizeBytes
		return r.finish(ctx, &build, base, wellknown.PhaseSucceeded, "Succeeded", "image "+result.Image)
	case corev1.PodFailed:
		log := r.logTail(ctx, &pod)
		build.Status.LogTail = log
		return r.finish(ctx, &build, base, wellknown.PhaseFailed, "BuildFailed", log)
	}
	return ctrl.Result{RequeueAfter: requeueBuild}, nil
}

// resolveSource names the filesystem a non-BuildKit mode exports.
//
// A snapshot is a devbox's system disk: its overlay upper layer is exactly
// "what the user installed", so a snapshot exports the upper/ subpath of the
// claim the devbox module wrote. The name comes from wellknown rather than
// from a format string here, because devbox creates the same claim and a drift
// between the two would produce an image of an empty directory.
//
// The claim is checked before the pod exists. A missing claim leaves the pod
// Pending on a volume it can never get, and the timeout that eventually fires
// reports "build exceeded spec.timeoutSeconds" — true, and useless. "devbox
// has no system disk yet" points at the actual cause.
func (r *ImageBuildReconciler) resolveSource(ctx context.Context, build *imagev1alpha1.ImageBuild) (imagebuild.BuildSource, error) {
	switch build.Spec.Mode {
	case imagev1alpha1.BuildModeSnapshot:
		ns := wellknown.WorkspaceNamespace(build.Spec.Workspace)
		claim := wellknown.DevBoxSystemDiskClaim(build.Spec.SourceRef)
		var pvc corev1.PersistentVolumeClaim
		err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: claim}, &pvc)
		if apierrors.IsNotFound(err) {
			return imagebuild.BuildSource{}, fmt.Errorf(
				"devbox %q has no system disk claim %q in namespace %q: start the devbox first, then submit the snapshot",
				build.Spec.SourceRef, claim, ns)
		}
		if err != nil {
			return imagebuild.BuildSource{}, fmt.Errorf("get devbox system disk claim %q: %w", claim, err)
		}
		return imagebuild.BuildSource{
			Claim:    claim,
			SubPath:  wellknown.DevBoxUpperDirSubPath,
			NodeName: r.sourceNode(ctx, ns, &pvc, build.Spec.SourceRef),
		}, nil
	case imagev1alpha1.BuildModeCommit:
		// A commit exports a workload's root filesystem, which the runtime keeps
		// somewhere only that runtime knows. The spec therefore names the volume
		// that holds it, and the pod mounts it at /source instead of /workspace.
		if ctxSpec := build.Spec.BuildContext; ctxSpec != nil && ctxSpec.Type == "PVC" && ctxSpec.PVCName != "" {
			return imagebuild.BuildSource{Claim: ctxSpec.PVCName, SubPath: ctxSpec.SubPath}, nil
		}
	}
	return imagebuild.BuildSource{}, nil
}

// sourceNode names the node the source volume is attached to, so the build pod
// can be scheduled to it.
//
// The claim's selected-node annotation is the authoritative answer and outlives
// the devbox: it is what the provisioner wrote when the volume was created, so a
// snapshot of a stopped devbox is still placed correctly. The devbox pod is the
// fallback for a volume bound by hand. An empty result is not an error — a
// freshly created claim may not have been bound yet — but it is also the shape
// of the failure this exists to prevent, so the caller is told why nothing is
// pinned.
func (r *ImageBuildReconciler) sourceNode(ctx context.Context, ns string, pvc *corev1.PersistentVolumeClaim, devbox string) string {
	if node := pvc.Annotations["volume.kubernetes.io/selected-node"]; node != "" {
		return node
	}
	var pod corev1.Pod
	key := client.ObjectKey{Namespace: ns, Name: wellknown.SanitizeName(devbox)}
	if err := r.Get(ctx, key, &pod); err == nil {
		return pod.Spec.NodeName
	}
	return ""
}

func (r *ImageBuildReconciler) ensureBuildContextConfigMap(ctx context.Context, build *imagev1alpha1.ImageBuild) error {
	cm, err := imagebuild.BuildContextConfigMap(build)
	if err != nil || cm == nil {
		return err
	}
	if cm.Namespace == build.Namespace {
		if err := controllerutil.SetControllerReference(build, cm, r.Scheme()); err != nil {
			return fmt.Errorf("own build context configmap: %w", err)
		}
	}
	var cur corev1.ConfigMap
	err = r.Get(ctx, client.ObjectKeyFromObject(cm), &cur)
	if apierrors.IsNotFound(err) {
		if err := r.Create(ctx, cm); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create build context configmap: %w", err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("get build context configmap: %w", err)
	}
	return nil
}

// ensureBuildNamespace guarantees the namespace a build pod runs in exists.
//
// The workspace module owns the tenant's workload namespace; the build
// namespace is this module's own isolation boundary, so it creates it here
// rather than waiting for a module it is forbidden to import.
func (r *ImageBuildReconciler) ensureBuildNamespace(ctx context.Context, build *imagev1alpha1.ImageBuild) error {
	ns := imagebuild.BuildPodNamespace(build)
	ws := build.Spec.Workspace
	if ws == "" {
		ws = build.Namespace
	}
	if _, err := kubeutil.EnsureNamespace(ctx, r.Client, ns, ws, nil); err != nil {
		return err
	}
	// The build pod names a service account, and Kubernetes refuses to admit a
	// pod whose account does not exist — so a build in a fresh tenant would sit
	// at ContainerCreating forever with no event pointing here. The account is
	// created with the namespace because the namespace name is per-tenant and
	// the chart cannot enumerate it.
	sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{
		Name:      imagebuild.BuildServiceAccount,
		Namespace: ns,
		Labels:    map[string]string{wellknown.LabelWorkspace: ws},
	}}
	if err := r.Create(ctx, sa); err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("create build service account: %w", err)
	}
	if ns != build.Namespace {
		var pullSec corev1.Secret
		if err := r.Get(ctx, client.ObjectKey{Namespace: build.Namespace, Name: wellknown.ImagePullSecretName}, &pullSec); err == nil {
			var curBuildSec corev1.Secret
			if getErr := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: wellknown.ImagePullSecretName}, &curBuildSec); apierrors.IsNotFound(getErr) {
				mirror := &corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{
						Name:      wellknown.ImagePullSecretName,
						Namespace: ns,
						Labels:    map[string]string{wellknown.LabelWorkspace: ws},
					},
					Type: pullSec.Type,
					Data: pullSec.Data,
				}
				if createErr := r.Create(ctx, mirror); createErr != nil && !apierrors.IsAlreadyExists(createErr) {
					return fmt.Errorf("mirror pull secret into %s: %w", ns, createErr)
				}
			}
		}
	}
	return nil
}

// podLogTail builds the reader the reconciler injects.
//
// Bounded in both directions: the tail asks for the last 200 lines and retains
// the trailing 8KiB (never truncating off the end where the JSON result line
// lives).
func podLogTail(cs kubernetes.Interface) PodLogReader {
	return func(ctx context.Context, namespace, pod, container string) (string, error) {
		tail := int64(200)
		stream, err := cs.CoreV1().Pods(namespace).GetLogs(pod, &corev1.PodLogOptions{
			Container: container,
			TailLines: &tail,
		}).Stream(ctx)
		if err != nil {
			return "", err
		}
		defer func() { _ = stream.Close() }()

		const (
			maxRead = 1 << 20 // cap stream read at 1MiB
			maxLog  = 8 << 10 // retain trailing 8KiB
		)
		data, err := io.ReadAll(io.LimitReader(stream, maxRead))
		if err != nil && len(data) == 0 {
			return "", err
		}
		if len(data) > maxLog {
			data = data[len(data)-maxLog:]
		}
		return strings.TrimSpace(string(data)), nil
	}
}

// logTail reads the container's Kubernetes termination-log message first (where
// the helper writes its structured JSON result reliably even under verbose
// build output), falling back to the trailing 8KiB of container logs.
func (r *ImageBuildReconciler) logTail(ctx context.Context, pod *corev1.Pod) string {
	for i := range pod.Status.ContainerStatuses {
		cs := &pod.Status.ContainerStatuses[i]
		if cs.State.Terminated != nil && strings.TrimSpace(cs.State.Terminated.Message) != "" {
			return strings.TrimSpace(cs.State.Terminated.Message)
		}
	}
	if r.Logs == nil || len(pod.Spec.Containers) == 0 {
		return ""
	}
	out, err := r.Logs(ctx, pod.Namespace, pod.Name, pod.Spec.Containers[0].Name)
	if err != nil {
		return ""
	}
	return out
}

// finish records a terminal build state.
func (r *ImageBuildReconciler) finish(ctx context.Context, build, base *imagev1alpha1.ImageBuild, phase, reason, msg string) (ctrl.Result, error) {
	now := metav1.Now()
	build.Status.Phase = phase
	build.Status.CompletionTime = &now
	status := metav1.ConditionTrue
	if phase != wellknown.PhaseSucceeded {
		status = metav1.ConditionFalse
	}
	kubeutil.SetCondition(&build.Status.Conditions, &metav1.Condition{
		Type: condBuild, Status: status, Reason: reason, Message: msg,
		ObservedGeneration: build.Generation,
	})
	if err := r.writeStatus(ctx, build, base); err != nil {
		return ctrl.Result{}, err
	}
	// The pod is removed once its result is safely in status; a build pod
	// holds privileged access and should not linger.
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Name: imagebuild.BuildPodName(build), Namespace: imagebuild.BuildPodNamespace(build),
	}}
	if err := kubeutil.DeleteIfExists(ctx, r.Client, pod); err != nil {
		return ctrl.Result{}, err
	}
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
		Name: imagebuild.BuildContextConfigMapName(build), Namespace: imagebuild.BuildPodNamespace(build),
	}}
	if err := kubeutil.DeleteIfExists(ctx, r.Client, cm); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

// timedOut reports whether the build exceeded its budget.
func timedOut(build *imagev1alpha1.ImageBuild) bool {
	limit := build.Spec.TimeoutSeconds
	if limit <= 0 {
		limit = 3600
	}
	return time.Since(build.Status.StartTime.Time) > time.Duration(limit)*time.Second
}

// isTerminal reports whether no further work is needed.
func isTerminal(build *imagev1alpha1.ImageBuild) bool {
	switch build.Status.Phase {
	case wellknown.PhaseSucceeded, wellknown.PhaseFailed, "Canceled":
		return true
	}
	return false
}

// finalize removes the build pod.
func (r *ImageBuildReconciler) finalize(ctx context.Context, build *imagev1alpha1.ImageBuild) error {
	if !kubeutil.HasFinalizer(build, wellknown.FinalizerImageBuild) {
		return nil
	}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Name: imagebuild.BuildPodName(build), Namespace: imagebuild.BuildPodNamespace(build),
	}}
	if err := kubeutil.DeleteIfExists(ctx, r.Client, pod); err != nil {
		return err
	}
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
		Name: imagebuild.BuildContextConfigMapName(build), Namespace: imagebuild.BuildPodNamespace(build),
	}}
	if err := kubeutil.DeleteIfExists(ctx, r.Client, cm); err != nil {
		return err
	}
	base := build.DeepCopy()
	kubeutil.RemoveFinalizer(build, wellknown.FinalizerImageBuild)
	return r.Patch(ctx, build, client.MergeFrom(base))
}

func (r *ImageBuildReconciler) writeStatus(ctx context.Context, build, base *imagev1alpha1.ImageBuild) error {
	build.Status.ObservedGeneration = build.Generation
	if err := r.Status().Patch(ctx, build, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch imagebuild status: %w", err)
	}
	return nil
}
