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

package inferpack

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	inferv1alpha1 "github.com/scclabs/kubeport/apis/infer/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// DefaultRevisionHistoryLimit bounds how many ControllerRevisions are retained per InferService.
const DefaultRevisionHistoryLimit int32 = 10

// RolloutState values reported in InferServiceStatus.RolloutState.
const (
	RolloutStateIdle    = "Idle"
	RolloutStateCanary  = "Canary"
	RolloutStateRolling = "Rolling"
	RolloutStatePaused  = "Paused"
)

// RevisionSnapshot captures the rollbackable template fields of an InferService.
type RevisionSnapshot struct {
	Image            string                                  `json:"image"`
	Model            string                                  `json:"model,omitempty"`
	ModelVersion     string                                  `json:"modelVersion,omitempty"`
	ResourcePool     string                                  `json:"resourcePool"`
	Queue            string                                  `json:"queue,omitempty"`
	InstanceType     string                                  `json:"instanceType"`
	Priority         string                                  `json:"priority,omitempty"`
	AllowPreemptible bool                                    `json:"allowPreemptible,omitempty"`
	Distributed      *inferv1alpha1.DistributedInferenceSpec `json:"distributed,omitempty"`
	Command          []string                                `json:"command,omitempty"`
	Args             []string                                `json:"args,omitempty"`
	Env              map[string]string                       `json:"env,omitempty"`
	Port             int32                                   `json:"port,omitempty"`
	Ports            []inferv1alpha1.InferPort               `json:"ports,omitempty"`
	ServePath        string                                  `json:"servePath,omitempty"`
	Probes           *inferv1alpha1.InferProbesSpec          `json:"probes,omitempty"`
	Volumes          []inferv1alpha1.InferVolume             `json:"volumes,omitempty"`
	SSHPublicKeys    []string                                `json:"sshPublicKeys,omitempty"`
}

// SnapshotFromSpec extracts a rollbackable snapshot from svc.
func SnapshotFromSpec(svc *inferv1alpha1.InferService) RevisionSnapshot {
	var dist *inferv1alpha1.DistributedInferenceSpec
	if svc.Spec.Distributed != nil {
		dist = svc.Spec.Distributed.DeepCopy()
	}
	var probes *inferv1alpha1.InferProbesSpec
	if svc.Spec.Probes != nil {
		probes = svc.Spec.Probes.DeepCopy()
	}
	return RevisionSnapshot{
		Image:            svc.Spec.Image,
		Model:            svc.Spec.Model,
		ModelVersion:     svc.Spec.ModelVersion,
		ResourcePool:     svc.Spec.ResourcePool,
		Queue:            svc.Spec.Queue,
		InstanceType:     svc.Spec.InstanceType,
		Priority:         svc.Spec.Priority,
		AllowPreemptible: svc.Spec.AllowPreemptible,
		Distributed:      dist,
		Command:          slices.Clone(svc.Spec.Command),
		Args:             slices.Clone(svc.Spec.Args),
		Env:              kubeutil.CopyMap(svc.Spec.Env),
		Port:             svc.Spec.Port,
		Ports:            slices.Clone(svc.Spec.Ports),
		ServePath:        svc.Spec.ServePath,
		Probes:           probes,
		Volumes:          slices.Clone(svc.Spec.Volumes),
		SSHPublicKeys:    slices.Clone(svc.Spec.SSHPublicKeys),
	}
}

// ControllerRevisionName returns the deterministic ControllerRevision object name.
func ControllerRevisionName(serviceName, hash string) string {
	raw := wellknown.SanitizeName(serviceName) + "-rev-" + wellknown.SanitizeName(hash)
	if len(raw) > 63 {
		raw = strings.TrimRight(raw[:63], "-")
	}
	return raw
}

// BuildControllerRevision creates an apps/v1 ControllerRevision capturing svc's
// template fields under hash and monotonic revision number.
func BuildControllerRevision(svc *inferv1alpha1.InferService, hash string, number int64) (*appsv1.ControllerRevision, error) {
	snap := SnapshotFromSpec(svc)
	raw, err := json.Marshal(snap)
	if err != nil {
		return nil, fmt.Errorf("marshal revision snapshot: %w", err)
	}
	labels := Labels(svc)
	labels[wellknown.LabelInferRevision] = hash
	rev := &appsv1.ControllerRevision{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ControllerRevisionName(svc.Name, hash),
			Namespace: svc.Namespace,
			Labels:    labels,
			OwnerReferences: []metav1.OwnerReference{
				kubeutil.OwnerRef(svc),
			},
		},
		Revision: number,
		Data:     runtime.RawExtension{Raw: raw},
	}
	return rev, nil
}

