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

// Package inspector performs static OCI image configuration compatibility
// checks before scheduling workloads (architecture match, CUDA runtime env,
// blocking Entrypoint detection for DevBox, and declared workload scopes).
package inspector

import (
	"fmt"
	"slices"
	"strings"
)

// ImageConfig captures the subset of an OCI Image Config inspected before
// launching a workload.
type ImageConfig struct {
	OS           string
	Architecture string
	Entrypoint   []string
	Cmd          []string
	Env          []string
	Labels       map[string]string
}

// TargetSpec describes the target node and workload kind being validated.
type TargetSpec struct {
	WorkloadKind string // devbox, train, infer, rl, sandbox
	Architecture string // e.g. amd64, arm64
	RequireCUDA  bool
	MinCUDA      string // e.g. "12.0"
}

// Report is the static compatibility verdict.
type Report struct {
	Compatible bool     `json:"compatible"`
	Errors     []string `json:"errors,omitempty"`
	Warnings   []string `json:"warnings,omitempty"`
}

// Inspect checks whether cfg is compatible with target.
func Inspect(cfg *ImageConfig, target TargetSpec) Report {
	var rep Report
	if cfg == nil {
		return rep
	}

	if cfg.OS != "" && cfg.OS != "linux" {
		rep.Errors = append(rep.Errors, fmt.Sprintf("unsupported image OS %q (linux required)", cfg.OS))
	}
	if target.Architecture != "" && cfg.Architecture != "" && !strings.EqualFold(cfg.Architecture, target.Architecture) {
		rep.Errors = append(rep.Errors, fmt.Sprintf("architecture mismatch: image is %q, target pool is %q", cfg.Architecture, target.Architecture))
	}

	if scopes := cfg.Labels["kubeport.scclabs.dev/scopes"]; scopes != "" && target.WorkloadKind != "" {
		allowed := strings.Split(scopes, ",")
		for i := range allowed {
			allowed[i] = strings.TrimSpace(allowed[i])
		}
		if !slices.Contains(allowed, target.WorkloadKind) {
			rep.Errors = append(rep.Errors, fmt.Sprintf("image scope %q does not allow workload kind %q", scopes, target.WorkloadKind))
		}
	}

	if target.WorkloadKind == "devbox" && len(cfg.Entrypoint) > 0 {
		// DevBox injects its own init/sshd entrypoint; a hardcoded non-shell
		// Entrypoint may conflict unless overridden.
		first := cfg.Entrypoint[0]
		if !strings.HasSuffix(first, "/sh") && !strings.HasSuffix(first, "/bash") && first != "sh" && first != "bash" {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("image sets custom Entrypoint %v which will be overridden by DevBox sshd bootstrap", cfg.Entrypoint))
		}
	}

	if target.RequireCUDA {
		cudaVer := envValue(cfg.Env, "CUDA_VERSION")
		if cudaVer == "" {
			cudaVer = cfg.Labels["com.nvidia.volumes.needed"]
		}
		if cudaVer == "" {
			rep.Warnings = append(rep.Warnings, "GPU target requested but image declares no CUDA_VERSION env")
		} else if target.MinCUDA != "" && compareMajorMinor(cudaVer, target.MinCUDA) < 0 {
			rep.Errors = append(rep.Errors, fmt.Sprintf("image CUDA_VERSION %q is older than pool minimum %q", cudaVer, target.MinCUDA))
		}
	}

	rep.Compatible = len(rep.Errors) == 0
	return rep
}

func envValue(env []string, key string) string {
	prefix := key + "="
	for _, entry := range env {
		if v, ok := strings.CutPrefix(entry, prefix); ok {
			return v
		}
	}
	return ""
}

func compareMajorMinor(a, b string) int {
	pa := strings.Split(a, ".")
	pb := strings.Split(b, ".")
	for i := 0; i < 2; i++ {
		var va, vb int
		if i < len(pa) {
			_, _ = fmt.Sscanf(pa[i], "%d", &va)
		}
		if i < len(pb) {
			_, _ = fmt.Sscanf(pb[i], "%d", &vb)
		}
		if va < vb {
			return -1
		}
		if va > vb {
			return 1
		}
	}
	return 0
}
