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

// Package hub implements the global multi-cluster aggregation control plane:
// cluster registration and client pooling, the reverse-tunnel server, the
// multi-cluster semantic API, the Kubernetes API proxy and the console host.
//
// Two rules shape the design:
//
//   - The hub is a relay, not a control plane of its own. Every write lands in
//     the spoke cluster's own API server as the caller's impersonated
//     identity, so a broken hub degrades to a routing failure rather than a
//     second source of truth that disagrees with reality.
//   - The hub never holds a workload module's business logic. It translates
//     HTTP into API calls; the reconcilers in the spoke decide what happens.
//     That is why `hub/` imports `apis/`, `pkg/` and nothing else.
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

	"github.com/hashicorp/yamux"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	clusterv1alpha1 "github.com/scclabs/kubeport/apis/cluster/v1alpha1"
	"github.com/scclabs/kubeport/hub/aggregator"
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
}

// Hub is the running aggregation service.
type Hub struct {
	cfg    Config
	log    *slog.Logger
	client client.Client
	keys   *identity.Store

	mu      sync.RWMutex
	configs map[string]*rest.Config      // cluster -> base (non-impersonated) config
	tunnels map[string]*tunnel.Transport // cluster -> live tunnel session

	// inv is the cross-cluster inventory cache. invGen is bumped whenever a
	// cluster's route changes so a stale informer is replaced, never reused.
	inv    *aggregator.Cache
	invGen map[string]uint64

	// tokens holds pending cluster enrollments; agentCA signs the client
	// certificates an enrolled agent presents on its tunnel.
	tokens   *bootstrapCache
	agentCA  *AgentCA
	tunnelCA string

	sessions *sessionTracker
	server   *http.Server
}

// New wires the hub against the management cluster's controller-runtime client.
//
// Config is passed by value so callers build it in one literal and cannot
// mutate a running hub's configuration afterwards; the size is irrelevant at
// process start.
func New(cfg Config, c client.Client, log *slog.Logger) (*Hub, error) { //nolint:gocritic // see above
	if cfg.DefaultTimeout == 0 {
		cfg.DefaultTimeout = 60 * time.Second
	}
	if log == nil {
		log = slog.Default()
	}

	var keys *identity.Store
	switch {
	case cfg.KeysFile != "":
		loaded, err := identity.Load(cfg.KeysFile)
		if err != nil {
			return nil, fmt.Errorf("hub: load API keys: %w", err)
		}
		keys = loaded
	case cfg.AllowAnonymous:
		keys, _ = identity.NewStore(nil, true)
	default:
		// Fail closed. A hub with no key store used to admit every caller as
		// an unrestricted principal, so a default chart install served the
		// whole platform anonymously. Refusing to start is the safe reading
		// of "configured nothing"; --allow-anonymous says it out loud.
		return nil, errors.New("hub: no API key store configured; pass --keys-file or --allow-anonymous")
	}

	return &Hub{
		cfg:      cfg,
		log:      log,
		client:   c,
		keys:     keys,
		configs:  map[string]*rest.Config{},
		tunnels:  map[string]*tunnel.Transport{},
		inv:      aggregator.New(),
		invGen:   map[string]uint64{},
		tokens:   newBootstrapCache(),
		agentCA:  cfg.AgentCA,
		tunnelCA: cfg.TunnelCAPEM,
	}, nil
}

// authenticate resolves the caller's principal from the Authorization header.
func (h *Hub) authenticate(r *http.Request) (*identity.Principal, error) {
	if h.keys == nil {
		return &identity.Principal{User: "anonymous"}, nil
	}
	return h.keys.Authenticate(bearer(r))
}

func bearer(r *http.Request) string {
	const prefix = "Bearer "
	auth := r.Header.Get("Authorization")
	if len(auth) > len(prefix) && auth[:len(prefix)] == prefix {
		return auth[len(prefix):]
	}
	return ""
}

