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

// Package clustermgr owns the hub's connection pool to every compute cluster.
//
// A cluster is reachable in one of two ways — a reverse tunnel an agent dials
// out, or a direct kubeconfig — and everything above this package wants the
// same thing from either: a *rest.Config it can build a client from. Deciding
// which route is current, caching it, and invalidating it when a session drops
// are all here, so no caller has to know which mode a cluster uses.
package clustermgr

import (
	"context"
	"fmt"
	"sync"
	"time"

	"k8s.io/client-go/rest"

	clusterv1alpha1 "github.com/scclabs/kubeport/apis/cluster/v1alpha1"
	"github.com/scclabs/kubeport/pkg/tunnel"
)

// Route is one reachable cluster and the config to talk to it.
type Route struct {
	Cluster string
	Config  *rest.Config
}

// SessionHandler is called when an agent connects or disconnects, so caches
// keyed by cluster can rebind or drop.
type SessionHandler interface {
	// Attach is called with the live session's transport.
	Attach(cluster string, cfg *rest.Config)
	// Detach is called when the session that was current ends.
	Detach(cluster string)
}

// BaseConfigBuilder resolves a Direct-mode cluster's kubeconfig.
type BaseConfigBuilder func(ctx context.Context, mc *clusterv1alpha1.ManagedCluster) (*rest.Config, error)

// Manager is the pool. It is safe for concurrent use.
type Manager struct {
	timeout time.Duration
	build   BaseConfigBuilder
	on      SessionHandler

	mu sync.RWMutex
	// configs records the resolved route: a non-nil config for Direct mode, a
	// nil entry for Tunnel mode (liveness is the transport, not the config).
	configs map[string]*rest.Config
	// tunnels holds whichever framing each agent negotiated. The pool never
	// inspects it: Tunnel mode is "is there a live Transport", h2 or yamux.
	tunnels map[string]tunnel.Transport
}

// New builds a pool. build resolves Direct-mode kubeconfigs; on may be nil.
func New(timeout time.Duration, build BaseConfigBuilder, on SessionHandler) *Manager {
	if timeout == 0 {
		timeout = 60 * time.Second
	}
	return &Manager{
		timeout: timeout,
		build:   build,
		on:      on,
		configs: map[string]*rest.Config{},
		tunnels: map[string]tunnel.Transport{},
	}
}

// Resolve returns the route to a cluster, consulting ManagedCluster when the
// pool has not seen it yet.
func (m *Manager) Resolve(ctx context.Context, cluster string, lookup func(context.Context, string) (*clusterv1alpha1.ManagedCluster, error)) (*Route, error) {
	m.mu.RLock()
	cfg, cached := m.configs[cluster]
	tr := m.tunnels[cluster]
	m.mu.RUnlock()

	if cached {
		if cfg != nil {
			return &Route{Cluster: cluster, Config: cfg}, nil
		}
		if tr == nil {
			return nil, fmt.Errorf("hub: cluster %s has no live tunnel", cluster)
		}
		return &Route{Cluster: cluster, Config: m.tunnelConfig(tr)}, nil
	}

	mc, err := lookup(ctx, cluster)
	if err != nil {
		return nil, err
	}
	return m.ResolveCluster(ctx, mc)
}

// ResolveCluster resolves one ManagedCluster that the caller already holds.
func (m *Manager) ResolveCluster(ctx context.Context, mc *clusterv1alpha1.ManagedCluster) (*Route, error) {
	if err := m.ensureBase(ctx, mc); err != nil {
		return nil, err
	}
	m.mu.RLock()
	cfg := m.configs[mc.Name]
	tr := m.tunnels[mc.Name]
	m.mu.RUnlock()

	if cfg == nil && tr != nil {
		cfg = m.tunnelConfig(tr)
	}
	if cfg == nil {
		return nil, fmt.Errorf("hub: cluster %s is not reachable", mc.Name)
	}
	return &Route{Cluster: mc.Name, Config: cfg}, nil
}

