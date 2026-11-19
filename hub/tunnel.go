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

package hub

import (
	"context"
	"time"

	"github.com/hashicorp/yamux"

	"github.com/scclabs/kubeport/pkg/tunnel"
)

// sessionTracker owns the tunnel listener and installs each accepted session
// into the hub's per-cluster table.
type sessionTracker struct {
	srv *tunnel.Server
}

func newSessionTracker(srv *tunnel.Server) *sessionTracker {
	return &sessionTracker{srv: srv}
}

// Serve accepts agents until ctx is cancelled.
func (t *sessionTracker) Serve(ctx context.Context) error { return t.srv.Serve(ctx) }

// Close stops accepting new agents.
func (t *sessionTracker) Close() error { return t.srv.Close() }

// attach installs a live agent session for a cluster.
//
// A reconnecting agent replaces the previous session: the old transport is
// closed and the cached REST config is dropped, so the next request rebuilds
// against the new session instead of writing into a dead one.
func (h *Hub) attach(cluster string, sess *yamux.Session) {
	h.mu.Lock()
	if prev, ok := h.tunnels[cluster]; ok && prev.Session() != nil {
		_ = prev.Session().Close()
	}
	tr := tunnel.NewTransport(sess, h.cfg.DefaultTimeout)
	h.tunnels[cluster] = tr
	delete(h.configs, cluster)
	h.mu.Unlock()

	// The transport is now the route, so the inventory cache must rebind to it;
	// the old informers were watching the previous session.
	h.watchCluster(cluster, tunnelConfig(tr, h.cfg.DefaultTimeout))

	h.log.Info("hub: cluster agent connected", "cluster", cluster)
	go h.watchSession(cluster, sess)
}

// watchSession forgets the session when it ends.
func (h *Hub) watchSession(cluster string, sess *yamux.Session) {
	<-sess.CloseChan()
	h.mu.Lock()
	// Only remove the mapping if it is still this session: a fast reconnect
	// may already have installed a newer one.
	if tr, ok := h.tunnels[cluster]; ok && tr.Session() == sess {
		delete(h.tunnels, cluster)
		delete(h.configs, cluster)
		h.mu.Unlock()
		// No route left, so no inventory: stale capacity numbers would let a
		// scheduler pick a cluster that is not answering.
		h.unwatchCluster(cluster)
	} else {
		h.mu.Unlock()
	}
	h.log.Warn("hub: cluster agent disconnected", "cluster", cluster)
}

// hasTunnel reports whether an agent is currently connected.
func (h *Hub) hasTunnel(cluster string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	_, ok := h.tunnels[cluster]
	return ok
}

// tunnelCount is the number of connected agents, for the status endpoint.
func (h *Hub) tunnelCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.tunnels)
}

// healthInterval is how often the hub re-probes Direct-mode clusters.
const healthInterval = 60 * time.Second

// startClusterHealthLoop probes every Direct cluster on a schedule so the
// console and kpctl show a live phase without anyone having to issue a read.
// The same tick retries watching any cluster the hub could not reach when it
// started, so a cluster registered while the hub was down still appears on the
// capacity board.
func (h *Hub) startClusterHealthLoop(ctx context.Context) (stop func()) {
	ticker := time.NewTicker(healthInterval)
	done := make(chan struct{})
	go func() {
		defer ticker.Stop()
		// Once at start: a hub restart must not show an empty capacity board
		// for a full interval.
		h.probeAll(ctx)
		h.ensureInventorySubscribed()
		for {
			select {
			case <-ctx.Done():
				return
			case <-done:
				return
			case <-ticker.C:
				h.probeAll(ctx)
				h.ensureInventorySubscribed()
			}
		}
	}()
	return func() {
		close(done)
	}
}
