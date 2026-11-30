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
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/ui"
	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
)

// NewImageCommand builds `kpctl image` commands.
func NewImageCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:   "image",
		Short: "Build OCI images in-cluster with BuildKit and inspect build status/logs",
	}
	c.AddCommand(
		newImageBuild(a),
		newSimpleListCmd(a, "List ImageBuilds in the namespace", "imagebuilds"),
		newSimpleGetCmd[any](a, "Get ImageBuild status", "imagebuilds"),
		newSimpleDeleteCmd(a, "Delete an ImageBuild", "imagebuilds"),
		newImageLogs(a),
	)
	return c
}

func newImageBuild(a *ui.Attributes) *cobra.Command {
	var outputImg, registry, credsSecret, dockerfilePath, gitURL, gitRev, gitContext, baseImage, script string
	var prewarm bool
	c := &cobra.Command{
		Use:   "build NAME",
		Short: "Submit an in-cluster ImageBuild",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := requireNSClient(a)
			if err != nil {
				return err
			}
			req := domainv1.ImageBuildCreateRequest{
				Name:                 args[0],
				OutputImage:          outputImg,
				Registry:             registry,
				CredentialsSecretRef: credsSecret,
				BaseImage:            baseImage,
				Script:               script,
				Prewarm:              prewarm,
			}
			if dockerfilePath != "" {
				raw, err := os.ReadFile(dockerfilePath)
				if err != nil {
					return &ui.Error{Code: "READ_FAILED", Message: fmt.Sprintf("read dockerfile %s: %v", dockerfilePath, err)}
				}
				req.Dockerfile = string(raw)
			}
			if gitURL != "" {
				req.Git = &domainv1.ImageBuildGitSource{
					URL:         gitURL,
					Revision:    gitRev,
					ContextPath: gitContext,
				}
			}
			var out domainv1.ImageBuildView
			if err := cl.Post(cmd.Context(), cl.NamespacedPath(true, "imagebuilds"), req, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringVar(&outputImg, "output", "", "output OCI image repository:tag (required)")
	c.Flags().StringVar(&registry, "registry", "", "optional OCI registry host override")
	c.Flags().StringVar(&credsSecret, "credentials-secret", "", "optional push credentials Secret name")
	c.Flags().StringVarP(&dockerfilePath, "dockerfile", "f", "", "path to Dockerfile")
	c.Flags().StringVar(&gitURL, "git", "", "Git repository URL")
	c.Flags().StringVar(&gitRev, "revision", "", "Git branch, tag, or commit")
	c.Flags().StringVar(&gitContext, "context-path", "", "Git build context subdirectory")
	c.Flags().StringVar(&baseImage, "base-image", "", "base image for Dockerfile-less script build")
	c.Flags().StringVar(&script, "script", "", "inline shell build script for --base-image")
	c.Flags().BoolVar(&prewarm, "prewarm", false, "automatically create ImagePrewarm on build success")
	_ = c.MarkFlagRequired("output")
	return c
}

func newImageLogs(a *ui.Attributes) *cobra.Command {
	var tail int
	var follow bool
	c := &cobra.Command{
		Use:   "logs NAME",
		Short: "Stream logs from an ImageBuild pod",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			return streamResourceLogs(cmd, a, "imagebuilds", args[0], "", tail, follow, false, 0, false)
		}),
	}
	c.Flags().IntVar(&tail, "tail", 200, "trailing log lines")
	c.Flags().BoolVarP(&follow, "follow", "f", false, "follow log stream")
	return c
}