// ensureBase records a cluster's route once.
func (m *Manager) ensureBase(ctx context.Context, mc *clusterv1alpha1.ManagedCluster) error {
	m.mu.RLock()
	_, cached := m.configs[mc.Name]
	m.mu.RUnlock()
	if cached {
		return nil
	}

	if mc.Spec.ConnectMode == clusterv1alpha1.ConnectTunnel {
		if !m.HasTunnel(mc.Name) {
			return fmt.Errorf("hub: cluster %s (Tunnel) has no live agent", mc.Name)
		}
		// Caching a nil marker records the mode: the transport is looked up
		// per call, so a reconnect never needs a cache flush to be seen.
		m.mu.Lock()
		m.configs[mc.Name] = nil
		m.mu.Unlock()
		return nil
	}

	cfg, err := m.build(ctx, mc)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.configs[mc.Name] = cfg
	m.mu.Unlock()
	return nil
}

// Attach installs a live agent transport.
//
// A reconnecting agent replaces the previous transport: the old one is closed
// and the cached route dropped, so the next request rebuilds against the new
// transport instead of writing into a dead one. Closing is what makes the old
// watch goroutine finish, and it works the same for either framing.
func (m *Manager) Attach(cluster string, tr tunnel.Transport) {
	m.mu.Lock()
	prev, had := m.tunnels[cluster]
	m.tunnels[cluster] = tr
	delete(m.configs, cluster)
	m.mu.Unlock()

	if had {
		_ = prev.Close()
	}

	m.notifyAttach(cluster, m.tunnelConfig(tr))
	go m.watch(cluster, tr)
}

// watch forgets a transport when it ends.
func (m *Manager) watch(cluster string, tr tunnel.Transport) {
	<-tr.Done()
	m.mu.Lock()
	// Only remove the mapping if it is still this transport: a fast reconnect
	// may already have installed a newer one.
	current := m.tunnels[cluster] == tr
	if current {
		delete(m.tunnels, cluster)
		delete(m.configs, cluster)
	}
	m.mu.Unlock()
	if current {
		m.notifyDetach(cluster)
	}
}

func (m *Manager) notifyAttach(cluster string, cfg *rest.Config) {
	if m.on != nil {
		m.on.Attach(cluster, cfg)
	}
}

func (m *Manager) notifyDetach(cluster string) {
	if m.on != nil {
		m.on.Detach(cluster)
	}
}

// HasTunnel reports whether an agent is currently connected.
func (m *Manager) HasTunnel(cluster string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.tunnels[cluster]
	return ok
}

// TunnelCount is the number of connected agents.
func (m *Manager) TunnelCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.tunnels)
}

// Invalidate drops a cached route so the next Resolve rebuilds it.
func (m *Manager) Invalidate(cluster string) {
	m.mu.Lock()
	delete(m.configs, cluster)
	m.mu.Unlock()
}

// CloseEveryTunnel closes each live transport, for shutdown.
func (m *Manager) CloseEveryTunnel() {
	m.mu.Lock()
	tunnels := m.tunnels
	m.tunnels = map[string]tunnel.Transport{}
	m.configs = map[string]*rest.Config{}
	m.mu.Unlock()
	for _, tr := range tunnels {
		_ = tr.Close()
	}
}

// Heartbeat returns the connection's heartbeat count and when the last beat
// arrived. There is one only when the cluster's live transport is HTTP/2;
// yamux has no heartbeat and reports zero.
func (m *Manager) Heartbeat(cluster string) (count uint64, last time.Time, ok bool) {
	m.mu.RLock()
	tr := m.tunnels[cluster]
	m.mu.RUnlock()
	if tr == nil {
		return 0, time.Time{}, false
	}
	if hb, isH2 := tr.(*tunnel.H2Transport); isH2 {
		c, at := hb.Heartbeat()
		return c, at, true
	}
	return 0, time.Time{}, false
}

// IsSilent reports whether a connected agent has not beaten within silence.
//
// A transport with no heartbeat (yamux) is judged by its connection alone: the
// session closes when the peer goes away, so there is nothing to call silent. A
// cluster with no tunnel is not silent, it is disconnected, and saying both
// would make a caller choose which one to believe.
func (m *Manager) IsSilent(cluster string, silence time.Duration) bool {
	_, last, ok := m.Heartbeat(cluster)
	if !ok || last.IsZero() {
		return false
	}
	return time.Since(last) > silence
}

func (m *Manager) tunnelConfig(tr tunnel.Transport) *rest.Config {
	return &rest.Config{
		Host:          "https://" + tunnel.SpokeHost,
		Transport:     tr,
		Timeout:       m.timeout,
		ContentConfig: rest.ContentConfig{AcceptContentTypes: "application/json", ContentType: "application/json"},
	}
}
