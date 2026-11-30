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

// Package reconciler runs lightweight, optional Lease-elected background
// convergence for gateway-projected companion resources (managed FileServer
// volumeMounts, DevBox SSHRoutes, and InferenceService MaaS projections).
package reconciler

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/leaderelection"
	"k8s.io/client-go/tools/leaderelection/resourcelock"

	"github.com/scclabs/kubeport/apiserver/cache"
	"github.com/scclabs/kubeport/apiserver/ssa"
	"github.com/scclabs/kubeport/pkg/domain/compiler"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

const (
	debounceWindow = 250 * time.Millisecond
	sweepInterval  = 60 * time.Second
	leaseName      = "kp-apiserver-reconciler"
)

// Config configures a Reconciler instance.
type Config struct {
	Cache           *cache.Store
	SSA             *ssa.Executor
	Clientset       kubernetes.Interface
	SystemNamespace string
	LeaderElect     bool
	Log             *slog.Logger
}

// Reconciler converges gateway-projected companion resources idempotently.
type Reconciler struct {
	cache       *cache.Store
	ssa         *ssa.Executor
	cs          kubernetes.Interface
	systemNS    string
	leaderElect bool
	log         *slog.Logger

	mu      sync.Mutex
	pending map[string]struct{}
	wakeCh  chan struct{}
	hooks   []func(ctx context.Context, ns string) error
}

// New creates a Reconciler and hooks it into cfg.Cache namespace change events.
func New(cfg *Config) *Reconciler {
	sysNS := cfg.SystemNamespace
	if sysNS == "" {
		sysNS = wellknown.DefaultSystemNS
	}
	log := cfg.Log
	if log == nil {
		log = slog.Default()
	}
	r := &Reconciler{
		cache:       cfg.Cache,
		ssa:         cfg.SSA,
		cs:          cfg.Clientset,
		systemNS:    sysNS,
		leaderElect: cfg.LeaderElect,
		log:         log,
		pending:     map[string]struct{}{},
		wakeCh:      make(chan struct{}, 1),
	}
	if cfg.Cache != nil {
		cfg.Cache.OnNamespaceChange(r.EnqueueNamespace)
	}
	return r
}

// RegisterHook registers an extra namespace-level projection reconciliation hook.
func (r *Reconciler) RegisterHook(fn func(ctx context.Context, ns string) error) {
	if fn == nil {
		return
	}
	r.mu.Lock()
	r.hooks = append(r.hooks, fn)
	r.mu.Unlock()
}

// EnqueueNamespace schedules ns for debounced background reconciliation.
func (r *Reconciler) EnqueueNamespace(ns string) {
	ns = strings.TrimSpace(ns)
	if ns == "" {
		return
	}
	r.mu.Lock()
	r.pending[ns] = struct{}{}
	r.mu.Unlock()
	select {
	case r.wakeCh <- struct{}{}:
	default:
	}
}

// Run starts the background reconciliation loop (under Lease leader election
// when LeaderElect is enabled and a typed Clientset is available) until ctx ends.
func (r *Reconciler) Run(ctx context.Context) {
	if r.leaderElect && r.cs != nil {
		host, _ := os.Hostname()
		if host == "" {
			host = "kp-apiserver"
		}
		lock := &resourcelock.LeaseLock{
			LeaseMeta: metav1.ObjectMeta{
				Name:      leaseName,
				Namespace: r.systemNS,
			},
			Client: r.cs.CoordinationV1(),
			LockConfig: resourcelock.ResourceLockConfig{
				Identity: fmt.Sprintf("%s-%d", host, os.Getpid()),
			},
		}
		leaderelection.RunOrDie(ctx, leaderelection.LeaderElectionConfig{
			Lock:            lock,
			ReleaseOnCancel: true,
			LeaseDuration:   15 * time.Second,
			RenewDeadline:   10 * time.Second,
			RetryPeriod:     2 * time.Second,
			Callbacks: leaderelection.LeaderCallbacks{
				OnStartedLeading: func(lCtx context.Context) {
					r.loop(lCtx)
				},
				OnStoppedLeading: func() {
					r.log.Info("reconciler: lost leadership")
				},
			},
		})
		return
	}
	r.loop(ctx)
}

