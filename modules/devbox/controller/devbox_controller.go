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
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	devboxv1alpha1 "github.com/scclabs/kubeport/apis/devbox/v1alpha1"
	imagev1alpha1 "github.com/scclabs/kubeport/apis/image/v1alpha1"
	storagev1alpha1 "github.com/scclabs/kubeport/apis/storage/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/devbox/pkg/devboxpack"
	"github.com/scclabs/kubeport/modules/devbox/pkg/sshhost"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// DevBoxReconciler turns a DevBox CR into a persistent OverlayFS development
// pod with a built-in SSH server, ClusterIP Service, and RWO system disk PVC.
type DevBoxReconciler struct {
	client.Client
	// Now is injectable so idle-shutdown tests do not sleep.
	Now func() time.Time
}

const (
	condPod       = "PodReady"
	condDisk      = "DiskReady"
	condSSHConfig = "SSHKeysReady"
	condPaused    = "Paused"
	condVolumes   = "VolumesReady"
)

const (
	// RequeueWhileRunning re-checks a running box periodically so idle shutdown
	// triggers promptly without external events.
	RequeueWhileRunning = 5 * time.Minute
	// RequeuePending retries when referenced cluster objects (images, flavors, pools, volumes) are not ready yet.
	RequeuePending = 15 * time.Second
)

// SetupWithManager registers the DevBox controller.
func (r *DevBoxReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.Now == nil {
		r.Now = time.Now
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&devboxv1alpha1.DevBox{}).
		Owns(&corev1.Pod{}).
		Owns(&corev1.Service{}).
		Owns(&corev1.Secret{}).
		Owns(&corev1.PersistentVolumeClaim{}).
		Watches(&corev1.Secret{}, handler.EnqueueRequestsFromMapFunc(r.devBoxesForAuthSecret)).
		Watches(&workspacev1alpha1.Workspace{}, handler.EnqueueRequestsFromMapFunc(r.devBoxesForWorkspace)).
		Watches(&workspacev1alpha1.ResourcePool{}, handler.EnqueueRequestsFromMapFunc(r.devBoxesForResourcePool)).
		Watches(&workspacev1alpha1.InstanceType{}, handler.EnqueueRequestsFromMapFunc(r.devBoxesForInstanceType)).
		Named("devbox").
		Complete(r)
}

func (r *DevBoxReconciler) devBoxesForAuthSecret(ctx context.Context, obj client.Object) []reconcile.Request {
	if obj.GetName() != wellknown.DevBoxAuthorizedKeysSecret {
		return nil
	}
	return r.devBoxesInNamespace(ctx, obj.GetNamespace())
}

func (r *DevBoxReconciler) devBoxesForWorkspace(ctx context.Context, obj client.Object) []reconcile.Request {
	return r.devBoxesInNamespace(ctx, wellknown.WorkspaceNamespace(obj.GetName()))
}

func (r *DevBoxReconciler) devBoxesInNamespace(ctx context.Context, ns string) []reconcile.Request {
	var list devboxv1alpha1.DevBoxList
	if err := r.List(ctx, &list, client.InNamespace(ns)); err != nil {
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
	}
	return reqs
}

func (r *DevBoxReconciler) devBoxesForResourcePool(ctx context.Context, obj client.Object) []reconcile.Request {
	var list devboxv1alpha1.DevBoxList
	if err := r.List(ctx, &list); err != nil {
		return nil
	}
	name := obj.GetName()
	reqs := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		db := &list.Items[i]
		if db.Spec.ResourcePool == name || db.Status.ResourcePool == name || (db.Spec.ResourcePool == "" && db.Status.ResourcePool == "") {
			reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(db)})
		}
	}
	return reqs
}

func (r *DevBoxReconciler) devBoxesForInstanceType(ctx context.Context, obj client.Object) []reconcile.Request {
	var list devboxv1alpha1.DevBoxList
	if err := r.List(ctx, &list); err != nil {
		return nil
	}
	name := obj.GetName()
	reqs := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		db := &list.Items[i]
		if db.Spec.InstanceType == name || db.Status.InstanceType == name || db.Spec.InstanceType == "" {
			reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(db)})
		}
	}
	return reqs
}

