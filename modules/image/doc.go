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

// Package image implements the image module.
//
// Image dock. Curates the cluster image catalog, provisions Harbor projects/robots/quota, and runs build, snapshot, import and commit pipelines.
//
// The module owns the image.scclabs.dev/v1alpha1 API group and may
// import only apis/ and pkg/ — never a sibling module and never apiserver/.
package image

// ModuleName is the module's directory name; it identifies installers,
// images and Helm values.
const ModuleName = "image"

// Stage is the migration stage from the design roadmap (§7.2) in which this
// module's reconcilers land.
const Stage = 2