func (r *Reconciler) loop(ctx context.Context) {
	ticker := time.NewTicker(sweepInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-r.wakeCh:
			timer := time.NewTimer(debounceWindow)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			for _, ns := range r.drainPending() {
				if err := r.ReconcileNamespace(ctx, ns); err != nil {
					r.log.Warn("reconciler: namespace pass failed", "namespace", ns, "err", err)
				}
			}
		case <-ticker.C:
			r.sweepAll(ctx)
		}
	}
}

func (r *Reconciler) drainPending() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.pending) == 0 {
		return nil
	}
	out := make([]string, 0, len(r.pending))
	for ns := range r.pending {
		out = append(out, ns)
	}
	clear(r.pending)
	return out
}

func (r *Reconciler) sweepAll(ctx context.Context) {
	if r.cache == nil {
		return
	}
	nsSet := map[string]bool{}
	for _, gvr := range []struct {
		ok  bool
		gvr func() []unstructured.Unstructured
	}{
		{true, func() []unstructured.Unstructured {
			list, _ := r.cache.List(ctx, cache.GVRPVCs, "")
			return list
		}},
		{r.cache.HasKind("fileserver.scclabs.dev", "fileservers"), func() []unstructured.Unstructured {
			list, _ := r.cache.List(ctx, cache.GVRFileServers, "")
			return list
		}},
		{r.cache.HasKind("devbox.scclabs.dev", "devboxes"), func() []unstructured.Unstructured {
			list, _ := r.cache.List(ctx, cache.GVRDevBoxes, "")
			return list
		}},
		{r.cache.HasKind("infer.scclabs.dev", "inferenceservices"), func() []unstructured.Unstructured {
			list, _ := r.cache.List(ctx, cache.GVRInferenceSvcs, "")
			return list
		}},
	} {
		if !gvr.ok {
			continue
		}
		for _, item := range gvr.gvr() {
			if item.GetNamespace() != "" {
				nsSet[item.GetNamespace()] = true
			}
		}
	}
	for ns := range nsSet {
		if err := r.ReconcileNamespace(ctx, ns); err != nil {
			r.log.Debug("reconciler: sweep namespace failed", "namespace", ns, "err", err)
		}
	}
}

// ReconcileNamespace executes all declarative projection reconcilers for ns.
func (r *Reconciler) ReconcileNamespace(ctx context.Context, ns string) error {
	if ns == "" || r.cache == nil || r.ssa == nil {
		return nil
	}
	if err := r.ReconcileManagedFileServer(ctx, ns, false); err != nil {
		return err
	}
	if err := r.ReconcileDevBoxes(ctx, ns); err != nil {
		return err
	}
	r.mu.Lock()
	hooks := append([]func(context.Context, string) error{}, r.hooks...)
	r.mu.Unlock()
	for _, fn := range hooks {
		if err := fn(ctx, ns); err != nil {
			return err
		}
	}
	return nil
}

