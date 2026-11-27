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
	"sort"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	imagev1alpha1 "github.com/scclabs/kubeport/apis/image/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/modules/image/pkg/imagebuild"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// Conditions the image module owns.
const (
	condValid      = "Valid"
	condReachable  = "RegistryReachable"
	condProject    = "ProjectReady"
	condCredential = "CredentialReady"
	condBuild      = "BuildSucceeded"
)

// phaseBuilding is the in-progress status reported by ImageBuild.
const phaseBuilding = "Building"

// ImageRegistryReconciler verifies registry connectivity.
//
// Reachability is a real API call, not a dial: a Harbor that answers TLS but
// rejects the service account looks healthy on a socket test and fails every
// push, so the check exercises the same endpoint the image module uses.
type ImageRegistryReconciler struct {
	client.Client
	// Prober is overridable in tests; nil uses the real Harbor client.
	Prober RegistryProber
}

// RegistryProber answers "can this registry serve this platform".
type RegistryProber interface {
	Probe(ctx context.Context, spec imagev1alpha1.ImageRegistrySpec, admin *corev1.Secret) error
}

// requeueRegistry is the connectivity re-check interval.
const requeueRegistry = 5 * time.Minute

// SetupWithManager registers the registry controller.
func (r *ImageRegistryReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&imagev1alpha1.ImageRegistry{}).
		Named("imageregistry").
		Complete(r)
}

// Reconcile probes the registry and records the result.
func (r *ImageRegistryReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var reg imagev1alpha1.ImageRegistry
	if err := r.Get(ctx, req.NamespacedName, &reg); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := reg.DeepCopy()

	if reg.Spec.Host == "" {
		reg.Status.Phase = wellknown.PhaseInvalid
		kubeutil.SetCondition(&reg.Status.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionFalse, Reason: "InvalidSpec",
			Message: "spec.host is required", ObservedGeneration: reg.Generation,
		})
		return ctrl.Result{}, r.writeStatus(ctx, &reg, base)
	}

	var admin *corev1.Secret
	if reg.Spec.AdminSecretRef != "" {
		var sec corev1.Secret
		err := r.Get(ctx, client.ObjectKey{Namespace: wellknown.SystemNamespace, Name: reg.Spec.AdminSecretRef}, &sec)
		if apierrors.IsNotFound(err) {
			kubeutil.SetCondition(&reg.Status.Conditions, &metav1.Condition{
				Type: condCredential, Status: metav1.ConditionFalse, Reason: "SecretNotFound",
				Message:            "admin secret " + reg.Spec.AdminSecretRef + " is missing from " + wellknown.SystemNamespace,
				ObservedGeneration: reg.Generation,
			})
			reg.Status.Phase = wellknown.PhasePending
			return ctrl.Result{RequeueAfter: requeueRegistry}, r.writeStatus(ctx, &reg, base)
		}
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("get admin secret: %w", err)
		}
		admin = &sec
	}

	probeErr := error(nil)
	if r.Prober != nil {
		probeErr = r.Prober.Probe(ctx, reg.Spec, admin)
	}
	if probeErr != nil {
		reg.Status.Phase = wellknown.PhaseFailed
		kubeutil.SetCondition(&reg.Status.Conditions, &metav1.Condition{
			Type: condReachable, Status: metav1.ConditionFalse, Reason: "ProbeFailed",
			Message: probeErr.Error(), ObservedGeneration: reg.Generation,
		})
		return ctrl.Result{RequeueAfter: requeueRegistry}, r.writeStatus(ctx, &reg, base)
	}
	kubeutil.SetCondition(&reg.Status.Conditions, &metav1.Condition{
		Type: condReachable, Status: metav1.ConditionTrue, Reason: "ProbeSucceeded",
		Message: "registry " + reg.Spec.Host + " answered", ObservedGeneration: reg.Generation,
	})
	reg.Status.Phase = wellknown.PhaseRunning
	return ctrl.Result{RequeueAfter: requeueRegistry}, r.writeStatus(ctx, &reg, base)
}

