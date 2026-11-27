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

package operators

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	apis "github.com/scclabs/kubeport/apis/scheme"
	"github.com/scclabs/kubeport/pkg/version"
)

// Installer wires one module's controllers onto a manager.
//
// A module's cmd wrapper supplies it; nothing else in the repository does,
// which keeps modules independently compilable and upgradable.
type Installer struct {
	// Module is the module directory name, e.g. "image".
	Module string
	// Install registers reconcilers. It may be nil while a module is being
	// ported, so the binary still starts and serves health probes.
	Install func(ctrl.Manager) error
}

// Options are the flags every operator binary accepts.
type Options struct {
	MetricsAddr string
	HealthAddr  string
	LeaderElect bool
	LeaseID     string
	Debug       bool
	SyncPeriod  time.Duration
	WatchNS     string
	DryRun      bool
}

// ParseFlags declares the standard operator flags on the global flag set.
func ParseFlags(defaultLease string) *Options {
	o := &Options{}
	flag.StringVar(&o.MetricsAddr, "metrics-addr", ":8081", "metrics listen address")
	flag.StringVar(&o.HealthAddr, "health-addr", ":8082", "health probe listen address")
	flag.BoolVar(&o.LeaderElect, "leader-elect", false, "enable leader election")
	flag.StringVar(&o.LeaseID, "lease-id", defaultLease, "leader election lease name")
	flag.BoolVar(&o.Debug, "debug", false, "enable debug logging")
	flag.DurationVar(&o.SyncPeriod, "sync-period", 10*time.Minute, "resync period")
	flag.StringVar(&o.WatchNS, "namespace", "", "restrict watching to one namespace (empty = cluster-wide)")
	flag.BoolVar(&o.DryRun, "dry-run", false, "reconcile without writing (validation mode)")
	return o
}

// Run starts a manager and installs every supplied installer.
//
// schemeAddons lets a wrapper register additional non-kubeport groups.
func Run(opts *Options, installers []Installer, schemeAddons ...func(*runtime.Scheme) error) error {
	ctrl.SetLogger(zap.New(zap.UseDevMode(opts.Debug)))

	// Say which build this is before anything else can fail, so a crash loop
	// still leaves the commit in the pod log — the first question about a
	// misbehaving operator is whether it is the revision you think it is.
	//
	// This line is also what puts the stamp in the image. pkg/version is
	// nothing but three variables, so a binary that never reads them does not
	// link the package at all and the linker discards the -X the Makefile and
	// Dockerfile pass *without a warning*: the build stays green and the image
	// ships with no build identity. kpctl read them and reported a commit, the
	// operators did not. Reading them here is the whole fix; delete this call
	// and every operator image silently loses its commit again.
	ctrl.Log.WithName("kubeport").Info("starting kubeport operator", buildIdentityFields()...)

	// apis.Scheme() registers kubeport's own groups and nothing else — it is a
	// nested module that may not depend on client-go. The manager's scheme also
	// has to carry the built-in groups, because most modules own or watch a core
	// object: Workspace owns a Namespace, DevBox owns Pods and Services, the
	// pool controllers watch Nodes, and sandbox owns NetworkPolicies. Without
	// this every such controller fails at start with "no kind is registered for
	// the type v1.Namespace", mgr.Start returns, and the process exits 1 in a
	// leader-election crash loop.
	//
	// envtest never saw it: pkg/testenv builds its scheme from clientgoscheme
	// directly, so the integration tier had the registration the real binary
	// was missing. That asymmetry is why this only failed in the e2e job.
	scheme := apis.Scheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return fmt.Errorf("operators: register built-in kinds: %w", err)
	}
	for _, add := range schemeAddons {
		if err := add(scheme); err != nil {
			return fmt.Errorf("operators: register scheme: %w", err)
		}
	}

	mgrOpts := ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricsserver.Options{BindAddress: opts.MetricsAddr},
		HealthProbeBindAddress: opts.HealthAddr,
		LeaderElection:         opts.LeaderElect,
		LeaderElectionID:       opts.LeaseID,
		Cache:                  cache.Options{SyncPeriod: &opts.SyncPeriod},
	}
	if opts.WatchNS != "" {
		mgrOpts.Cache.DefaultNamespaces = map[string]cache.Config{opts.WatchNS: {}}
	}
	if opts.DryRun {
		dryRun := true
		mgrOpts.LeaderElection = false
		mgrOpts.Client.DryRun = &dryRun
	}

	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), mgrOpts)
	if err != nil {
		return fmt.Errorf("operators: build manager: %w", err)
	}
	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		return err
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		return err
	}

	enabled := enabledModules()
	for _, in := range installers {
		if in.Install == nil {
			continue
		}
		// A module the chart disabled is not installed at all, rather than
		// installed and paused: the point of `modules.train: false` is to not
		// run the code, and a paused reconciler still costs a cache.
		if enabled != nil {
			if _, ok := enabled[in.Module]; !ok {
				continue
			}
		}
		if err := in.Install(mgr); err != nil {
			return fmt.Errorf("operators: install module %s: %w", in.Module, err)
		}
	}
	return mgr.Start(ctrl.SetupSignalHandler())
}

// buildIdentityFields returns the build stamp as logr key/value pairs.
//
// It exists as a separate function so a unit test can pin the startup log to
// pkg/version's variables instead of to copies of their values — the
// distinction is the whole point, because -X writes those variables and
// nothing else.
func buildIdentityFields() []any {
	return []any{
		"version", version.Version,
		"commit", version.Commit,
		"buildDate", version.BuildDate,
	}
}

// enabledModules reads KP_MODULES, the comma-separated list the Helm chart
// writes from `modules: {name: true}`.
//
// An unset or empty variable means "all modules", which is what a binary run
// by hand should do; the chart always sets it, so a deployed cluster is
// always explicit.
func enabledModules() map[string]struct{} {
	raw := strings.TrimSpace(os.Getenv("KP_MODULES"))
	if raw == "" {
		return nil
	}
	out := map[string]struct{}{}
	for _, name := range strings.Split(raw, ",") {
		if name = strings.TrimSpace(name); name != "" {
			out[name] = struct{}{}
		}
	}
	return out
}

// Client returns a client from the manager, or fails loudly.
func Client(mgr ctrl.Manager) client.Client {
	if mgr == nil {
		fmt.Fprintln(os.Stderr, "operators: manager is nil")
		os.Exit(1)
	}
	return mgr.GetClient()
}