// Start launches the API server and the tunnel listener, blocking until ctx
// is cancelled.
func (h *Hub) Start(ctx context.Context) error {
	mux := http.NewServeMux()
	h.routes(mux)

	h.server = &http.Server{
		Addr:              h.cfg.ListenAddr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	if h.cfg.TunnelAddr != "" {
		if h.cfg.TunnelTLS == nil {
			return errors.New("hub: TunnelAddr requires TunnelTLS")
		}
		if err := h.startTunnelServer(ctx); err != nil {
			return err
		}
	}
	stopHealth := h.startClusterHealthLoop(ctx)

	go func() {
		<-ctx.Done()
		stopHealth()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := h.server.Shutdown(shutdownCtx); err != nil {
			h.log.Error("hub: shutdown", "err", err)
		}
	}()

	h.log.Info("hub: listening", "addr", h.cfg.ListenAddr, "tunnel", h.cfg.TunnelAddr)
	if err := h.server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func (h *Hub) startTunnelServer(ctx context.Context) error {
	srv, err := tunnel.NewServer(h.cfg.TunnelAddr, tunnel.Config{TLS: h.cfg.TunnelTLS},
		func(cluster string, sess *yamux.Session) { h.attach(cluster, sess) })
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

// Close stops every tunnel, the inventory cache and the HTTP server.
func (h *Hub) Close() error {
	if h.sessions != nil {
		_ = h.sessions.Close()
	}
	if h.inv != nil {
		h.inv.Close()
	}
	if h.server != nil {
		return h.server.Close()
	}
	return nil
}

// Client exposes the management-cluster client for API handlers.
func (h *Hub) Client() client.Client { return h.client }

// Log exposes the structured logger.
func (h *Hub) Log() *slog.Logger { return h.log }

// remote is the decided route to one cluster.
type remote struct {
	cluster string
	config  *rest.Config
}

// dial resolves how the hub reaches the named cluster.
//
// The result is cached per cluster and dropped when a tunnel is replaced or a
// probe fails, so a reconnect never leaves the hub pinned to a dead session.
func (h *Hub) dial(ctx context.Context, cluster string) (*remote, error) {
	h.mu.RLock()
	cfg, cached := h.configs[cluster]
	tr := h.tunnels[cluster]
	h.mu.RUnlock()

	if cached {
		if cfg != nil {
			return &remote{cluster: cluster, config: cfg}, nil
		}
		// A nil entry records Tunnel mode; liveness is the session itself.
		if tr == nil {
			return nil, fmt.Errorf("hub: cluster %s has no live tunnel", cluster)
		}
		return &remote{cluster: cluster, config: tunnelConfig(tr, h.cfg.DefaultTimeout)}, nil
	}

	var mc clusterv1alpha1.ManagedCluster
	if err := h.client.Get(ctx, client.ObjectKey{Name: cluster}, &mc); err != nil {
		return nil, err
	}
	return h.dialFor(&mc)
}

func (h *Hub) dialFor(mc *clusterv1alpha1.ManagedCluster) (*remote, error) {
	if err := h.baseConfig(mc); err != nil {
		return nil, err
	}
	h.mu.RLock()
	cfg := h.configs[mc.Name]
	tr := h.tunnels[mc.Name]
	h.mu.RUnlock()

	if cfg == nil && tr != nil {
		cfg = tunnelConfig(tr, h.cfg.DefaultTimeout)
	}
	if cfg == nil {
		return nil, fmt.Errorf("hub: cluster %s is not reachable", mc.Name)
	}
	return &remote{cluster: mc.Name, config: cfg}, nil
}

// baseConfig builds or reuses the non-impersonated connection to a cluster.
func (h *Hub) baseConfig(mc *clusterv1alpha1.ManagedCluster) error {
	h.mu.RLock()
	_, cached := h.configs[mc.Name]
	h.mu.RUnlock()
	if cached {
		return nil
	}

	switch mc.Spec.ConnectMode {
	case clusterv1alpha1.ConnectTunnel:
		if !h.hasTunnel(mc.Name) {
			return fmt.Errorf("hub: cluster %s (Tunnel) has no live agent", mc.Name)
		}
		// The transport is looked up per call, so caching a nil marker is
		// correct: it records the mode, not a connection.
		h.mu.Lock()
		h.configs[mc.Name] = nil
		h.mu.Unlock()
		return nil
	default:
		cfg, err := h.directConfig(mc)
		if err != nil {
			return err
		}
		h.mu.Lock()
		h.configs[mc.Name] = cfg
		h.mu.Unlock()
		// A rebuilt config means the previous route is gone (credential or
		// address changed), so the inventory informers built on it must be
		// replaced rather than left retrying a dead endpoint.
		h.watchCluster(mc.Name, cfg)
		return nil
	}
}

// directConfig builds a client for a Direct-mode cluster from its kubeconfig
// secret.
//
// An explicit secret is mandatory: falling back to the hub's own in-cluster
// credentials would grant the hub its own rights at every spoke and defeat
// impersonation.
func (h *Hub) directConfig(mc *clusterv1alpha1.ManagedCluster) (*rest.Config, error) {
	if mc.Spec.KubeConfigSecretRef == "" {
		return nil, fmt.Errorf("hub: cluster %s (Direct) has no kubeConfigSecretRef", mc.Name)
	}
	raw, err := h.secretData(context.Background(), mc.Spec.KubeConfigSecretRef, "kubeconfig")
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

// tunnelConfig adapts a live tunnel into a REST config.
func tunnelConfig(tr *tunnel.Transport, timeout time.Duration) *rest.Config {
	return &rest.Config{
		Host:          "https://" + tunnel.SpokeHost,
		Transport:     tr,
		Timeout:       timeout,
		ContentConfig: rest.ContentConfig{AcceptContentTypes: "application/json", ContentType: "application/json"},
	}
}
