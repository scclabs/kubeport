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
	"strconv"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	clusterv1alpha1 "github.com/scclabs/kubeport/apis/cluster/v1alpha1"
	"github.com/scclabs/kubeport/pkg/kubeutil"
	"github.com/scclabs/kubeport/pkg/tunnel"
)

// Heartbeat cadence constants.
//
// The hub polls every 20s — the agent never pushes, because the hub is the
// connection's only HTTP/2 client. It writes every third answered beat rather
// than every beat: fifty clusters would otherwise spend 150 status patches a
// minute recording a timestamp whose only reader is a person or a console
// refresh. The silence threshold is 90s, so it takes two skipped writes plus
// jitter before a healthy cluster is called silent — never one skipped beat.
const (
	heartbeatWriteEvery = 3
	agentSilenceAfter   = 90 * time.Second
)

// recordHeartbeat writes an answered heartbeat onto ManagedCluster status.
//
// The answer is what the agent returned from the hub's own poll, which is the
// only way the hub hears from a spoke whose APIServer is slow but whose agent
// and network are fine. It is also the only writer of LastHeartbeatAt — a
// successful health probe must not touch it, or a connected-but-wedged agent
// would look alive.
//
// A failed write is logged and dropped: the next beat is 20s away, and losing
// one must never take the tunnel down.
//
// Writing every beat would spend one status patch per 20s per cluster to record
// a timestamp whose only readers are a person and a console refresh, so only
// every heartbeatWriteEvery-th beat is written. Silence is never judged from
// that timestamp anyway — judgeSilence reads the transport, which sees every
// beat — so the cadence costs no accuracy.
func (h *Hub) recordHeartbeat(cluster string, hb *tunnel.Heartbeat) {
	if hb.Sequence != 1 && hb.Sequence%heartbeatWriteEvery != 0 {
		return
	}
	h.writeHeartbeat(cluster, hb)
}

// writeHeartbeat persists one beat onto ManagedCluster status.
func (h *Hub) writeHeartbeat(cluster string, hb *tunnel.Heartbeat) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var mc clusterv1alpha1.ManagedCluster
	if err := h.client.Get(ctx, client.ObjectKey{Name: cluster}, &mc); err != nil {
		h.log.Debug("hub: heartbeat for an unregistered cluster", "cluster", cluster, "err", err)
		return
	}
	base := mc.DeepCopy()

	now := metav1.NewTime(time.Now())
	mc.Status.LastHeartbeatAt = &now
	mc.Status.HeartbeatCount = int64(hb.Sequence)
	mc.Status.AgentSilent = false
	if hb.Version != "" {
		mc.Status.AgentVersion = hb.Version
	}
	if !hb.StartedAt.IsZero() {
		started := metav1.NewTime(hb.StartedAt)
		mc.Status.AgentStartedAt = &started
	}
	kubeutil.SetCondition(&mc.Status.Conditions, &metav1.Condition{
		Type: "AgentHeartbeat", Status: metav1.ConditionTrue, Reason: "HeartbeatReceived",
		Message:            "agent answered heartbeat poll " + strconv.FormatUint(hb.Sequence, 10),
		ObservedGeneration: mc.Generation, LastTransitionTime: now,
	})

	if err := kubeutil.StatusPatch(ctx, h.client, &mc, base); err != nil {
		h.log.Warn("hub: patch heartbeat status", "cluster", cluster, "err", err)
	}
}

// judgeSilence sets AgentSilent for a connected agent.
//
// lastBeat is the hub's own arrival time for the most recent beat, taken from
// the live transport rather than from status: status is written only every
// heartbeatWriteEvery-th beat, so a status timestamp is up to two beats stale
// and would put a healthy agent one write away from looking stalled.
//
// A zero lastBeat means the framing carries no heartbeat (a pre-ALPN yamux
// agent): the poll is an HTTP/2 exchange and yamux has no equivalent, so silence
// is not judged at all there. That framing's only failure is the session
// closing, and an old agent must not permanently display as silent for the
// crime of predating ALPN.
//
// The condition is only touched on a transition. Conditions carry
// LastTransitionTime, and re-asserting the same one every minute would rewrite
// status for a cluster whose only news is that there is none.
func judgeSilence(mc *clusterv1alpha1.ManagedCluster, lastBeat, now time.Time) {
	silent := !lastBeat.IsZero() && now.Sub(lastBeat) > agentSilenceAfter
	changed := mc.Status.AgentSilent != silent
	mc.Status.AgentSilent = silent
	if !changed || lastBeat.IsZero() {
		return
	}

	status, reason, msg := metav1.ConditionTrue, "HeartbeatReceived", "agent heartbeat is current"
	if silent {
		status, reason, msg = metav1.ConditionFalse, "AgentSilent",
			"agent is connected but has not answered a heartbeat poll within "+agentSilenceAfter.String()
	}
	kubeutil.SetCondition(&mc.Status.Conditions, &metav1.Condition{
		Type: "AgentHeartbeat", Status: status, Reason: reason, Message: msg,
		ObservedGeneration: mc.Generation, LastTransitionTime: metav1.NewTime(now),
	})
}