func (r *DevBoxReconciler) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Reconcile drives one DevBox toward its desired Pod, Service, HostKey Secret, and SystemDisk PVC state.
func (r *DevBoxReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var db devboxv1alpha1.DevBox
	if err := r.Get(ctx, req.NamespacedName, &db); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := db.DeepCopy()

	if !db.DeletionTimestamp.IsZero() {
		if kubeutil.RemoveFinalizer(&db, wellknown.FinalizerDevbox) {
			if err := r.Patch(ctx, &db, client.MergeFrom(base)); err != nil {
				return ctrl.Result{}, err
			}
		}
		return ctrl.Result{}, nil
	}

	if kubeutil.AddFinalizer(&db, wellknown.FinalizerDevbox) {
		if err := r.Patch(ctx, &db, client.MergeFrom(base)); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}

	if err := kubeutil.ValidateWorkspaceNamespace(&db, strings.TrimSpace(db.Spec.Workspace)); err != nil {
		return r.failSpec(ctx, &db, base, condPod, "WorkspaceMismatch", err.Error())
	}
	wsName := devboxpack.WorkspaceName(&db)

	wsPtr, err := r.getWorkspace(ctx, wsName)
	if err != nil {
		return ctrl.Result{}, err
	}
	if wsPtr != nil && wsPtr.Spec.Suspend {
		if kubeutil.ApplyAnnotation(&db, wellknown.AnnotationDiagnosisCode, wellknown.DiagWorkspaceSuspended) {
			if pErr := r.Patch(ctx, &db, client.MergeFrom(base)); pErr != nil {
				return ctrl.Result{}, pErr
			}
			base = db.DeepCopy()
		}
		return r.reconcileWorkspaceSuspended(ctx, &db, base)
	}
	if sc := strings.TrimSpace(db.Spec.StorageClassName); sc != "" && wsPtr != nil && len(wsPtr.Spec.StoragePools) > 0 && !slices.Contains(wsPtr.Spec.StoragePools, sc) {
		return r.failSpec(ctx, &db, base, condDisk, "StoragePoolDenied",
			fmt.Sprintf("storage class %q is not in workspace %q storagePools", sc, wsPtr.Name))
	}
	if db.Annotations[wellknown.AnnotationDiagnosisCode] == wellknown.DiagWorkspaceSuspended {
		if kubeutil.RemoveAnnotation(&db, wellknown.AnnotationDiagnosisCode) {
			if pErr := r.Patch(ctx, &db, client.MergeFrom(base)); pErr != nil {
				return ctrl.Result{}, pErr
			}
			base = db.DeepCopy()
		}
	}

	effectiveQueue, err := r.resolveEffectiveQueue(ctx, db.Namespace, db.Spec.Queue)
	if err != nil {
		return ctrl.Result{}, err
	}
	if err := kubeutil.ValidateQueueAdmission(wellknown.WorkloadDevBox, effectiveQueue, false); err != nil {
		return r.failSpec(ctx, &db, base, condPod, "InvalidQueue", err.Error())
	}

	image, pendingMsg, err := r.resolveImage(ctx, &db)
	if err != nil {
		return ctrl.Result{}, err
	}
	if pendingMsg != "" {
		return r.pendingSpec(ctx, &db, base, condPod, "DefaultImageNotFound", pendingMsg)
	}

	placed, err := r.resolvePlacement(ctx, &db, wsPtr, effectiveQueue)
	if err != nil {
		return ctrl.Result{}, err
	}
	if placed.failed != nil {
		return r.failSpec(ctx, &db, base, condPod, placed.failed.reason, placed.failed.message)
	}
	if placed.pending != nil {
		return r.pendingSpec(ctx, &db, base, condPod, placed.pending.reason, placed.pending.message)
	}
	poolName, poolSpec, itName, itSpec := placed.poolName, placed.poolSpec, placed.itName, placed.itSpec

	db.Status.ResourcePool = poolName
	db.Status.InstanceType = itName
	db.Status.Queue = effectiveQueue
	db.Status.ActiveImage = image

	vols, volPending, volErr := r.resolveVolumes(ctx, &db, wsName)
	if volErr != nil {
		return r.failSpec(ctx, &db, base, condVolumes, "InvalidVolumes", volErr.Error())
	}
	if volPending != "" {
		return r.pendingSpec(ctx, &db, base, condVolumes, "VolumeNotFound", volPending)
	}
	if _, _, _, err := devboxpack.ComputeResources(&db, itSpec); err != nil {
		return r.failSpec(ctx, &db, base, condPod, "InvalidResources", err.Error())
	}

	wsMsg := "ephemeral /workspace (persistWorkspace=false)"
	if devboxpack.PersistWorkspace(&db, vols) {
		wsMsg = "persistent /workspace subPath on system disk"
	}
	kubeutil.SetCondition(&db.Status.Conditions, &metav1.Condition{
		Type:               condVolumes,
		Status:             metav1.ConditionTrue,
		Reason:             "Validated",
		Message:            fmt.Sprintf("validated %d volume mount(s); %s", len(vols), wsMsg),
		ObservedGeneration: db.Generation,
	})

	buildIn := &devboxpack.BuildInput{
		Workspace:      wsName,
		Image:          image,
		PoolName:       poolName,
		Pool:           poolSpec,
		InstanceType:   itName,
		Flavor:         itSpec,
		EffectiveQueue: effectiveQueue,
		Volumes:        vols,
		Rebase:         strings.EqualFold(db.Annotations[devboxpack.AnnotationRebase], "true"),
	}

	pvc, err := r.ensureSystemDiskPVC(ctx, &db, buildIn)
	if err != nil {
		return r.failSpec(ctx, &db, base, condDisk, "DiskError", err.Error())
	}
	db.Status.RootDiskPVC = pvc.Name
	db.Status.SystemDiskUsedGiB = devboxpack.SystemDiskGiB(&db, buildIn.Flavor)
	if pvc.Status.Phase == corev1.ClaimBound {
		kubeutil.SetCondition(&db.Status.Conditions, &metav1.Condition{
			Type:               condDisk,
			Status:             metav1.ConditionTrue,
			Reason:             "Bound",
			Message:            fmt.Sprintf("system disk PVC %s (%dGi) bound", pvc.Name, db.Status.SystemDiskUsedGiB),
			ObservedGeneration: db.Generation,
		})
	} else {
		kubeutil.SetCondition(&db.Status.Conditions, &metav1.Condition{
			Type:               condDisk,
			Status:             metav1.ConditionFalse,
			Reason:             "Pending",
			Message:            fmt.Sprintf("system disk PVC %s (%dGi) waiting for binding", pvc.Name, db.Status.SystemDiskUsedGiB),
			ObservedGeneration: db.Generation,
		})
	}

	if err := r.ensureSSHHostKeySecret(ctx, &db, buildIn); err != nil {
		return r.failSpec(ctx, &db, base, condSSHConfig, "SSHKeyError", err.Error())
	}

	now := r.now()
	if devboxpack.RequireSuspended(&db, now) {
		return r.reconcileSuspended(ctx, &db, base, now)
	}

	kubeutil.SetCondition(&db.Status.Conditions, &metav1.Condition{
		Type:               condPaused,
		Status:             metav1.ConditionFalse,
		Reason:             "Active",
		Message:            "devbox is active",
		ObservedGeneration: db.Generation,
	})

	if err := r.ensureService(ctx, &db, buildIn); err != nil {
		return ctrl.Result{}, err
	}

	res, err := r.reconcilePod(ctx, &db, buildIn, pvc, now)
	if err != nil {
		return ctrl.Result{}, err
	}
	if err := r.writeStatus(ctx, &db, base); err != nil {
		return ctrl.Result{}, err
	}
	return res, nil
}

