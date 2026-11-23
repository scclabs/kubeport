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

// Package console embeds the built web console into kp-apiserver.
//
// The assets are compiled by `bun run build` into web/dist and synced to
// web/console/dist. A binary built without them still works: apiserver.New logs
// that the console is absent and serves the API only, which is what a Go-only
// contributor wants rather than a build error about a directory they never built.
package console
