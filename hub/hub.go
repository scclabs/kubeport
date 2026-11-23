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

// Package hub implements the global multi-cluster control plane:
// cluster registration and client pooling, the reverse-tunnel server, the
// single-PostgreSQL persistence store, the Level-Triggered Sync Engine, the
// Ed25519 STS token issuer, the unified REST API, and the web console host.
//
// Two rules shape the design:
//
//   - External callers talk exclusively to kp-hub over REST (never directly
//     to spoke Kubernetes API servers or operators). Spoke writes execute
//     with per-caller impersonated RBAC or via the Sync Engine.
//   - The hub never holds a workload module's business logic. It translates
//     REST requests into declarative intents; the reconcilers in the spoke
//     decide what happens. That is why `hub/` imports `apis/`, `pkg/` and
//     nothing else.
package hub

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	clusterv1alpha1 "github.com/scclabs/kubeport/apis/cluster/v1alpha1"
	"github.com/scclabs/kubeport/hub/aggregator"
	"github.com/scclabs/kubeport/hub/auth"
	"github.com/scclabs/kubeport/hub/clustermgr"
	"github.com/scclabs/kubeport/hub/server"
	"github.com/scclabs/kubeport/hub/store"
	"github.com/scclabs/kubeport/hub/sts"
	hubsync "github.com/scclabs/kubeport/hub/sync"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/tunnel"
)

// Config configures the hub process.
type Config struct {
	// ListenAddr is the API/console listen address.
	ListenAddr string
	// TunnelAddr is the dedicated reverse-tunnel listener address; empty
	// disables Tunnel-mode clusters entirely.
	TunnelAddr string
	// ConsoleDir points at the built web/ assets; empty disables the console.
	ConsoleDir string
	// DefaultTimeout bounds a single upstream request with no deadline of
	// its own.
	DefaultTimeout time.Duration
	// KeysFile is the API key store. Empty with AllowAnonymous=false rejects
	// every request, which is the safe default for a public endpoint.
	KeysFile string
	// AccountsFile holds password logins ("user@tenant"). Empty disables
	// /api/v1/auth/login while leaving API keys working.
	AccountsFile string
	// AllowAnonymous admits requests without a token. Appropriate only on a
	// private network or behind an authenticating ingress.
	AllowAnonymous bool
	// TunnelTLS is the tunnel listener's mTLS configuration. Required when
	// TunnelAddr is set.
	TunnelTLS *tls.Config
	// TunnelCAPEM is the PEM bundle agents verify the hub against. It is what
	// enrollment hands back, so the agent needs no second file to install.
	TunnelCAPEM string
	// AgentCA signs the client certificates enrollment issues. Nil disables
	// enrollment while leaving Tunnel-mode clusters registered out of band.
	AgentCA *AgentCA
	// OIDC configures console single sign-on. Nil disables it; API keys and
	// password logins keep working.
	OIDC *auth.OIDCOptions
	// ConsoleURL is where a finished SSO login lands, normally the hub's
	// external URL.
	ConsoleURL string
	// DatabaseURL configures the single PostgreSQL store. Empty uses an
	// in-memory Store suitable for local development and tests.
	DatabaseURL string
	// Store optionally injects a pre-built Store (overrides DatabaseURL).
	Store store.Store
	// STSSigningKey is a PKCS#8 Ed25519 private key PEM for data-plane STS
	// JWT issuance. Empty generates an ephemeral key pair at start-up.
	STSSigningKey []byte
	// Mode selects between multi-cluster aggregation (ModeFleet, the default)
	// and stateless single-cluster API gateway (ModeStandalone).
	Mode Mode
	// ClusterName is the logical cluster identifier advertised in standalone
	// mode. Empty defaults to "local".
	ClusterName string
	// ClusterDisplayName is the human-readable cluster name shown by the
	// console in standalone mode. Empty falls back to ClusterName.
	ClusterDisplayName string
	// ClusterRegion is an optional region label reported in standalone mode.
	ClusterRegion string
	// LocalConfig is the Kubernetes REST config of the single cluster served
	// in standalone mode. Required when Mode == ModeStandalone; ignored in
	// fleet mode so hub credentials can never leak to remote spokes.
	LocalConfig *rest.Config
	// DisableConsole disables serving the web console (including the embedded
	// bundle), exposing only the REST API.
	DisableConsole bool
	// BrandName overrides the platform brand name reported by /v1/version.
	// Empty defaults to "kubeport".
	BrandName string
	// CLIBinary overrides the CLI command name referenced in API error hints.
	// Empty defaults to "kpctl".
	CLIBinary string
}

