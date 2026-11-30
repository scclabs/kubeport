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

	"github.com/scclabs/kubeport/cli/apiclient"
	"github.com/scclabs/kubeport/cli/ui"
)

// NewCapabilitiesCommand builds `kpctl capabilities`.
func NewCapabilitiesCommand(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:     "capabilities",
		Aliases: []string{"caps"},
		Short:   "Inspect installed operator modules, enabled features, and cluster defaults",
		Args:    noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			if err := cl.Get(cmd.Context(), "/v1/capabilities", &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}
