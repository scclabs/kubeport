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

package kubeutil

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	storagev1alpha1 "github.com/scclabs/kubeport/apis/storage/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
)

// ValidateWorkspaceNamespace enforces that a namespaced object whose spec names
// a workspace lives in that workspace's namespace.
func ValidateWorkspaceNamespace(obj client.Object, specWorkspace string) error {
	if obj == nil || specWorkspace == "" {
		return nil
	}
	wantNS := wellknown.WorkspaceNamespace(specWorkspace)
	if obj.GetNamespace() != wantNS {
		return fmt.Errorf("spec.workspace %q requires namespace %q, got %q", specWorkspace, wantNS, obj.GetNamespace())
	}
	return nil
}

// ResolveSharedVolume loads the named SharedVolume cluster CRD and validates
// that workspace is authorized by spec.allowedWorkspaces.
func ResolveSharedVolume(ctx context.Context, c client.Client, name, workspace string) (*storagev1alpha1.SharedVolume, error) {
	if name == "" {
		return nil, nil
	}
	var sv storagev1alpha1.SharedVolume
	if err := c.Get(ctx, client.ObjectKey{Name: name}, &sv); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("sharedVolume %q not found", name)
		}
		return nil, fmt.Errorf("get sharedVolume %q: %w", name, err)
	}
	if len(sv.Spec.AllowedWorkspaces) > 0 && !slices.Contains(sv.Spec.AllowedWorkspaces, workspace) {
		return nil, fmt.Errorf("workspace %q is not allowed to mount sharedVolume %q", workspace, name)
	}
	return &sv, nil
}

// EffectiveSharedVolumeMount merges cluster-wide SharedVolume defaults and
// security constraints (readOnly, subPathTemplate, mountPath) onto a workload
// volume mount request.
func EffectiveSharedVolumeMount(sv *storagev1alpha1.SharedVolume, workspace, volName, mountPath, subPath string, readOnly bool) (effMountPath, effSubPath string, effReadOnly bool) {
	effReadOnly = readOnly || (sv != nil && sv.Spec.ReadOnly)
	effMountPath = mountPath
	if effMountPath == "" {
		if sv != nil && sv.Spec.MountPath != "" {
			effMountPath = sv.Spec.MountPath
		} else {
			effMountPath = "/mnt/" + volName
		}
	}
	effSubPath = subPath
	if sv != nil && sv.Spec.SubPathTemplate != "" {
		tpl := strings.ReplaceAll(sv.Spec.SubPathTemplate, "{workspace}", wellknown.SanitizeName(workspace))
		tpl = strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(tpl, "\\", "/")), "/")
		if tpl != "" && tpl != "." {
			if subPath != "" {
				cleaned := strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(subPath, "\\", "/")), "/")
				if cleaned != "" && cleaned != "." {
					effSubPath = path.Join(tpl, cleaned)
				} else {
					effSubPath = tpl
				}
			} else {
				effSubPath = tpl
			}
		}
	}
	return effMountPath, effSubPath, effReadOnly
}