// ReconcileManagedFileServer declaratively synchronizes FileServer/default's
// spec.volumeMounts with all active exposed data PVCs in ns.
// When ensureExists is false, it only updates FileServer/default if it already
// exists or if ns contains kubeport-managed active data PVCs.
func (r *Reconciler) ReconcileManagedFileServer(ctx context.Context, ns string, ensureExists bool) error {
	if r == nil || r.cache == nil || r.ssa == nil {
		return nil
	}
	if !r.cache.HasKind("fileserver.scclabs.dev", "fileservers") {
		return nil
	}

	pvcs, err := r.cache.ListFresh(ctx, cache.GVRPVCs, ns)
	if err != nil {
		return err
	}

	existingFS, fsErr := r.cache.GetFresh(ctx, cache.GVRFileServers, ns, wellknown.ManagedFileServerName)
	fsExists := fsErr == nil && existingFS != nil
	if fsErr != nil && !apierrors.IsNotFound(fsErr) {
		return fsErr
	}

	if !ensureExists && !fsExists && !hasManagedActiveDataPVC(pvcs) {
		return nil
	}
	if fsExists && existingFS.GetLabels()[wellknown.LabelManagedBy] != wellknown.ManagedByValue && !hasManagedActiveDataPVC(pvcs) {
		return nil
	}

	pc := r.cache.PlatformConfig(ctx)
	desired := compiler.DeriveManagedFileServer(ns, pvcs, pc.FileServerAuthMode, pc.FileServerIdle)
	_, err = r.ssa.ApplyProjection(ctx, cache.GVRFileServers, ns, desired)
	return err
}

func hasManagedActiveDataPVC(pvcs []unstructured.Unstructured) bool {
	for i := range pvcs {
		p := &pvcs[i]
		if p.GetLabels()[wellknown.LabelManagedBy] == wellknown.ManagedByValue &&
			!compiler.IsInternalOrSystemPVC(p) &&
			!compiler.IsTrashedPVC(p) {
			return true
		}
	}
	return false
}

// ReconcileDevBoxes converges companion SSHRoutes for managed DevBoxes in ns.
func (r *Reconciler) ReconcileDevBoxes(ctx context.Context, ns string) error {
	if r == nil || r.cache == nil || r.ssa == nil {
		return nil
	}
	if !r.cache.HasKind("devbox.scclabs.dev", "devboxes") || !r.cache.HasKind("sshgw.scclabs.dev", "sshroutes") {
		return nil
	}
	boxes, err := r.cache.List(ctx, cache.GVRDevBoxes, ns)
	if err != nil {
		return err
	}
	for i := range boxes {
		box := &boxes[i]
		if box.GetLabels()[wellknown.LabelManagedBy] != wellknown.ManagedByValue || box.GetDeletionTimestamp() != nil {
			continue
		}
		if err := r.ReconcileDevBoxSSHRoute(ctx, box, nil); err != nil {
			r.log.Warn("reconciler: sync DevBox SSHRoute failed", "namespace", ns, "devbox", box.GetName(), "err", err)
		}
	}
	return nil
}

// ReconcileDevBoxSSHRoute creates, updates, or withdraws the companion SSHRoute
// for a single DevBox.
func (r *Reconciler) ReconcileDevBoxSSHRoute(ctx context.Context, box *unstructured.Unstructured, sourceCIDRs []string) error {
	if r == nil || r.cache == nil || r.ssa == nil || box == nil {
		return nil
	}
	if !r.cache.HasKind("sshgw.scclabs.dev", "sshroutes") {
		return nil
	}
	if len(sourceCIDRs) == 0 {
		if raw := strings.TrimSpace(box.GetAnnotations()["kubeport.scclabs.dev/ssh-cidrs"]); raw != "" {
			for _, part := range strings.Split(raw, ",") {
				if s := strings.TrimSpace(part); s != "" {
					sourceCIDRs = append(sourceCIDRs, s)
				}
			}
		}
	}
	pc := r.cache.PlatformConfig(ctx)
	route := compiler.CompileDevBoxSSHRoute(box, pc.SSHGatewayName, pc.SSHGatewayNamespace, sourceCIDRs)
	if route == nil {
		_, err := r.ssa.DeleteIfExists(ctx, cache.GVRSSHRoutes, box.GetNamespace(), compiler.DevBoxSSHRouteName(box.GetName()))
		return err
	}
	_, err := r.ssa.ApplyProjection(ctx, cache.GVRSSHRoutes, box.GetNamespace(), route)
	return err
}
