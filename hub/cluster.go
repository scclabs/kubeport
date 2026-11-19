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
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"

	clusterv1alpha1 "github.com/scclabs/kubeport/apis/cluster/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// secretData reads one key from a hub-namespace secret.
//
// The secret lives in the hub namespace, not in a tenant: it is hub
// credentials, and a tenant must not be able to read or replace the
// credential the hub uses to reach its own cluster.
func (h *Hub) secretData(ctx context.Context, name, key string) ([]byte, error) {
	var sec corev1.Secret
	if err := h.client.Get(ctx, client.ObjectKey{Namespace: wellknown.HubNamespace, Name: name}, &sec); err != nil {
		return nil, fmt.Errorf("hub: read secret %s: %w", name, err)
	}
	raw, ok := sec.Data[key]
	if !ok || len(raw) == 0 {
		return nil, fmt.Errorf("hub: secret %s has no %q key", name, key)
	}
	return raw, nil
}

// buildConfig parses a kubeconfig blob into a REST config.
func buildConfig(raw []byte) (*rest.Config, error) {
	cfg, err := clientcmd.RESTConfigFromKubeConfig(raw)
	if err != nil {
		return nil, err
	}
	// The scheme matters for typed clients built on top of this config.
	cfg.NegotiatedSerializer = scheme.Codecs.WithoutConversion()
	return cfg, nil
}

// probeAll refreshes the health phase of every registered cluster.
//
// Direct clusters are dialed; Tunnel clusters are judged by whether an agent
// is attached. The probe is a metadata GET, which every ServiceAccount can
// perform and which a broken credential cannot fake.
func (h *Hub) probeAll(ctx context.Context) {
	var list clusterv1alpha1.ManagedClusterList
	if err := h.client.List(ctx, &list); err != nil {
		h.log.Warn("hub: list clusters for health probe", "err", err)
		return
	}
	for i := range list.Items {
		mc := &list.Items[i]
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		h.probe(ctx, mc)
		cancel()
	}
}

// probe checks one cluster and writes its status.
func (h *Hub) probe(ctx context.Context, mc *clusterv1alpha1.ManagedCluster) {
	base := mc.DeepCopy()
	now := metav1.NewTime(time.Now())

	switch mc.Spec.ConnectMode {
	case clusterv1alpha1.ConnectTunnel:
		if !h.pool.HasTunnel(mc.Name) {
			mc.Status.Phase = clusterv1alpha1.ClusterUnhealthy
			mc.Status.AgentSilent = false
			setClusterCond(mc, metav1.ConditionFalse, "AgentDisconnected",
				"no kp-cluster-agent is connected for this cluster")
			break
		}
		// The beat is what says the agent is awake; the probe only says the
		// spoke's APIServer answers. Judging silence here, on the same tick
		// that writes status, keeps the console's answer from depending on how
		// recently anyone happened to read the cluster.
		_, lastBeat, _ := h.pool.Heartbeat(mc.Name)
		judgeSilence(mc, lastBeat, now.Time)
		version, err := h.serverVersion(ctx, mc.Name)
		if err != nil {
			mc.Status.Phase = clusterv1alpha1.ClusterUnhealthy
			setClusterCond(mc, metav1.ConditionFalse, "ProbeFailed", err.Error())
			break
		}
		mc.Status.Phase = clusterv1alpha1.ClusterReady
		mc.Status.KubernetesVersion = version
		// Only a beat moves LastHeartbeatAt. Writing it from a successful probe
		// would make a silent agent look alive, which is the one thing the
		// field exists to prevent.
		if !mc.Status.AgentSilent {
			setClusterCond(mc, metav1.ConditionTrue, "AgentConnected",
				"agent tunnel is live")
		}
	default:
		if mc.Spec.KubeConfigSecretRef == "" {
			mc.Status.Phase = clusterv1alpha1.ClusterUnhealthy
			setClusterCond(mc, metav1.ConditionFalse, "NoCredential",
				"spec.kubeConfigSecretRef is required in Direct mode")
			break
		}
		version, err := h.serverVersion(ctx, mc.Name)
		if err != nil {
			mc.Status.Phase = clusterv1alpha1.ClusterUnhealthy
			// A credential or address change must rebuild the cached config,
			// so drop it now rather than serving a stale failure forever.
			h.forget(mc.Name)
			setClusterCond(mc, metav1.ConditionFalse, "ProbeFailed", err.Error())
			break
		}
		mc.Status.Phase = clusterv1alpha1.ClusterReady
		mc.Status.KubernetesVersion = version
		mc.Status.LastHeartbeatAt = &now
		setClusterCond(mc, metav1.ConditionTrue, "Reachable",
			"apiserver answered as "+version)
	}
	mc.Status.ObservedGeneration = mc.Generation
	if err := kubeutil.StatusPatch(ctx, h.client, mc, base); err != nil {
		h.log.Warn("hub: patch cluster status", "cluster", mc.Name, "err", err)
	}
}

// forget drops cached connection state for a cluster.
func (h *Hub) forget(cluster string) {
	h.pool.Invalidate(cluster)
	// The config is the route the informers were built on; dropping it without
	// dropping them leaves the cache serving a credential that no longer works.
	h.unwatchCluster(cluster)
}

// serverVersion reads the spoke's GitVersion.
func (h *Hub) serverVersion(ctx context.Context, cluster string) (string, error) {
	rm, err := h.dial(ctx, cluster)
	if err != nil {
		return "", err
	}
	cs, err := discoveryClientFor(rm.config)
	if err != nil {
		return "", err
	}
	v, err := cs.ServerVersion()
	if err != nil {
		return "", fmt.Errorf("server version: %w", err)
	}
	return v.GitVersion, nil
}

// discoveryClientFor builds a discovery client for a REST config.
func discoveryClientFor(cfg *rest.Config) (discovery.DiscoveryInterface, error) {
	return discovery.NewDiscoveryClientForConfig(cfg)
}

func setClusterCond(mc *clusterv1alpha1.ManagedCluster, status metav1.ConditionStatus, reason, message string) {
	kubeutil.SetCondition(&mc.Status.Conditions, &metav1.Condition{
		Type: "Connected", Status: status, Reason: reason, Message: message,
		ObservedGeneration: mc.Generation, LastTransitionTime: metav1.Now(),
	})
}
