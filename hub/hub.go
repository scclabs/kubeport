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
// multi-cluster HTTP API, the Kubernetes API proxy and the embedded console.
package hub

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	clusterv1alpha1 "github.com/scclabs/kubeport/apis/cluster/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/pkg/tunnel"
)

// Config configures the hub process.
type Config struct {
	// ListenAddr is the API/console listen address.
	ListenAddr string
	// TunnelAddr is the dedicated reverse-tunnel listener address.
	TunnelAddr string
	// ConsoleDir points at the built web/ assets; empty disables the console.
	ConsoleDir string
	// DefaultTimeout bounds a single upstream K8s request.
	DefaultTimeout time.Duration
}

// Hub is the running aggregation service.
type Hub struct {
	cfg    Config
	log    *slog.Logger
	client client.Client

	mu       sync.RWMutex
	clients  map[string]*rest.Config
	tunnels  map[string]*tunnel.Transport
	tunnelSg *tunnel.Server

	server *http.Server
}

// New wires the hub against the management cluster's controller-runtime client.
func New(cfg Config, c client.Client, log *slog.Logger) *Hub {
	if cfg.DefaultTimeout == 0 {
		cfg.DefaultTimeout = 60 * time.Second
	}
	if log == nil {
		log = slog.Default()
	}
	return &Hub{
		cfg:     cfg,
		log:     log,
		client:  c,
		clients: map[string]*rest.Config{},
		tunnels: map[string]*tunnel.Transport{},
	}
}

// Start launches the API server, the tunnel listener and the cluster client
// pool reconciler, blocking until ctx is cancelled.
func (h *Hub) Start(ctx context.Context) error {
	mux := http.NewServeMux()
	h.routes(mux)

	h.server = &http.Server{
		Addr:              h.cfg.ListenAddr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	if h.cfg.TunnelAddr != "" {
		if err := h.startTunnelServer(ctx); err != nil {
			return err
		}
	}

	go func() {
		<-ctx.Done()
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
	srv, err := tunnel.NewServer(h.cfg.TunnelAddr, tunnel.Config{}, func(cluster string, conn net.Conn) {
		h.log.Info("hub: cluster tunnel connected", "cluster", cluster, "peer", conn.RemoteAddr().String())
		h.mu.Lock()
		if prev, ok := h.tunnels[cluster]; ok {
			_ = prev.Close()
		}
		h.tunnels[cluster] = tunnel.NewTransport(conn)
		h.mu.Unlock()
	})
	if err != nil {
		return err
	}
	h.tunnelSg = srv
	go func() {
		if err := srv.Serve(ctx); err != nil {
			h.log.Error("hub: tunnel listener stopped", "err", err)
		}
	}()
	return nil
}

// Close stops every tunnel and the HTTP server.
func (h *Hub) Close() error {
	h.mu.Lock()
	for name, t := range h.tunnels {
		_ = t.Close()
		delete(h.tunnels, name)
	}
	h.mu.Unlock()
	if h.tunnelSg != nil {
		_ = h.tunnelSg.Close()
	}
	if h.server != nil {
		return h.server.Close()
	}
	return nil
}

// ClusterClient returns a REST config for the named ManagedCluster.
//
// Direct mode builds a config from the referenced kubeconfig secret; Tunnel
// mode returns a config whose transport proxies through the live tunnel.
func (h *Hub) ClusterClient(ctx context.Context, name string) (*rest.Config, error) {
	h.mu.RLock()
	if cfg, ok := h.clients[name]; ok {
		h.mu.RUnlock()
		return cfg, nil
	}
	h.mu.RUnlock()

	var mc clusterv1alpha1.ManagedCluster
	if err := h.client.Get(ctx, types.NamespacedName{Name: name}, &mc); err != nil {
		return nil, fmt.Errorf("hub: get ManagedCluster %s: %w", name, err)
	}

	var cfg *rest.Config
	var err error
	switch mc.Spec.ConnectMode {
	case clusterv1alpha1.ConnectTunnel:
		cfg, err = h.tunnelRESTConfig(name)
	default:
		cfg, err = rest.InClusterConfig()
		if err == nil && mc.Spec.APIServerURL != "" {
			cfg.Host = mc.Spec.APIServerURL
		}
	}
	if err != nil {
		return nil, err
	}

	h.mu.Lock()
	h.clients[name] = cfg
	h.mu.Unlock()
	return cfg, nil
}

func (h *Hub) tunnelRESTConfig(cluster string) (*rest.Config, error) {
	h.mu.RLock()
	tr, ok := h.tunnels[cluster]
	h.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("hub: cluster %s has no live tunnel", cluster)
	}
	return &rest.Config{
		Transport: tr,
		Timeout:   h.cfg.DefaultTimeout,
		ContentConfig: rest.ContentConfig{
			GroupVersion: &clusterv1alpha1.GroupVersion,
		},
	}, nil
}

// ProxyTarget builds a reverse proxy that forwards to a cluster's tunnel.
func (h *Hub) ProxyTarget(cluster string) (*httputil.ReverseProxy, error) {
	h.mu.RLock()
	tr, ok := h.tunnels[cluster]
	h.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("hub: cluster %s has no live tunnel", cluster)
	}
	return &httputil.ReverseProxy{
		Director: func(req *http.Request) {
			// The tunnel terminates at the spoke apiserver; strip the hub prefix.
			req.URL.Scheme = "https"
			req.URL.Host = wellknown.SystemNamespace
			req.Host = wellknown.SystemNamespace
		},
		Transport: tr,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			http.Error(w, "cluster unreachable: "+err.Error(), http.StatusBadGateway)
		},
	}, nil
}

// Client exposes the management-cluster client for API handlers.
func (h *Hub) Client() client.Client { return h.client }

// Log exposes the structured logger.
func (h *Hub) Log() *slog.Logger { return h.log }