type statusProblem struct {
	reason  string
	message string
}

func (r *DevBoxReconciler) getWorkspace(ctx context.Context, wsName string) (*workspacev1alpha1.Workspace, error) {
	if wsName == "" {
		return nil, nil
	}
	var ws workspacev1alpha1.Workspace
	err := r.Get(ctx, client.ObjectKey{Name: wsName}, &ws)
	if err == nil {
		return &ws, nil
	}
	if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) || runtime.IsNotRegisteredError(err) {
		return nil, nil
	}
	return nil, err
}

func (r *DevBoxReconciler) resolveEffectiveQueue(ctx context.Context, ns, explicitQueue string) (string, error) {
	if q := strings.TrimSpace(explicitQueue); q != "" {
		return q, nil
	}
	var qObj workspacev1alpha1.Queue
	err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: wellknown.QueueOnDemand}, &qObj)
	if err == nil {
		return wellknown.QueueOnDemand, nil
	}
	if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) || runtime.IsNotRegisteredError(err) {
		return "", nil
	}
	return "", err
}

func (r *DevBoxReconciler) resolveImage(ctx context.Context, db *devboxv1alpha1.DevBox) (image, pendingMsg string, err error) {
	if img := strings.TrimSpace(db.Spec.Image); img != "" {
		return img, "", nil
	}
	var list imagev1alpha1.ClusterImageList
	if lErr := r.List(ctx, &list); lErr != nil {
		if meta.IsNoMatchError(lErr) || runtime.IsNotRegisteredError(lErr) {
			return "", "no default ClusterImage with scope devbox found; specify spec.image", nil
		}
		return "", "", fmt.Errorf("list ClusterImages: %w", lErr)
	}
	if img, ok := devboxpack.SelectDefaultImage(list.Items); ok {
		return img, "", nil
	}
	return "", "no default ClusterImage with scope devbox found; specify spec.image or create a ClusterImage", nil
}

type placementResult struct {
	poolName string
	poolSpec *workspacev1alpha1.ResourcePoolSpec
	itName   string
	itSpec   *workspacev1alpha1.InstanceTypeSpec
	pending  *statusProblem
	failed   *statusProblem
}

