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

package devboxpack

import (
	"fmt"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	devboxv1alpha1 "github.com/scclabs/kubeport/apis/devbox/v1alpha1"
)

func TestValidateEnvAndAccess(t *testing.T) {
	db := baseDevBox()
	db.Spec.Env = map[string]string{"CUDA_VISIBLE_DEVICES": "0"}
	if err := ValidateEnv(db); err != nil {
		t.Fatalf("unexpected ValidateEnv error: %v", err)
	}

	for _, bad := range []string{"KP_TOKEN", "KUBEPORT_SERVER"} {
		db.Spec.Env = map[string]string{bad: "x"}
		if err := ValidateEnv(db); err == nil {
			t.Fatalf("ValidateEnv(%q) expected error", bad)
		}
	}

	tooManyEnv := make(map[string]string, 129)
	for i := range 129 {
		tooManyEnv[fmt.Sprintf("VAR_%d", i)] = "1"
	}
	db.Spec.Env = tooManyEnv
	if err := ValidateEnv(db); err == nil {
		t.Fatal("ValidateEnv expected error when > 128 entries")
	}
	db.Spec.Env = nil

	// Valid named HTTP & GRPC ports.
	db.Spec.Access = &devboxv1alpha1.DevBoxAccess{
		Ports: []devboxv1alpha1.DevBoxPort{
			{Name: "web", Port: 8080, Protocol: "HTTP"},
			{Name: "grpc-api", Port: 9090, Protocol: "GRPC"},
		},
	}
	if err := ValidateAccess(db); err != nil {
		t.Fatalf("ValidateAccess valid ports: %v", err)
	}

	cases := []struct {
		name string
		mod  func(*devboxv1alpha1.DevBox)
	}{
		{
			name: "reserved ssh name",
			mod: func(d *devboxv1alpha1.DevBox) {
				d.Spec.Access = &devboxv1alpha1.DevBoxAccess{Ports: []devboxv1alpha1.DevBoxPort{{Name: "ssh", Port: 8080}}}
			},
		},
		{
			name: "invalid DNS-1123 name",
			mod: func(d *devboxv1alpha1.DevBox) {
				d.Spec.Access = &devboxv1alpha1.DevBoxAccess{Ports: []devboxv1alpha1.DevBoxPort{{Name: "Web_UI", Port: 8080}}}
			},
		},
		{
			name: "duplicate name",
			mod: func(d *devboxv1alpha1.DevBox) {
				d.Spec.Access = &devboxv1alpha1.DevBoxAccess{Ports: []devboxv1alpha1.DevBoxPort{
					{Name: "web", Port: 8080},
					{Name: "web", Port: 8081},
				}}
			},
		},
		{
			name: "duplicate port number",
			mod: func(d *devboxv1alpha1.DevBox) {
				d.Spec.Access = &devboxv1alpha1.DevBoxAccess{Ports: []devboxv1alpha1.DevBoxPort{
					{Name: "a", Port: 8080},
					{Name: "b", Port: 8080},
				}}
			},
		},
		{
			name: "port 22 conflicts when SSH enabled",
			mod: func(d *devboxv1alpha1.DevBox) {
				d.Spec.Access = &devboxv1alpha1.DevBoxAccess{Ports: []devboxv1alpha1.DevBoxPort{{Name: "alt", Port: 22}}}
			},
		},
		{
			name: "unsupported protocol",
			mod: func(d *devboxv1alpha1.DevBox) {
				d.Spec.Access = &devboxv1alpha1.DevBoxAccess{Ports: []devboxv1alpha1.DevBoxPort{{Name: "dns", Port: 5353, Protocol: "UDP"}}}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := baseDevBox()
			tc.mod(d)
			if err := ValidateAccess(d); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}

	// Port 22 is allowed when SSH is explicitly disabled.
	disabled := false
	db = baseDevBox()
	db.Spec.Access = &devboxv1alpha1.DevBoxAccess{
		SSH:   &devboxv1alpha1.DevBoxSSHAccess{Enabled: &disabled},
		Ports: []devboxv1alpha1.DevBoxPort{{Name: "custom", Port: 22, Protocol: "HTTP"}},
	}
	if err := ValidateAccess(db); err != nil {
		t.Fatalf("expected port 22 to be allowed when SSH disabled: %v", err)
	}
}

func TestServiceAppProtocolAndEndpoints(t *testing.T) {
	db := baseDevBox()
	db.Spec.Access = &devboxv1alpha1.DevBoxAccess{
		Ports: []devboxv1alpha1.DevBoxPort{
			{Name: "web", Port: 8080, Protocol: "HTTP"},
			{Name: "rpc", Port: 9090, Protocol: "GRPC"},
		},
	}
	svc := Service(db, baseInput())
	if len(svc.Spec.Ports) != 3 {
		t.Fatalf("expected 3 service ports (ssh+web+rpc), got %+v", svc.Spec.Ports)
	}
	if svc.Spec.Ports[1].Name != "web" || svc.Spec.Ports[1].AppProtocol == nil || *svc.Spec.Ports[1].AppProtocol != "http" {
		t.Fatalf("unexpected web ServicePort: %+v", svc.Spec.Ports[1])
	}
	if svc.Spec.Ports[2].Name != "rpc" || svc.Spec.Ports[2].AppProtocol == nil || *svc.Spec.Ports[2].AppProtocol != "kubernetes.io/h2c" {
		t.Fatalf("unexpected rpc ServicePort: %+v", svc.Spec.Ports[2])
	}

	ep := BuildEndpoints(db, "box.acme.svc.cluster.local")
	if ep == nil || ep.SSH != "ssh://box.acme.svc.cluster.local:22" ||
		ep.Ports["web"] != "http://box.acme.svc.cluster.local:8080" ||
		ep.Ports["rpc"] != "grpc://box.acme.svc.cluster.local:9090" {
		t.Fatalf("unexpected endpoints: %+v", ep)
	}

	disabled := false
	db.Spec.Access.SSH = &devboxv1alpha1.DevBoxSSHAccess{Enabled: &disabled}
	ep = BuildEndpoints(db, "box.acme.svc.cluster.local")
	if ep == nil || ep.SSH != "" || ep.Ports["web"] == "" {
		t.Fatalf("expected SSH omitted and HTTP port retained, got %+v", ep)
	}
}

func TestMaxRuntimeAndStartingStep(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	db := baseDevBox()
	db.CreationTimestamp = metav1.NewTime(now)
	db.Spec.Lifecycle = &devboxv1alpha1.DevBoxLifecycle{MaxRuntimeHours: 2}

	// Default idle shutdown is 30 min when omitted.
	if got := IdleShutdownMinutes(db); got != DefaultIdleShutdownMinutes {
		t.Fatalf("IdleShutdownMinutes omitted = %d, want %d", got, DefaultIdleShutdownMinutes)
	}
	if expired, _ := MaxRuntimeDeadline(db, now.Add(3*time.Hour)); expired {
		t.Fatal("MaxRuntimeDeadline should be false before StartedAt is recorded")
	}
	started := metav1.NewTime(now)
	db.Status.StartedAt = &started
	if expired, _ := MaxRuntimeDeadline(db, now.Add(1*time.Hour)); expired {
		t.Fatal("MaxRuntimeDeadline should not expire at +1h")
	}
	if expired, _ := MaxRuntimeDeadline(db, now.Add(2*time.Hour)); !expired {
		t.Fatal("MaxRuntimeDeadline should expire at +2h")
	}

	// DeriveStartingStep states.
	if got := DeriveStartingStep(nil); got != devboxv1alpha1.StartingStepAllocatingResources {
		t.Fatalf("DeriveStartingStep(nil) = %q", got)
	}
	pod := &corev1.Pod{Spec: corev1.PodSpec{NodeName: "node-1"}}
	if got := DeriveStartingStep(pod); got != devboxv1alpha1.StartingStepMountingStorage {
		t.Fatalf("DeriveStartingStep(scheduled, no statuses) = %q", got)
	}
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
		Name:  "devbox",
		State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"}},
	}}
	if got := DeriveStartingStep(pod); got != devboxv1alpha1.StartingStepPullingImage {
		t.Fatalf("DeriveStartingStep(ImagePullBackOff) = %q", got)
	}
	pod.Status.ContainerStatuses[0].State.Waiting.Reason = "ContainerCreating"
	if got := DeriveStartingStep(pod); got != devboxv1alpha1.StartingStepStartingContainers {
		t.Fatalf("DeriveStartingStep(ContainerCreating) = %q", got)
	}
}