func (r *ImageRegistryReconciler) writeStatus(ctx context.Context, reg, base *imagev1alpha1.ImageRegistry) error {
	reg.Status.ObservedGeneration = reg.Generation
	if err := r.Status().Patch(ctx, reg, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch imageregistry status: %w", err)
	}
	return nil
}

// ImageRepositoryReconciler provisions one Harbor project per tenant.
//
// A tenant's images live in their own project with their own quota and their
// own robot account. Sharing one project would make every tenant's storage
// usage everyone's problem and let one tenant's push quota starve another.
type ImageRepositoryReconciler struct {
	client.Client
	// Harbor is overridable in tests; nil means "construct from the
	// ImageRegistry spec on each reconcile".
	Harbor HarborProvisioner
}

// HarborProvisioner is the subset of the Harbor API the repository controller
// needs; keeping it an interface means the reconciler is testable without a
// live registry.
type HarborProvisioner interface {
	EnsureProject(ctx context.Context, spec imagev1alpha1.ImageRegistrySpec, admin *corev1.Secret, project string) (int, error)
	SetQuota(ctx context.Context, spec imagev1alpha1.ImageRegistrySpec, admin *corev1.Secret, project string, limitBytes int64) error
	Robot(ctx context.Context, spec imagev1alpha1.ImageRegistrySpec, admin *corev1.Secret, project, name string) (username, password string, err error)
	UsageGiB(ctx context.Context, spec imagev1alpha1.ImageRegistrySpec, admin *corev1.Secret, project string) (float64, error)
}

// SetupWithManager registers the repository controller.
func (r *ImageRepositoryReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&imagev1alpha1.ImageRepository{}).
		Named("imagerepository").
		Complete(r)
}