func (r *DevBoxReconciler) resolvePlacement(
	ctx context.Context,
	db *devboxv1alpha1.DevBox,
	ws *workspacev1alpha1.Workspace,
	effectiveQueue string,
) (placementResult, error) {
	var res placementResult

	if explicitPool := strings.TrimSpace(db.Spec.ResourcePool); explicitPool != "" {
		var pool workspacev1alpha1.ResourcePool
		if gErr := r.Get(ctx, client.ObjectKey{Name: explicitPool}, &pool); gErr != nil {
			if apierrors.IsNotFound(gErr) {
				res.pending = &statusProblem{
					reason:  "ResourcePoolNotFound",
					message: fmt.Sprintf("resourcePool %q does not exist", explicitPool),
				}
				return res, nil
			}
			return res, fmt.Errorf("get ResourcePool %s: %w", explicitPool, gErr)
		}
		if vErr := kubeutil.ValidatePoolAccess(ws, &pool, wellknown.WorkloadDevBox); vErr != nil {
			res.pending = &statusProblem{reason: "ResourcePoolDenied", message: vErr.Error()}
		} else if !kubeutil.IsPoolAcceptingNewWorkloads(&pool) {
			res.pending = &statusProblem{
				reason:  "PoolUnavailable",
				message: fmt.Sprintf("resourcePool %q is %s", pool.Name, kubeutil.PoolAvailabilityState(&pool)),
			}
		}
		if res.pending != nil {
			return res, nil
		}
		res.poolName = pool.Name
		res.poolSpec = kubeutil.EffectivePoolSpec(&pool)
	}

	if explicitIT := strings.TrimSpace(db.Spec.InstanceType); explicitIT != "" {
		var it workspacev1alpha1.InstanceType
		if gErr := r.Get(ctx, client.ObjectKey{Name: explicitIT}, &it); gErr != nil {
			if apierrors.IsNotFound(gErr) {
				res.pending = &statusProblem{
					reason:  "InstanceTypeNotFound",
					message: fmt.Sprintf("instanceType %q does not exist", explicitIT),
				}
				return res, nil
			}
			return res, fmt.Errorf("get InstanceType %s: %w", explicitIT, gErr)
		}
		if res.poolSpec != nil && len(res.poolSpec.InstanceTypes) > 0 && !slices.Contains(res.poolSpec.InstanceTypes, it.Name) {
			res.failed = &statusProblem{
				reason:  "InstanceTypeNotAllowed",
				message: fmt.Sprintf("instanceType %q is not offered by resourcePool %q", it.Name, res.poolName),
			}
			return res, nil
		}
		res.itName = it.Name
		res.itSpec = &it.Spec
	} else {
		var itList workspacev1alpha1.InstanceTypeList
		if lErr := r.List(ctx, &itList); lErr != nil {
			if !meta.IsNoMatchError(lErr) && !runtime.IsNotRegisteredError(lErr) {
				return res, fmt.Errorf("list InstanceTypes: %w", lErr)
			}
		} else if len(itList.Items) > 0 {
			picked, ok := devboxpack.SelectDefaultInstanceType(itList.Items, res.poolSpec)
			if !ok {
				res.pending = &statusProblem{
					reason:  "DefaultInstanceTypeNotFound",
					message: fmt.Sprintf("no compatible InstanceType available in resourcePool %q", res.poolName),
				}
				return res, nil
			}
			res.itName = picked.Name
			res.itSpec = &picked.Spec
		}
	}

	if res.poolName == "" && effectiveQueue == "" {
		var poolList workspacev1alpha1.ResourcePoolList
		if lErr := r.List(ctx, &poolList); lErr != nil {
			if !meta.IsNoMatchError(lErr) && !runtime.IsNotRegisteredError(lErr) {
				return res, fmt.Errorf("list ResourcePools: %w", lErr)
			}
		} else if len(poolList.Items) > 0 {
			pickedPool, selErr := devboxpack.SelectCompatiblePool(ws, poolList.Items, res.itName, db.Status.ResourcePool)
			if selErr != nil {
				res.pending = &statusProblem{reason: "NoCompatibleResourcePool", message: selErr.Error()}
			} else if pickedPool != nil {
				res.poolName = pickedPool.Name
				res.poolSpec = kubeutil.EffectivePoolSpec(pickedPool)
			}
		}
	}

	return res, nil
}

func (r *DevBoxReconciler) resolveVolumes(ctx context.Context, db *devboxv1alpha1.DevBox, wsName string) ([]devboxpack.ResolvedVolume, string, error) {
	out := make([]devboxpack.ResolvedVolume, 0, len(db.Spec.Volumes))
	for i, v := range db.Spec.Volumes {
		effKind := strings.TrimSpace(v.Kind)
		var (
			sv *storagev1alpha1.SharedVolume
			pd *storagev1alpha1.PublicData
		)
		if effKind == "" {
			detectedKind, detSV, detPD, pendingMsg, err := r.autoDetectVolume(ctx, db.Namespace, wsName, v.Name)
			if err != nil {
				return nil, "", err
			}
			if pendingMsg != "" {
				return nil, pendingMsg, nil
			}
			effKind = detectedKind
			sv = detSV
			pd = detPD
		} else {
			switch effKind {
			case "sharedVolume":
				resolvedSV, err := kubeutil.ResolveSharedVolume(ctx, r.Client, v.Name, wsName)
				if err != nil {
					if strings.Contains(err.Error(), "not found") {
						return nil, err.Error(), nil
					}
					return nil, "", err
				}
				sv = resolvedSV
			case "publicData":
				var fetchedPD storagev1alpha1.PublicData
				if err := r.Get(ctx, client.ObjectKey{Name: v.Name}, &fetchedPD); err != nil {
					if apierrors.IsNotFound(err) {
						return nil, fmt.Sprintf("publicData %q not found", v.Name), nil
					}
					return nil, "", fmt.Errorf("get publicData %q: %w", v.Name, err)
				}
				pd = &fetchedPD
			}
		}

		rv, err := devboxpack.ResolveVolumeMount(i, v, effKind, wsName, sv, pd)
		if err != nil {
			return nil, "", err
		}
		out = append(out, rv)
	}
	if err := devboxpack.ValidateResolvedVolumes(out); err != nil {
		return nil, "", err
	}
	return out, "", nil
}

