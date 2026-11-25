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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	devboxv1alpha1 "github.com/scclabs/kubeport/apis/devbox/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/modules/devbox/pkg/devboxpack"
	"github.com/scclabs/kubeport/modules/devbox/pkg/sshhost"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// DevBoxReconciler turns a standalone DevBox into a persistent OverlayFS
// development pod with an optional built-in SSH server and ClusterIP Service.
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

// RequeueWhileRunning re-checks a running box periodically so idle shutdown
// triggers promptly without external events.
const RequeueWhileRunning = 5 * time.Minute

// SetupWithManager registers the standalone DevBox controller.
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
		Watches(&corev1.Secret{}, handler.EnqueueRequestsFromMapFunc(r.devBoxesForSecret)).
		Named("devbox").
		Complete(r)
}

func (r *DevBoxReconciler) devBoxesForSecret(ctx context.Context, obj client.Object) []reconcile.Request {
	var list devboxv1alpha1.DevBoxList
	if err := r.List(ctx, &list, client.InNamespace(obj.GetNamespace())); err != nil {
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		db := &list.Items[i]
		if db.Spec.SSH != nil && db.Spec.SSH.AuthorizedKeysSecretRef == obj.GetName() {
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
			if err := r.Update(ctx, &db); err != nil {
				return ctrl.Result{}, err
			}
		}
		return ctrl.Result{}, nil
	}

	if kubeutil.AddFinalizer(&db, wellknown.FinalizerDevbox) {
		if err := r.Update(ctx, &db); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}

	// Validate image, volumes, and resources before materializing cluster state.
	if err := kubeutil.RequireName("DevBox", "image", db.Spec.Image); err != nil {
		return r.failSpec(ctx, &db, base, condPod, "InvalidImage", err.Error())
	}
	vols, err := devboxpack.ValidateVolumes(&db)
	if err != nil {
		return r.failSpec(ctx, &db, base, condVolumes, "InvalidVolumes", err.Error())
	}
	if _, _, _, err := devboxpack.ComputeResources(&db.Spec.Resources); err != nil {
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
		Message:            fmt.Sprintf("validated %d PVC mount(s); %s", len(vols), wsMsg),
		ObservedGeneration: db.Generation,
	})

	pvc, err := r.ensureSystemDiskPVC(ctx, &db)
	if err != nil {
		return r.failSpec(ctx, &db, base, condDisk, "DiskError", err.Error())
	}
	db.Status.RootDiskPVC = pvc.Name
	db.Status.SystemDiskUsedGiB = devboxpack.SystemDiskGiB(&db)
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

	if err := r.ensureSSHHostKeySecret(ctx, &db); err != nil {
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

	if err := r.ensureService(ctx, &db); err != nil {
		return ctrl.Result{}, err
	}

	res, err := r.reconcilePod(ctx, &db, base, pvc, now)
	if err != nil {
		return ctrl.Result{}, err
	}
	if err := r.writeStatus(ctx, &db, base); err != nil {
		return ctrl.Result{}, err
	}
	return res, nil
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

func (r *DevBoxReconciler) ensureSystemDiskPVC(ctx context.Context, db *devboxv1alpha1.DevBox) (*corev1.PersistentVolumeClaim, error) {
	desired := devboxpack.SystemDiskPVC(db)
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

	if wantedSC := strings.TrimSpace(db.Spec.RootDisk.StorageClassName); wantedSC != "" &&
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

func (r *DevBoxReconciler) ensureSSHHostKeySecret(ctx context.Context, db *devboxv1alpha1.DevBox) error {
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
	refMissing := false
	refName := ""
	if db.Spec.SSH != nil {
		refName = strings.TrimSpace(db.Spec.SSH.AuthorizedKeysSecretRef)
	}
	if refName != "" {
		var authSecret corev1.Secret
		err := r.Get(ctx, client.ObjectKey{Namespace: db.Namespace, Name: refName}, &authSecret)
		if err != nil {
			if !apierrors.IsNotFound(err) {
				return fmt.Errorf("get authorized_keys Secret %s: %w", refName, err)
			}
			refMissing = true
		} else {
			refData = authSecret.Data[devboxpack.SSHAuthorizedKeysDataKey]
		}
	}

	var inline []string
	if db.Spec.SSH != nil {
		inline = db.Spec.SSH.AuthorizedKeys
	}
	authBytes, err := devboxpack.AuthorizedKeysData(refData, inline)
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
				Labels:          devboxpack.PodLabels(db),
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

	if refMissing {
		kubeutil.SetCondition(&db.Status.Conditions, &metav1.Condition{
			Type:               condSSHConfig,
			Status:             metav1.ConditionFalse,
			Reason:             "AuthorizedKeysSecretNotFound",
			Message:            fmt.Sprintf("referenced Secret %s/%s does not exist yet", db.Namespace, refName),
			ObservedGeneration: db.Generation,
		})
		return nil
	}

	kubeutil.SetCondition(&db.Status.Conditions, &metav1.Condition{
		Type:               condSSHConfig,
		Status:             metav1.ConditionTrue,
		Reason:             "Synced",
		Message:            fmt.Sprintf("host key Secret %s synchronized", secretName),
		ObservedGeneration: db.Generation,
	})
	return nil
}

func (r *DevBoxReconciler) reconcileSuspended(ctx context.Context, db, base *devboxv1alpha1.DevBox, now time.Time) (ctrl.Result, error) {
	if !devboxpack.IsSuspended(db) {
		if expired, _ := devboxpack.IdleDeadline(db, now); expired {
			db.Spec.Suspend = kubeutil.PtrTo(true)
			kubeutil.ApplyAnnotation(db, wellknown.AnnotationSuspendReason, "IdleTimeout")
			if err := r.Update(ctx, db); err != nil {
				return ctrl.Result{}, fmt.Errorf("persist idle suspend: %w", err)
			}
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

func (r *DevBoxReconciler) ensureService(ctx context.Context, db *devboxv1alpha1.DevBox) error {
	desired := devboxpack.Service(db)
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

func (r *DevBoxReconciler) reconcilePod(ctx context.Context, db, _ *devboxv1alpha1.DevBox, pvc *corev1.PersistentVolumeClaim, now time.Time) (ctrl.Result, error) {
	rebase := strings.EqualFold(db.Annotations[devboxpack.AnnotationRebase], "true")
	desired, err := devboxpack.Pod(db, rebase)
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
		if rebase {
			if kubeutil.RemoveAnnotation(db, devboxpack.AnnotationRebase) {
				if uErr := r.Update(ctx, db); uErr != nil && !apierrors.IsConflict(uErr) {
					return ctrl.Result{}, uErr
				}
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
	db.Status.ActiveImage = db.Spec.Image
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