// Reconcile materializes the project, quota, robot and pull secret.
func (r *ImageRepositoryReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var repo imagev1alpha1.ImageRepository
	if err := r.Get(ctx, req.NamespacedName, &repo); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !repo.DeletionTimestamp.IsZero() {
		// The Harbor project outlives the object on purpose: deleting a tenant
		// must not delete the images their workloads still reference.
		return ctrl.Result{}, nil
	}
	base := repo.DeepCopy()

	if repo.Spec.Workspace != "" && wellknown.WorkspaceNamespace(repo.Spec.Workspace) != repo.Namespace {
		repo.Status.Phase = wellknown.PhaseInvalid
		kubeutil.SetCondition(&repo.Status.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionFalse, Reason: "InvalidSpec",
			Message:            fmt.Sprintf("spec.workspace %q does not match namespace %q", repo.Spec.Workspace, repo.Namespace),
			ObservedGeneration: repo.Generation,
		})
		return ctrl.Result{}, r.writeStatus(ctx, &repo, base)
	}

	var reg imagev1alpha1.ImageRegistry
	regName := repo.Spec.Registry
	if regName == "" {
		regName = r.defaultRegistryName(ctx)
	}
	if err := r.Get(ctx, client.ObjectKey{Name: regName}, &reg); err != nil {
		msg := "registry " + regName + " does not exist"
		if !apierrors.IsNotFound(err) {
			return ctrl.Result{}, fmt.Errorf("get registry: %w", err)
		}
		repo.Status.Phase = wellknown.PhasePending
		kubeutil.SetCondition(&repo.Status.Conditions, &metav1.Condition{
			Type: condReachable, Status: metav1.ConditionFalse, Reason: "RegistryNotFound",
			Message: msg, ObservedGeneration: repo.Generation,
		})
		return ctrl.Result{RequeueAfter: requeueRegistry}, r.writeStatus(ctx, &repo, base)
	}

	ws := repo.Spec.Workspace
	if ws == "" {
		ws = repo.Namespace
	}
	repoProj := repo
	repoProj.Spec.Workspace = ws
	project := imagebuild.ProjectName(&repoProj)
	ns := repo.Namespace
	buildNS := wellknown.BuildNamespace(ws)

	if r.Harbor == nil {
		// No registry client configured: report the intent instead of failing
		// the object. A cluster without Harbor still runs workloads; it just
		// cannot push images.
		repo.Status.Phase = wellknown.PhasePending
		repo.Status.PullSecretName = wellknown.ImagePullSecretName
		repo.Status.RobotAccount = imagebuild.RobotName(ws)
		kubeutil.SetCondition(&repo.Status.Conditions, &metav1.Condition{
			Type: condProject, Status: metav1.ConditionFalse, Reason: "HarborNotConfigured",
			Message:            "project " + project + " will be created when a Harbor client is configured",
			ObservedGeneration: repo.Generation,
		})
		return ctrl.Result{RequeueAfter: requeueRegistry}, r.writeStatus(ctx, &repo, base)
	}

	admin := r.adminSecret(ctx, &reg)
	if _, err := r.Harbor.EnsureProject(ctx, reg.Spec, admin, project); err != nil {
		return r.fail(ctx, &repo, base, condProject, err)
	}
	kubeutil.SetCondition(&repo.Status.Conditions, &metav1.Condition{
		Type: condProject, Status: metav1.ConditionTrue, Reason: "ProjectReady",
		Message: "harbor project " + project, ObservedGeneration: repo.Generation,
	})
	if err := r.Harbor.SetQuota(ctx, reg.Spec, admin, project, imagebuild.QuotaBytes(&repo)); err != nil {
		return r.fail(ctx, &repo, base, condProject, err)
	}

	robot := imagebuild.RobotName(ws)
	username, password, err := r.Harbor.Robot(ctx, reg.Spec, admin, project, robot)
	if err != nil {
		return r.fail(ctx, &repo, base, condCredential, err)
	}
	repo.Status.RobotAccount = username
	repo.Status.PullSecretName = wellknown.ImagePullSecretName
	pullSec := imagebuild.PullSecret(&repoProj, ns, reg.Spec.Host, username, password)
	if password == "" {
		// Harbor only returns the robot secret on initial creation; preserve
		// existing pull secrets rather than clobbering them with an empty token.
		var cur corev1.Secret
		if err := r.Get(ctx, client.ObjectKey{Namespace: pullSec.Namespace, Name: pullSec.Name}, &cur); err != nil {
			if apierrors.IsNotFound(err) {
				repo.Status.Phase = wellknown.PhaseFailed
				kubeutil.SetCondition(&repo.Status.Conditions, &metav1.Condition{
					Type: condCredential, Status: metav1.ConditionFalse, Reason: "SecretMissingForExistingRobot",
					Message:            fmt.Sprintf("pull secret %s/%s is missing while Harbor robot %q already exists; rotate or delete the robot in Harbor to re-mint credentials", pullSec.Namespace, pullSec.Name, username),
					ObservedGeneration: repo.Generation,
				})
				if werr := r.writeStatus(ctx, &repo, base); werr != nil {
					return ctrl.Result{}, werr
				}
				return ctrl.Result{RequeueAfter: requeueRegistry}, nil
			}
			return r.fail(ctx, &repo, base, condCredential, fmt.Errorf("get existing secret %s: %w", pullSec.Name, err))
		}
		pullDockerCfg := cur.Data[corev1.DockerConfigJsonKey]
		if len(pullDockerCfg) > 0 && buildNS != "" && buildNS != ns {
			if _, err := kubeutil.EnsureNamespace(ctx, r.Client, buildNS, ws, nil); err != nil {
				return r.fail(ctx, &repo, base, condCredential, err)
			}
			buildSec := imagebuild.PullSecret(&repoProj, buildNS, reg.Spec.Host, username, "")
			buildSec.StringData = map[string]string{corev1.DockerConfigJsonKey: string(pullDockerCfg)}
			if err := r.ensureSecret(ctx, buildSec); err != nil {
				return r.fail(ctx, &repo, base, condCredential, err)
			}
		}
	} else {
		if err := r.ensureSecret(ctx, pullSec); err != nil {
			return r.fail(ctx, &repo, base, condCredential, err)
		}
		if buildNS != "" && buildNS != ns {
			if _, err := kubeutil.EnsureNamespace(ctx, r.Client, buildNS, ws, nil); err != nil {
				return r.fail(ctx, &repo, base, condCredential, err)
			}
			buildSec := imagebuild.PullSecret(&repoProj, buildNS, reg.Spec.Host, username, password)
			if err := r.ensureSecret(ctx, buildSec); err != nil {
				return r.fail(ctx, &repo, base, condCredential, err)
			}
		}
	}
	kubeutil.SetCondition(&repo.Status.Conditions, &metav1.Condition{
		Type: condCredential, Status: metav1.ConditionTrue, Reason: "SecretReady",
		Message: "pull secret " + wellknown.ImagePullSecretName + " in " + ns, ObservedGeneration: repo.Generation,
	})

	if used, err := r.Harbor.UsageGiB(ctx, reg.Spec, admin, project); err == nil {
		repo.Status.UsedGiB = int32(used)
	}
	repo.Status.Phase = wellknown.PhaseRunning
	return ctrl.Result{RequeueAfter: requeueRegistry}, r.writeStatus(ctx, &repo, base)
}