// ParseRevisionSnapshot decodes the RevisionSnapshot stored inside rev.
func ParseRevisionSnapshot(rev *appsv1.ControllerRevision) (*RevisionSnapshot, error) {
	if rev == nil || len(rev.Data.Raw) == 0 {
		return nil, fmt.Errorf("controllerrevision has no snapshot payload")
	}
	var snap RevisionSnapshot
	if err := json.Unmarshal(rev.Data.Raw, &snap); err != nil {
		return nil, fmt.Errorf("unmarshal revision snapshot: %w", err)
	}
	return &snap, nil
}

// ApplyRevisionSnapshot restores template fields from snap onto svc.Spec without
// altering scaling, autoscaling, schedule, rollout, llmRouting, or isolation settings.
func ApplyRevisionSnapshot(svc *inferv1alpha1.InferService, snap *RevisionSnapshot) {
	if svc == nil || snap == nil {
		return
	}
	svc.Spec.Image = snap.Image
	svc.Spec.Model = snap.Model
	svc.Spec.ModelVersion = snap.ModelVersion
	svc.Spec.ResourcePool = snap.ResourcePool
	svc.Spec.Queue = snap.Queue
	svc.Spec.InstanceType = snap.InstanceType
	svc.Spec.Priority = snap.Priority
	svc.Spec.AllowPreemptible = snap.AllowPreemptible
	svc.Spec.Distributed = nil
	if snap.Distributed != nil {
		svc.Spec.Distributed = snap.Distributed.DeepCopy()
	}
	svc.Spec.Command = slices.Clone(snap.Command)
	svc.Spec.Args = slices.Clone(snap.Args)
	svc.Spec.Env = kubeutil.CopyMap(snap.Env)
	svc.Spec.Port = snap.Port
	svc.Spec.Ports = slices.Clone(snap.Ports)
	svc.Spec.ServePath = snap.ServePath
	svc.Spec.Probes = nil
	if snap.Probes != nil {
		svc.Spec.Probes = snap.Probes.DeepCopy()
	}
	svc.Spec.Volumes = slices.Clone(snap.Volumes)
	svc.Spec.SSHPublicKeys = slices.Clone(snap.SSHPublicKeys)
}

// RevisionSummaries converts ControllerRevisions sorted newest-first into status summaries.
func RevisionSummaries(revs []appsv1.ControllerRevision, limit int) []inferv1alpha1.InferRevisionSummary {
	if len(revs) == 0 {
		return nil
	}
	ordered := slices.Clone(revs)
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].Revision != ordered[j].Revision {
			return ordered[i].Revision > ordered[j].Revision
		}
		return ordered[i].Name > ordered[j].Name
	})
	if limit > 0 && len(ordered) > limit {
		ordered = ordered[:limit]
	}
	out := make([]inferv1alpha1.InferRevisionSummary, 0, len(ordered))
	for i := range ordered {
		rev := &ordered[i]
		snap, err := ParseRevisionSnapshot(rev)
		summary := inferv1alpha1.InferRevisionSummary{
			Revision:  rev.Labels[wellknown.LabelInferRevision],
			Number:    rev.Revision,
			CreatedAt: rev.CreationTimestamp,
		}
		if err == nil {
			summary.Image = snap.Image
			summary.ModelVersion = snap.ModelVersion
		}
		out = append(out, summary)
	}
	return out
}

// RevisionHistoryLimit returns how many old ControllerRevisions to retain.
func RevisionHistoryLimit(svc *inferv1alpha1.InferService) int32 {
	if svc != nil && svc.Spec.Rollout != nil && svc.Spec.Rollout.RevisionHistoryLimit != nil && *svc.Spec.Rollout.RevisionHistoryLimit > 0 {
		return *svc.Spec.Rollout.RevisionHistoryLimit
	}
	return DefaultRevisionHistoryLimit
}

// CanaryReplicas returns the desired canary pod count when Canary rollout is active.
func CanaryReplicas(svc *inferv1alpha1.InferService) int32 {
	if svc == nil || svc.Spec.Rollout == nil {
		return 0
	}
	if svc.Spec.Rollout.CanaryReplicas > 0 {
		return svc.Spec.Rollout.CanaryReplicas
	}
	return 1
}

// CanaryTrafficPercent returns the percentage [0..100] routed to canary instances.
func CanaryTrafficPercent(svc *inferv1alpha1.InferService) int32 {
	if svc == nil || svc.Spec.Rollout == nil {
		return 0
	}
	pct := svc.Spec.Rollout.CanaryTrafficPercent
	if pct < 0 {
		return 0
	}
	if pct > 100 {
		return 100
	}
	return pct
}

// ManualBatchSize returns the number of instances to upgrade per ManualBatch step.
func ManualBatchSize(svc *inferv1alpha1.InferService) int32 {
	if svc != nil && svc.Spec.Rollout != nil {
		if svc.Spec.Rollout.BatchSize > 0 {
			return svc.Spec.Rollout.BatchSize
		}
		if svc.Spec.Rollout.MaxUnavailable > 0 {
			return svc.Spec.Rollout.MaxUnavailable
		}
	}
	return 1
}