// Hub is the running aggregation service.
type Hub struct {
	cfg    Config
	log    *slog.Logger
	client client.Client
	keys   *auth.Store
	store  store.Store
	sts    *sts.Issuer
	syncer *hubsync.Engine

	// localCfg is the cloned base REST config used in standalone mode; every
	// user request still layers Impersonate-User/Group on top of a copy.
	localCfg       *rest.Config
	localVerMu     sync.RWMutex
	localVer       string
	localVerProbed bool

	// pool owns the route to every cluster; clustermgr decides which one is
	// current and invalidates it when a session drops.
	pool *clustermgr.Manager

	// inv is the cross-cluster inventory cache. invGen is bumped whenever a
	// cluster's route changes so a stale informer is replaced, never reused.
	invMu  sync.Mutex
	inv    *aggregator.Cache
	invGen map[string]uint64

	// tokens holds pending cluster enrollments; agentCA signs the client
	// certificates an enrolled agent presents on its tunnel.
	tokens   *bootstrapCache
	agentCA  *AgentCA
	tunnelCA string

	sessions *sessionTracker
}

// New wires the hub against the management cluster's controller-runtime client.
// In standalone mode, c may be nil and cfg.LocalConfig is used directly.
//
// Config is passed by value so callers build it in one literal and cannot
// mutate a running hub's configuration afterwards; the size is irrelevant at
// process start.
func New(cfg Config, c client.Client, log *slog.Logger) (*Hub, error) { //nolint:gocritic // see above
	if cfg.Mode == "" {
		cfg.Mode = ModeFleet
	}
	if cfg.Mode != ModeFleet && cfg.Mode != ModeStandalone {
		return nil, fmt.Errorf("hub: unsupported mode %q (want %q or %q)", cfg.Mode, ModeFleet, ModeStandalone)
	}
	if cfg.DefaultTimeout == 0 {
		cfg.DefaultTimeout = 60 * time.Second
	}
	if cfg.BrandName == "" {
		cfg.BrandName = "kubeport"
	}
	if cfg.CLIBinary == "" {
		cfg.CLIBinary = "kpctl"
	}
	if log == nil {
		log = slog.Default()
	}

	var localCfg *rest.Config
	if cfg.Mode == ModeStandalone {
		if cfg.LocalConfig == nil {
			return nil, errors.New("hub: standalone mode requires LocalConfig")
		}
		if cfg.ClusterName == "" {
			cfg.ClusterName = defaultStandaloneClusterName
		}
		// Standalone mode never opens a reverse-tunnel listener.
		cfg.TunnelAddr = ""
		localCfg = rest.CopyConfig(cfg.LocalConfig)
		if localCfg.Timeout == 0 {
			localCfg.Timeout = cfg.DefaultTimeout
		}
		if localCfg.QPS == 0 {
			localCfg.QPS = 50
		}
		if localCfg.Burst == 0 {
			localCfg.Burst = 100
		}
	}

	st := cfg.Store
	if st == nil {
		if cfg.DatabaseURL != "" {
			var openErr error
			st, openErr = store.OpenPostgres(context.Background(), cfg.DatabaseURL)
			if openErr != nil {
				return nil, openErr
			}
		} else {
			st = store.NewMemory()
		}
	}

	// Fail closed: hub/auth refuses to build without a key store unless the
	// operator said --allow-anonymous out loud.
	keys, err := auth.New(&auth.Options{
		KeysFile:           cfg.KeysFile,
		AccountsFile:       cfg.AccountsFile,
		SessionSigningKey:  string(cfg.STSSigningKey),
		AllowAnonymous:     cfg.AllowAnonymous,
		OIDC:               cfg.OIDC,
		AccountLookup:      lookupManagedAccount(st),
		HasDynamicAccounts: hasManagedAccounts(st),
	})
	if err != nil {
		_ = st.Close()
		return nil, err
	}

	stsIssuer, err := sts.NewIssuer(cfg.ConsoleURL, cfg.STSSigningKey)
	if err != nil {
		return nil, err
	}

	h := &Hub{
		cfg:      cfg,
		log:      log,
		client:   c,
		keys:     keys,
		store:    st,
		sts:      stsIssuer,
		localCfg: localCfg,
		inv:      aggregator.New(),
		invGen:   map[string]uint64{},
		tokens:   newBootstrapCache(),
		agentCA:  cfg.AgentCA,
		tunnelCA: cfg.TunnelCAPEM,
	}
	// The pool's callback is the hub: a session attaching or dropping is what
	// rebinds the inventory cache to the current route.
	h.pool = clustermgr.New(cfg.DefaultTimeout, h.directConfig, sessionHooks{h: h})
	// Standalone mode is a stateless pass-through API gateway: writes go
	// directly to the local Kubernetes API server under caller impersonation,
	// so no background desired-state sync loop is needed.
	if cfg.Mode == ModeFleet {
		h.syncer = hubsync.New(st, hubSpokeApplier{h: h}, hubsync.Options{Log: log})
	}
	return h, nil
}