// defaultRegistryName resolves an explicitly flagged spec.default ImageRegistry
// in deterministic name order before falling back to wellknown.DefaultImageRegistryName.
func (r *ImageRepositoryReconciler) defaultRegistryName(ctx context.Context) string {
	var list imagev1alpha1.ImageRegistryList
	if err := r.List(ctx, &list); err != nil {
		return wellknown.DefaultImageRegistryName
	}
	sort.Slice(list.Items, func(i, j int) bool { return list.Items[i].Name < list.Items[j].Name })
	for i := range list.Items {
		if list.Items[i].Spec.Default {
			return list.Items[i].Name
		}
	}
	return wellknown.DefaultImageRegistryName
}

// adminSecret reads the registry credential, treating absence as anonymous.
func (r *ImageRepositoryReconciler) adminSecret(ctx context.Context, reg *imagev1alpha1.ImageRegistry) *corev1.Secret {
	if reg.Spec.AdminSecretRef == "" {
		return nil
	}
	var sec corev1.Secret
	if err := r.Get(ctx, client.ObjectKey{Namespace: wellknown.SystemNamespace, Name: reg.Spec.AdminSecretRef}, &sec); err != nil {
		return nil
	}
	return &sec
}

// ensureSecret creates or updates a docker config secret.
func (r *ImageRepositoryReconciler) ensureSecret(ctx context.Context, want *corev1.Secret) error {
	var cur corev1.Secret
	err := r.Get(ctx, client.ObjectKey{Namespace: want.Namespace, Name: want.Name}, &cur)
	switch {
	case apierrors.IsNotFound(err):
		if err := r.Create(ctx, want); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create secret %s: %w", want.Name, err)
		}
		return nil
	case err != nil:
		return fmt.Errorf("get secret %s: %w", want.Name, err)
	}
	if cur.Data != nil && string(cur.Data[corev1.DockerConfigJsonKey]) == want.StringData[corev1.DockerConfigJsonKey] {
		return nil
	}
	cur.Data = map[string][]byte{corev1.DockerConfigJsonKey: []byte(want.StringData[corev1.DockerConfigJsonKey])}
	if err := r.Update(ctx, &cur); err != nil {
		return fmt.Errorf("update secret %s: %w", want.Name, err)
	}
	return nil
}

// fail records a condition and returns without retrying immediately; a
// registry outage is not fixed by a tight loop.
func (r *ImageRepositoryReconciler) fail(ctx context.Context, repo, base *imagev1alpha1.ImageRepository, cond string, cause error) (ctrl.Result, error) {
	repo.Status.Phase = wellknown.PhaseFailed
	kubeutil.SetCondition(&repo.Status.Conditions, &metav1.Condition{
		Type: cond, Status: metav1.ConditionFalse, Reason: "ProvisionFailed",
		Message: cause.Error(), ObservedGeneration: repo.Generation,
	})
	if err := r.writeStatus(ctx, repo, base); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: requeueRegistry}, nil
}

func (r *ImageRepositoryReconciler) writeStatus(ctx context.Context, repo, base *imagev1alpha1.ImageRepository) error {
	repo.Status.ObservedGeneration = repo.Generation
	if err := r.Status().Patch(ctx, repo, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch imagerepository status: %w", err)
	}
	return nil
}
