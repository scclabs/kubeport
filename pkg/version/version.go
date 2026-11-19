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

// Package version carries the build identity every kubeport binary reports.
//
// It is a package rather than a per-binary variable so kp-hub, kpctl and the
// cluster agent agree on one string: the console shows the hub's version and
// the agent's side by side, and a mismatch must be visible rather than
// reconstructed by hand.
package version

// Variables are set with -ldflags "-X ..." at release time.
var (
	// Version is the semantic version, e.g. "v0.4.1".
	Version = "dev"
	// Commit is the git revision the binary was built from.
	Commit = "unknown"
	// BuildDate is the RFC3339 build timestamp.
	BuildDate = "unknown"
)
