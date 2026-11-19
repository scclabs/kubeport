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

	"github.com/scclabs/kubeport/cli/hubapi"
	"github.com/scclabs/kubeport/cli/ui"
)

// NewStorageCommand builds `kpctl storage`.
func NewStorageCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:   "storage",
		Short: "Shared parallel storage, cloud disks, object mounts and file transfer",
	}
	c.AddCommand(
		simpleList(a, "sharedvolumes", "shared volumes", "List shared parallel volumes with capacity"),
		simpleList(a, "clouddisks", "cloud disks", "List cloud disks and their bindings"),
		simpleList(a, "objectmounts", "object mounts", "List object store mounts and cache sizes"),
		simpleList(a, "publicdatas", "public datasets", "List read-only public data pools"),
		fileTransfer(a),
	)
	return c
}

// simpleList is the shared shape for read-only inventory commands.
func simpleList(a *ui.Attributes, noun, _, desc string) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: desc,
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := hubapi.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			if err := cl.Get(cmd.Context(), "/api/v1/"+noun, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

func fileTransfer(a *ui.Attributes) *cobra.Command {
	var (
		upload   string
		download string
		to       string
		readOnly bool
	)
	c := &cobra.Command{
		Use:   "cp",
		Short: "Stream files to and from a workload through the gateway",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			if (upload == "") == (download == "") {
				return &ui.Error{
					Code:    "BAD_ARGS",
					Message: "exactly one of --upload or --download is required",
					Hint:    `use --upload ./local.tar --to devbox/box1:/opt/`,
				}
			}
			return &ui.Error{
				Code:    "NOT_IMPLEMENTED",
				Message: "file transfer lands with the gateway module port",
				Hint:    "track modules/gateway in the repository",
			}
		}),
	}
	c.Flags().StringVar(&upload, "upload", "", "local path to upload")
	c.Flags().StringVar(&download, "download", "", "remote path to download")
	c.Flags().StringVar(&to, "to", "", "target as kind/name:path")
	c.Flags().BoolVar(&readOnly, "read-only", false, "refuse overwriting remote content")
	return c
}

// NewCatalogCommand builds `kpctl catalog`.
func NewCatalogCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:     "catalog",
		Aliases: []string{"models", "datasets"},
		Short:   "Models, model versions, datasets and RL trajectory corpora",
	}
	c.AddCommand(
		simpleList(a, "models", "", "List model families"),
		simpleList(a, "datasets", "", "List datasets and RL trajectory corpora"),
	)
	return c
}