func (r *DevBoxReconciler) autoDetectVolume(ctx context.Context, ns, wsName, name string) (
	kind string,
	sv *storagev1alpha1.SharedVolume,
	pd *storagev1alpha1.PublicData,
	pendingMsg string,
	err error,
) {
	var disk storagev1alpha1.CloudDisk
	if gErr := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &disk); gErr == nil {
		return "cloudDisk", nil, nil, "", nil
	} else if !apierrors.IsNotFound(gErr) && !meta.IsNoMatchError(gErr) && !runtime.IsNotRegisteredError(gErr) {
		return "", nil, nil, "", fmt.Errorf("get cloudDisk %q: %w", name, gErr)
	}

	var pvc corev1.PersistentVolumeClaim
	if gErr := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &pvc); gErr == nil {
		return "pvc", nil, nil, "", nil
	} else if !apierrors.IsNotFound(gErr) {
		return "", nil, nil, "", fmt.Errorf("get PVC %q: %w", name, gErr)
	}

	var fetchedSV storagev1alpha1.SharedVolume
	if gErr := r.Get(ctx, client.ObjectKey{Name: name}, &fetchedSV); gErr == nil {
		if len(fetchedSV.Spec.AllowedWorkspaces) > 0 && !slices.Contains(fetchedSV.Spec.AllowedWorkspaces, wsName) {
			return "", nil, nil, "", fmt.Errorf("workspace %q is not allowed to mount sharedVolume %q", wsName, name)
		}
		return "sharedVolume", &fetchedSV, nil, "", nil
	} else if !apierrors.IsNotFound(gErr) && !meta.IsNoMatchError(gErr) && !runtime.IsNotRegisteredError(gErr) {
		return "", nil, nil, "", fmt.Errorf("get sharedVolume %q: %w", name, gErr)
	}

	var fetchedPD storagev1alpha1.PublicData
	if gErr := r.Get(ctx, client.ObjectKey{Name: name}, &fetchedPD); gErr == nil {
		return "publicData", nil, &fetchedPD, "", nil
	} else if !apierrors.IsNotFound(gErr) && !meta.IsNoMatchError(gErr) && !runtime.IsNotRegisteredError(gErr) {
		return "", nil, nil, "", fmt.Errorf("get publicData %q: %w", name, gErr)
	}

	return "", nil, nil, fmt.Sprintf("volume %q not found as CloudDisk, PVC, SharedVolume, or PublicData", name), nil
}

func (r *DevBoxReconciler) failSpec(ctx context.Context, db, base *devboxv1alpha1.DevBox, condType, reason, message string) (ctrl.Result, error) {
	db.Status.Phase = wellknown.PhaseFailed
	kubeutil.SetCondition(&db.Status.Conditions, &metav1.Condition{
		Type:               condType,
		Status:             metav1.ConditionFalse,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: db.Generation,
	})
	if err := r.writeStatus(ctx, db, base); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

func (r *DevBoxReconciler) pendingSpec(ctx context.Context, db, base *devboxv1alpha1.DevBox, condType, reason, message string) (ctrl.Result, error) {
	db.Status.Phase = wellknown.PhasePending
	kubeutil.SetCondition(&db.Status.Conditions, &metav1.Condition{
		Type:               condType,
		Status:             metav1.ConditionFalse,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: db.Generation,
	})
	if err := r.writeStatus(ctx, db, base); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: RequeuePending}, nil
}

func (r *DevBoxReconciler) ensureSystemDiskPVC(ctx context.Context, db *devboxv1alpha1.DevBox, in *devboxpack.BuildInput) (*corev1.PersistentVolumeClaim, error) {
	desired := devboxpack.SystemDiskPVC(db, in)
	var cur corev1.PersistentVolumeClaim
	err := r.Get(ctx, client.ObjectKeyFromObject(desired), &cur)
	if apierrors.IsNotFound(err) {
		if cErr := r.Create(ctx, desired); cErr != nil {
			if !apierrors.IsAlreadyExists(cErr) {
				return nil, fmt.Errorf("create system disk PVC %s: %w", desired.Name, cErr)
			}
			if gErr := r.Get(ctx, client.ObjectKeyFromObject(desired), &cur); gErr != nil {
				return nil, fmt.Errorf("get existing system disk PVC %s: %w", desired.Name, gErr)
			}
			return &cur, nil
		}
		return desired, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get system disk PVC %s: %w", desired.Name, err)
	}

	if wantedSC := strings.TrimSpace(db.Spec.StorageClassName); wantedSC != "" &&
		cur.Spec.StorageClassName != nil && *cur.Spec.StorageClassName != wantedSC {
		return nil, fmt.Errorf("system disk PVC %s has storageClassName %q, cannot switch in place to %q",
			cur.Name, *cur.Spec.StorageClassName, wantedSC)
	}

	wantedQty := desired.Spec.Resources.Requests[corev1.ResourceStorage]
	curQty := cur.Spec.Resources.Requests[corev1.ResourceStorage]
	if wantedQty.Cmp(curQty) > 0 {
		if cur.Spec.Resources.Requests == nil {
			cur.Spec.Resources.Requests = corev1.ResourceList{}
		}
		cur.Spec.Resources.Requests[corev1.ResourceStorage] = wantedQty
		if uErr := r.Update(ctx, &cur); uErr != nil {
			return nil, fmt.Errorf("expand system disk PVC %s: %w", cur.Name, uErr)
		}
	}
	return &cur, nil
}

