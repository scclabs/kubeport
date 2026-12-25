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

package wellknown

import (
	"strings"
	"testing"
)

func TestWellknownMetadataKeys(t *testing.T) {
	keys := []string{
		AnnotationCreatedBy,
		LabelVolumeState,
		LabelVolumeRole,
		LabelWorkspaceName,
		WorkspaceIdentityTierLabel,
		WorkspaceAccessNamespaceLabel,
		WorkspaceAccessRoleLabel,
		WorkspaceInstanceTypeKey,
		WorkspaceSubjectAnnotation,
		WorkspaceSuspendedAnnotation,
		WorkspaceAccessFrozenAnnotation,
		WorkspaceExpiresAtAnnotation,
		AnnotationTrashedAt,
		AnnotationExpireAt,
		LabelFileServerIgnore,
		LabelFileServerName,
		AnnotationFileServerLastAct,
		LabelDevBoxName,
		LabelInferenceDeployment,
		LabelInferenceRole,
		AnnotationImageCategory,
		AnnotationImageFramework,
		AnnotationImageFrameworkVersion,
		AnnotationImageCUDA,
		AnnotationImagePython,
		AnnotationImageMinDriverVersion,
		AnnotationImageDisplayName,
		AnnotationImageDescription,
		LabelPodJob,
		LabelPodService,
		LabelPodRole,
		LabelPodRank,
		LabelPodReplica,
	}
	seen := make(map[string]bool, len(keys))
	for _, k := range keys {
		if !strings.Contains(k, ".scclabs.dev/") {
			t.Errorf("key %q does not belong to *.scclabs.dev/", k)
		}
		if seen[k] {
			t.Errorf("duplicate wellknown key %q", k)
		}
		seen[k] = true
	}
}