// sessionHooks binds the hub's caches to a tunnelled route.
//
// A session attaching or dropping is exactly when the inventory cache must
// rebind or drop, so the hub is clustermgr's listener rather than a poller.
type sessionHooks struct{ h *Hub }

func (s sessionHooks) Attach(cluster string, cfg *rest.Config) { s.h.watchCluster(cluster, cfg) }

func (s sessionHooks) Detach(cluster string) {
	s.h.log.Warn("hub: cluster agent disconnected", "cluster", cluster)
	s.h.unwatchCluster(cluster)
}

// authenticate resolves the caller's principal from the Authorization header.
func (h *Hub) authenticate(r *http.Request) (*identity.Principal, error) {
	return h.keys.Authenticate(r)
}

// Start launches the API server and, in fleet mode, the Level-Triggered Sync
// Engine and tunnel listener, blocking until ctx is cancelled.
func (h *Hub) Start(ctx context.Context) error {
	gateway := server.New(h.Routes(), h.log)

	stopHealth := func() {}
	if h.isStandalone() {
		h.watchCluster(h.cfg.ClusterName, h.localCfg)
		go h.refreshLocalVersion(ctx)
	} else {
		if h.cfg.TunnelAddr != "" {
			if h.cfg.TunnelTLS == nil {
				return errors.New("hub: TunnelAddr requires TunnelTLS")
			}
			if err := h.startTunnelServer(ctx); err != nil {
				return err
			}
		}
		stopHealth = h.startClusterHealthLoop(ctx)
		if h.syncer != nil {
			go h.syncer.Run(ctx)
		}
	}

	go func() {
		<-ctx.Done()
		stopHealth()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := gateway.Shutdown(shutdownCtx); err != nil {
			h.log.Error("hub: shutdown", "err", err)
		}
	}()

	if h.isStandalone() {
		h.log.Info("hub: listening", "mode", h.effectiveMode(), "cluster", h.cfg.ClusterName, "addr", h.cfg.ListenAddr, "console", !h.cfg.DisableConsole)
	} else {
		h.log.Info("hub: listening", "mode", h.effectiveMode(), "addr", h.cfg.ListenAddr, "tunnel", h.cfg.TunnelAddr, "console", !h.cfg.DisableConsole)
	}
	if err := gateway.Serve(h.cfg.ListenAddr); err != nil {
		return err
	}
	return nil
}