func (r *DevBoxReconciler) ensureSSHHostKeySecret(ctx context.Context, db *devboxv1alpha1.DevBox, in *devboxpack.BuildInput) error {
	if !devboxpack.SSHEnabled(db) {
		kubeutil.SetCondition(&db.Status.Conditions, &metav1.Condition{
			Type:               condSSHConfig,
			Status:             metav1.ConditionTrue,
			Reason:             "Disabled",
			Message:            "built-in SSH is disabled",
			ObservedGeneration: db.Generation,
		})
		return nil
	}

	var refData []byte
	var authSecret corev1.Secret
	err := r.Get(ctx, client.ObjectKey{Namespace: db.Namespace, Name: wellknown.DevBoxAuthorizedKeysSecret}, &authSecret)
	if err == nil {
		refData = authSecret.Data[devboxpack.SSHAuthorizedKeysDataKey]
	} else if !apierrors.IsNotFound(err) {
		return fmt.Errorf("get authorized_keys Secret %s: %w", wellknown.DevBoxAuthorizedKeysSecret, err)
	}

	authBytes, err := devboxpack.AuthorizedKeysData(refData, db.Spec.SSHPublicKeys)
	if err != nil {
		return err
	}

	secretName := devboxpack.SSHHostKeySecretName(db)
	var cur corev1.Secret
	err = r.Get(ctx, client.ObjectKey{Namespace: db.Namespace, Name: secretName}, &cur)
	switch {
	case apierrors.IsNotFound(err):
		priv, pub, gErr := sshhost.GenerateHostKey("kubeport:" + db.Name)
		if gErr != nil {
			return fmt.Errorf("generate SSH host key: %w", gErr)
		}
		sec := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:            secretName,
				Namespace:       db.Namespace,
				Labels:          devboxpack.PodLabels(db, in),
				OwnerReferences: []metav1.OwnerReference{kubeutil.OwnerRef(db)},
			},
			Type: corev1.SecretTypeOpaque,
			Data: map[string][]byte{
				devboxpack.SSHHostKeyDataKey:        priv,
				devboxpack.SSHHostKeyPubDataKey:     pub,
				devboxpack.SSHAuthorizedKeysDataKey: authBytes,
			},
		}
		if cErr := r.Create(ctx, sec); cErr != nil && !apierrors.IsAlreadyExists(cErr) {
			return fmt.Errorf("create SSH host key Secret %s: %w", secretName, cErr)
		}
	case err != nil:
		return fmt.Errorf("get SSH host key Secret %s: %w", secretName, err)
	default:
		if len(cur.Data[devboxpack.SSHHostKeyDataKey]) == 0 {
			return fmt.Errorf("secret %s has no %s; delete it to regenerate the host key",
				secretName, devboxpack.SSHHostKeyDataKey)
		}
		if !bytes.Equal(cur.Data[devboxpack.SSHAuthorizedKeysDataKey], authBytes) {
			if cur.Data == nil {
				cur.Data = map[string][]byte{}
			}
			cur.Data[devboxpack.SSHAuthorizedKeysDataKey] = authBytes
			if uErr := r.Update(ctx, &cur); uErr != nil {
				return fmt.Errorf("update authorized_keys in Secret %s: %w", secretName, uErr)
			}
		}
	}

	msg := fmt.Sprintf("host key Secret %s synchronized", secretName)
	if len(authBytes) == 0 {
		msg = fmt.Sprintf("host key Secret %s synchronized (no authorized keys yet)", secretName)
	}
	kubeutil.SetCondition(&db.Status.Conditions, &metav1.Condition{
		Type:               condSSHConfig,
		Status:             metav1.ConditionTrue,
		Reason:             "Synced",
		Message:            msg,
		ObservedGeneration: db.Generation,
	})
	return nil
}

func (r *DevBoxReconciler) reconcileWorkspaceSuspended(ctx context.Context, db, base *devboxv1alpha1.DevBox) (ctrl.Result, error) {
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: db.Name, Namespace: db.Namespace}}
	if err := kubeutil.DeleteIfExists(ctx, r.Client, pod); err != nil {
		return ctrl.Result{}, fmt.Errorf("delete workspace-suspended pod: %w", err)
	}
	db.Status.Phase = wellknown.PhasePaused
	db.Status.PodName = ""
	db.Status.NodeName = ""
	db.Status.SSHHost = ""
	kubeutil.SetCondition(&db.Status.Conditions, &metav1.Condition{
		Type:               condPaused,
		Status:             metav1.ConditionTrue,
		Reason:             "WorkspaceSuspended",
		Message:            "workspace is suspended; pod removed and system disk retained",
		ObservedGeneration: db.Generation,
	})
	kubeutil.SetCondition(&db.Status.Conditions, &metav1.Condition{
		Type:               condPod,
		Status:             metav1.ConditionFalse,
		Reason:             "WorkspaceSuspended",
		Message:            "pod removed while workspace is suspended",
		ObservedGeneration: db.Generation,
	})
	if err := r.writeStatus(ctx, db, base); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

