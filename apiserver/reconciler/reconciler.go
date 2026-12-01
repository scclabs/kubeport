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
// convergence for gateway-projected companion resources (DevBox SSHRoutes and
// namespace FileServer singletons).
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
//
// The namespace FileServer is not swept here: kubeport only ensures the
// singleton exists and lets the fileserver operator discover the exposed
// claims itself, so there is nothing periodic to converge.
func (r *Reconciler) ReconcileNamespace(ctx context.Context, ns string) error {
	if ns == "" || r.cache == nil || r.ssa == nil {
		return nil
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

// EnsureManagedFileServer makes sure ns has a managed FileServer/default.
//
// The singleton is written without spec.volumeMounts so the fileserver operator
// auto-discovers the namespace's exposed RWX claims (thin-gateway D2=B). A
// FileServer/default that predates the handover and still carries the legacy
// explicit mounts written by kubeport is cleared once; afterwards the operator
// owns the mount set and this call becomes a read.
func (r *Reconciler) EnsureManagedFileServer(ctx context.Context, ns string) error {
	return r.syncManagedFileServer(ctx, ns, true)
}

// PruneLegacyFileServerMounts clears gateway-written explicit mounts from an
// existing FileServer/default without creating one. Safe to call on delete
// paths, where resurrecting the singleton would only spawn an idle pod.
func (r *Reconciler) PruneLegacyFileServerMounts(ctx context.Context, ns string) error {
	return r.syncManagedFileServer(ctx, ns, false)
}

func (r *Reconciler) syncManagedFileServer(ctx context.Context, ns string, create bool) error {
	if r == nil || ns == "" || r.cache == nil || r.ssa == nil {
		return nil
	}
	if !r.cache.HasKind("fileserver.scclabs.dev", "fileservers") {
		return nil
	}

	existing, err := r.cache.GetFresh(ctx, cache.GVRFileServers, ns, wellknown.ManagedFileServerName)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return err
		}
		if !create {
			return nil
		}
		pc := r.cache.PlatformConfig(ctx)
		_, err = r.ssa.ApplyProjection(ctx, cache.GVRFileServers, ns, compiler.NewManagedFileServer(ns, pc.FileServerAuthMode, pc.FileServerIdle))
		return err
	}
	if existing.GetLabels()[wellknown.LabelManagedBy] != wellknown.ManagedByValue {
		return nil
	}
	mounts, found, _ := unstructured.NestedSlice(existing.Object, "spec", "volumeMounts")
	if !found || len(mounts) == 0 {
		return nil
	}

	// Re-apply the whole spec with an empty mount list: SSA prunes any field
	// the projection manager owned and the payload omits, so a partial payload
	// would drop authMode/idleTimeout along with the mounts.
	spec, _, err := unstructured.NestedMap(existing.Object, "spec")
	if err != nil {
		return err
	}
	spec["volumeMounts"] = []any{}
	desired := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "fileserver.scclabs.dev/v1alpha1",
		"kind":       "FileServer",
		"metadata": map[string]any{
			"name":      wellknown.ManagedFileServerName,
			"namespace": ns,
			"labels": map[string]any{
				wellknown.LabelManagedBy: wellknown.ManagedByValue,
			},
		},
		"spec": spec,
	}}
	_, err = r.ssa.ApplyProjection(ctx, cache.GVRFileServers, ns, desired)
	return err
}