func (h *Hub) startTunnelServer(ctx context.Context) error {
	srv, err := tunnel.NewServer(h.cfg.TunnelAddr, tunnel.Config{
		TLS:         h.cfg.TunnelTLS,
		OnHeartbeat: h.recordHeartbeat,
	},
		func(cluster string, tr tunnel.Transport) {
			// One Transport is one live tunnel, whichever framing it
			// negotiated; the pool never sees yamux or HTTP/2.
			h.log.Info("hub: cluster agent connected", "cluster", cluster)
			h.pool.Attach(cluster, tr)
		})
	if err != nil {
		return err
	}
	h.sessions = newSessionTracker(srv)
	go func() {
		if err := h.sessions.Serve(ctx); err != nil {
			h.log.Error("hub: tunnel listener stopped", "err", err)
		}
	}()
	return nil
}

// Close stops every tunnel, the inventory cache, the store, and the HTTP server.
func (h *Hub) Close() error {
	if h.sessions != nil {
		_ = h.sessions.Close()
	}
	if h.pool != nil {
		h.pool.CloseEveryTunnel()
	}
	if h.inv != nil {
		h.inv.Close()
	}
	if h.store != nil {
		_ = h.store.Close()
	}
	return nil
}

// Store exposes the Hub persistence store.
func (h *Hub) Store() store.Store { return h.store }

// STS exposes the Hub Ed25519 STS token issuer.
func (h *Hub) STS() *sts.Issuer { return h.sts }

// Client exposes the management-cluster client for API handlers.
func (h *Hub) Client() client.Client { return h.client }

// Log exposes the structured logger.
func (h *Hub) Log() *slog.Logger { return h.log }

func (h *Hub) brandName() string {
	if h.cfg.BrandName != "" {
		return h.cfg.BrandName
	}
	return "kubeport"
}

func (h *Hub) cliBinary() string {
	if h.cfg.CLIBinary != "" {
		return h.cfg.CLIBinary
	}
	return "kpctl"
}

// remote is the decided route to one cluster.
type remote struct {
	cluster string
	config  *rest.Config
}

// dial resolves how the hub reaches the named cluster.
//
// Clustermgr owns the route table; the hub only adapts the answer to the shape
// its handlers already use.
func (h *Hub) dial(ctx context.Context, cluster string) (*remote, error) {
	if h.isStandalone() {
		return h.localRemote(cluster)
	}
	rt, err := h.pool.Resolve(ctx, cluster, func(ctx context.Context, name string) (*clusterv1alpha1.ManagedCluster, error) {
		var mc clusterv1alpha1.ManagedCluster
		if err := h.client.Get(ctx, client.ObjectKey{Name: name}, &mc); err != nil {
			return nil, err
		}
		return &mc, nil
	})
	if err != nil {
		return nil, err
	}
	return &remote{cluster: rt.Cluster, config: rt.Config}, nil
}

// dialFor resolves one ManagedCluster the caller already holds.
func (h *Hub) dialFor(mc *clusterv1alpha1.ManagedCluster) (*remote, error) {
	if h.isStandalone() {
		return h.localRemote(mc.Name)
	}
	rt, err := h.pool.ResolveCluster(context.Background(), mc)
	if err != nil {
		return nil, err
	}
	return &remote{cluster: rt.Cluster, config: rt.Config}, nil
}

// directConfig builds a client for a Direct-mode cluster from its kubeconfig
// secret.
//
// An explicit secret is mandatory: falling back to the hub's own in-cluster
// credentials would grant the hub its own rights at every spoke and defeat
// impersonation.
func (h *Hub) directConfig(ctx context.Context, mc *clusterv1alpha1.ManagedCluster) (*rest.Config, error) {
	if mc.Spec.KubeConfigSecretRef == "" {
		return nil, fmt.Errorf("hub: cluster %s (Direct) has no kubeConfigSecretRef", mc.Name)
	}
	raw, err := h.secretData(ctx, mc.Spec.KubeConfigSecretRef, "kubeconfig")
	if err != nil {
		return nil, err
	}
	cfg, err := buildConfig(raw)
	if err != nil {
		return nil, fmt.Errorf("hub: cluster %s kubeconfig: %w", mc.Name, err)
	}
	if mc.Spec.APIServerURL != "" {
		cfg.Host = mc.Spec.APIServerURL
	}
	cfg.Timeout = h.cfg.DefaultTimeout
	cfg.QPS = 50
	cfg.Burst = 100
	return cfg, nil
}