func (r *DevBoxReconciler) reconcileSuspended(ctx context.Context, db, base *devboxv1alpha1.DevBox, now time.Time) (ctrl.Result, error) {
	if !devboxpack.IsSuspended(db) {
		if expired, _ := devboxpack.IdleDeadline(db, now); expired {
			patchRaw := []byte(`{"spec":{"suspend":true},"metadata":{"annotations":{"` + wellknown.AnnotationSuspendReason + `":"IdleTimeout"}}}`)
			if err := r.Patch(ctx, db, client.RawPatch(types.MergePatchType, patchRaw)); err != nil {
				return ctrl.Result{}, fmt.Errorf("persist idle suspend: %w", err)
			}
			base = db.DeepCopy()
		}
	}

	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: db.Name, Namespace: db.Namespace}}
	if err := kubeutil.DeleteIfExists(ctx, r.Client, pod); err != nil {
		return ctrl.Result{}, fmt.Errorf("delete suspended pod: %w", err)
	}

	db.Status.Phase = wellknown.PhasePaused
	db.Status.PodName = ""
	db.Status.NodeName = ""
	db.Status.SSHHost = ""
	kubeutil.SetCondition(&db.Status.Conditions, &metav1.Condition{
		Type:               condPaused,
		Status:             metav1.ConditionTrue,
		Reason:             "Suspended",
		Message:            "devbox is suspended; system disk PVC retained",
		ObservedGeneration: db.Generation,
	})
	kubeutil.SetCondition(&db.Status.Conditions, &metav1.Condition{
		Type:               condPod,
		Status:             metav1.ConditionFalse,
		Reason:             "Suspended",
		Message:            "pod removed while suspended",
		ObservedGeneration: db.Generation,
	})
	if err := r.writeStatus(ctx, db, base); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

