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

package cmd

import (
	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/ui"
	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
)

// NewModelCommand builds `kpctl model` commands.
func NewModelCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:   "model",
		Short: "List model artifacts, warm ModelCache entries, and export PVC checkpoints",
	}
	c.AddCommand(
		newSimpleListCmd(a, "List ModelArtifacts and ModelCache warmup states", "models"),
		newSimpleGetCmd[any](a, "Get ModelView or ModelExport status", "models"),
		newModelCache(a),
		newModelExport(a),
		newSimpleDeleteCmd(a, "Delete a ModelCache or ModelExport", "models"),
	)
	return c
}

func newModelCache(a *ui.Attributes) *cobra.Command {
	var strategy, cachePool, pvcName string
	var enableP2P bool
	var ttlHours int
	c := &cobra.Command{
		Use:   "cache NAME",
		Short: "Trigger or update cluster ModelCache warmup for an artifact",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := requireNSClient(a)
			if err != nil {
				return err
			}
			req := domainv1.ModelCacheRequest{
				Strategy:            strategy,
				EnableP2P:           enableP2P,
				TTLHoursAfterUnused: ttlHours,
				CachePoolName:       cachePool,
				PVCName:             pvcName,
			}
			var out domainv1.ModelView
			if err := cl.Post(cmd.Context(), cl.NamespacedPath(true, "models", args[0])+":cache", req, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringVar(&strategy, "strategy", "SharedFilesystem", "cache strategy: SharedFilesystem|NodeLocalNVMe|ImageVolume")
	c.Flags().BoolVar(&enableP2P, "p2p", false, "enable Dragonfly P2P weight distribution")
	c.Flags().IntVar(&ttlHours, "ttl-hours", 0, "optional unused eviction TTL in hours")
	c.Flags().StringVar(&cachePool, "cache-pool", "", "optional shared filesystem cache pool")
	c.Flags().StringVar(&pvcName, "pvc-name", "", "optional target CAS PVC name")
	return c
}

func newModelExport(a *ui.Attributes) *cobra.Command {
	var name, volume, subPath, target, artifactType, stage string
	c := &cobra.Command{
		Use:   "export",
		Short: "Export model weights or checkpoints from an active PVC into ModelHub",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := requireNSClient(a)
			if err != nil {
				return err
			}
			req := domainv1.ModelExportRequest{
				Name:           name,
				SourceVolume:   volume,
				SubPath:        subPath,
				TargetArtifact: target,
				ArtifactType:   artifactType,
				InitialStage:   stage,
			}
			var out domainv1.ModelExportView
			if err := cl.Post(cmd.Context(), cl.NamespacedPath(true, "models:export"), req, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringVar(&name, "name", "", "optional ModelExport CR name")
	c.Flags().StringVar(&volume, "volume", "", "source active PVC volume name (required)")
	c.Flags().StringVar(&subPath, "sub-path", "", "optional directory subpath inside volume")
	c.Flags().StringVar(&target, "target", "", "target repository:versionTag (required)")
	c.Flags().StringVar(&artifactType, "artifact-type", "", "FullWeight|LoRAAdapter|DraftModel")
	c.Flags().StringVar(&stage, "stage", "", "Staging|Verified|Production")
	_ = c.MarkFlagRequired("volume")
	_ = c.MarkFlagRequired("target")
	return c
}