func (r *DevBoxReconciler) ensureService(ctx context.Context, db *devboxv1alpha1.DevBox, in *devboxpack.BuildInput) error {
	desired := devboxpack.Service(db, in)
	var cur corev1.Service
	err := r.Get(ctx, client.ObjectKeyFromObject(desired), &cur)
	if apierrors.IsNotFound(err) {
		if cErr := r.Create(ctx, desired); cErr != nil && !apierrors.IsAlreadyExists(cErr) {
			return fmt.Errorf("create service %s: %w", desired.Name, cErr)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("get service %s: %w", desired.Name, err)
	}
	if !maps.Equal(cur.Spec.Selector, desired.Spec.Selector) || !slices.Equal(cur.Spec.Ports, desired.Spec.Ports) || !maps.Equal(cur.Labels, desired.Labels) {
		cur.Labels = desired.Labels
		cur.Spec.Selector = desired.Spec.Selector
		cur.Spec.Ports = desired.Spec.Ports
		if uErr := r.Update(ctx, &cur); uErr != nil {
			return fmt.Errorf("update service %s: %w", desired.Name, uErr)
		}
	}
	return nil
}

func (r *DevBoxReconciler) reconcilePod(ctx context.Context, db *devboxv1alpha1.DevBox, in *devboxpack.BuildInput, pvc *corev1.PersistentVolumeClaim, now time.Time) (ctrl.Result, error) {
	desired, err := devboxpack.Pod(db, in)
	if err != nil {
		return ctrl.Result{}, err
	}
	wantHash := devboxpack.PodSpecHash(desired)
	kubeutil.ApplyAnnotation(desired, wellknown.AnnotationPodSpecHash, wantHash)

	var cur corev1.Pod
	err = r.Get(ctx, client.ObjectKeyFromObject(desired), &cur)
	switch {
	case apierrors.IsNotFound(err):
		if wait, waitNode, aErr := r.systemDiskAttachedElsewhere(ctx, pvc); aErr == nil && wait {
			kubeutil.SetCondition(&db.Status.Conditions, &metav1.Condition{
				Type:               condPod,
				Status:             metav1.ConditionFalse,
				Reason:             "WaitingForVolumeDetach",
				Message:            fmt.Sprintf("waiting for RWO VolumeAttachment on node %s to detach", waitNode),
				ObservedGeneration: db.Generation,
			})
			db.Status.Phase = wellknown.PhaseStarting
			return ctrl.Result{RequeueAfter: 3 * time.Second}, nil
		}
		if cErr := r.Create(ctx, desired); cErr != nil && !apierrors.IsAlreadyExists(cErr) {
			return ctrl.Result{}, fmt.Errorf("create pod %s: %w", desired.Name, cErr)
		}
		if in != nil && in.Rebase {
			patchRaw := []byte(`{"metadata":{"annotations":{"` + devboxpack.AnnotationRebase + `":null}}}`)
			if uErr := r.Patch(ctx, &devboxv1alpha1.DevBox{
				ObjectMeta: metav1.ObjectMeta{Name: db.Name, Namespace: db.Namespace},
			}, client.RawPatch(types.MergePatchType, patchRaw)); uErr != nil && !apierrors.IsConflict(uErr) {
				return ctrl.Result{}, uErr
			}
		}
		db.Status.Phase = wellknown.PhaseStarting
		db.Status.PodName = desired.Name
		db.Status.PodSpecHash = wantHash
		kubeutil.SetCondition(&db.Status.Conditions, &metav1.Condition{
			Type:               condPod,
			Status:             metav1.ConditionFalse,
			Reason:             "Creating",
			Message:            "creating devbox pod",
			ObservedGeneration: db.Generation,
		})
		return ctrl.Result{RequeueAfter: 2 * time.Second}, nil

	case err != nil:
		return ctrl.Result{}, fmt.Errorf("get pod %s: %w", desired.Name, err)
	}

	if !cur.DeletionTimestamp.IsZero() {
		db.Status.Phase = wellknown.PhaseStarting
		db.Status.PodName = cur.Name
		kubeutil.SetCondition(&db.Status.Conditions, &metav1.Condition{
			Type:               condPod,
			Status:             metav1.ConditionFalse,
			Reason:             "Terminating",
			Message:            "waiting for previous pod termination",
			ObservedGeneration: db.Generation,
		})
		return ctrl.Result{RequeueAfter: 2 * time.Second}, nil
	}

	curHash := cur.Annotations[wellknown.AnnotationPodSpecHash]
	if curHash != wantHash || kubeutil.PodTerminated(&cur) {
		if dErr := kubeutil.DeleteIfExists(ctx, r.Client, &cur); dErr != nil {
			return ctrl.Result{}, fmt.Errorf("recreate drifted/terminated pod %s: %w", cur.Name, dErr)
		}
		db.Status.Phase = wellknown.PhaseStarting
		kubeutil.SetCondition(&db.Status.Conditions, &metav1.Condition{
			Type:               condPod,
			Status:             metav1.ConditionFalse,
			Reason:             "Recreating",
			Message:            "recreating devbox pod after spec change or exit",
			ObservedGeneration: db.Generation,
		})
		return ctrl.Result{RequeueAfter: 2 * time.Second}, nil
	}

	db.Status.PodName = cur.Name
	db.Status.PodSpecHash = wantHash
	db.Status.NodeName = cur.Spec.NodeName
	if digest := extractContainerDigest(&cur); digest != "" {
		db.Status.ActiveImageDigest = digest
	}
	if devboxpack.SSHEnabled(db) {
		db.Status.SSHPort = devboxpack.SSHPort(db)
		db.Status.SSHHost = fmt.Sprintf("%s.%s.svc.cluster.local", db.Name, db.Namespace)
	} else {
		db.Status.SSHPort = 0
		db.Status.SSHHost = ""
	}

	if kubeutil.PodReady(&cur) {
		db.Status.Phase = wellknown.PhaseRunning
		if db.Status.LastActiveAt == nil {
			db.Status.LastActiveAt = kubeutil.PtrTo(metav1.NewTime(now))
		}
		if raw := strings.TrimSpace(db.Annotations[wellknown.AnnotationLastActiveAt]); raw != "" {
			if parsed, pErr := time.Parse(time.RFC3339, raw); pErr == nil && parsed.After(db.Status.LastActiveAt.Time) {
				db.Status.LastActiveAt = kubeutil.PtrTo(metav1.NewTime(parsed))
			}
		}
		kubeutil.SetCondition(&db.Status.Conditions, &metav1.Condition{
			Type:               condPod,
			Status:             metav1.ConditionTrue,
			Reason:             "Ready",
			Message:            "devbox pod is running and ready",
			ObservedGeneration: db.Generation,
		})
		if db.Spec.IdleShutdownMinutes > 0 {
			_, deadline := devboxpack.IdleDeadline(db, now)
			wait := max(min(time.Until(deadline), RequeueWhileRunning), time.Second)
			return ctrl.Result{RequeueAfter: wait}, nil
		}
		return ctrl.Result{}, nil
	}

	if cur.Status.Phase == corev1.PodFailed {
		db.Status.Phase = wellknown.PhaseFailed
		kubeutil.SetCondition(&db.Status.Conditions, &metav1.Condition{
			Type:               condPod,
			Status:             metav1.ConditionFalse,
			Reason:             "Failed",
			Message:            cur.Status.Message,
			ObservedGeneration: db.Generation,
		})
		return ctrl.Result{}, nil
	}

	db.Status.Phase = wellknown.PhaseStarting
	kubeutil.SetCondition(&db.Status.Conditions, &metav1.Condition{
		Type:               condPod,
		Status:             metav1.ConditionFalse,
		Reason:             "Starting",
		Message:            fmt.Sprintf("pod %s is %s", cur.Name, cur.Status.Phase),
		ObservedGeneration: db.Generation,
	})
	return ctrl.Result{}, nil
}

func (r *DevBoxReconciler) systemDiskAttachedElsewhere(ctx context.Context, pvc *corev1.PersistentVolumeClaim) (attached bool, nodeName string, err error) {
	if pvc == nil || pvc.Spec.VolumeName == "" {
		return false, "", nil
	}
	var vas storagev1.VolumeAttachmentList
	if err := r.List(ctx, &vas); err != nil {
		return false, "", err
	}
	for i := range vas.Items {
		va := &vas.Items[i]
		if !va.Status.Attached || va.Spec.Source.PersistentVolumeName == nil {
			continue
		}
		if *va.Spec.Source.PersistentVolumeName == pvc.Spec.VolumeName {
			return true, va.Spec.NodeName, nil
		}
	}
	return false, "", nil
}

func extractContainerDigest(pod *corev1.Pod) string {
	for i := range pod.Status.ContainerStatuses {
		cs := &pod.Status.ContainerStatuses[i]
		if cs.Name != "main" {
			continue
		}
		if idx := strings.LastIndex(cs.ImageID, "sha256:"); idx >= 0 {
			return strings.TrimSpace(cs.ImageID[idx:])
		}
	}
	return ""
}

func (r *DevBoxReconciler) writeStatus(ctx context.Context, db, base *devboxv1alpha1.DevBox) error {
	db.Status.ObservedGeneration = db.Generation
	if err := kubeutil.StatusPatch(ctx, r.Client, db, base); err != nil {
		if !apierrors.IsNotFound(err) {
			return errors.Join(fmt.Errorf("patch DevBox status: %w", err))
		}
	}
	return nil
}
