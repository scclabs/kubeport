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
	"context"
	"net/url"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/apiclient"
	"github.com/scclabs/kubeport/cli/ui"
)

// NewImageCommand builds `kpctl image`.
func NewImageCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:   "image",
		Short: "Image catalogue, controlled builds, snapshots and cross-region sync",
	}
	c.AddCommand(
		newImageList(a),
		newImageBuild(a),
		newImageCommit(a),
		newImageImport(a),
		newImageInspect(a),
	)
	return c
}

func newImageList(a *ui.Attributes) *cobra.Command {
	var scope string
	c := &cobra.Command{
		Use:   "list",
		Short: "List catalogue images usable in a scope",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			path := "/api/v1/clusterimages"
			if scope != "" {
				path += "?scope=" + url.QueryEscape(scope)
			}
			if err := cl.Get(cmd.Context(), path, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringVar(&scope, "scope", "", "filter by workload scope: devbox|train|infer|rl|sandbox")
	return c
}

func newImageBuild(a *ui.Attributes) *cobra.Command {
	var (
		name     string
		file     string
		buildCtx string
		base     string
	)
	c := &cobra.Command{
		Use:   "build TARGET_IMAGE",
		Short: "Run a BuildKit build inside the tenant build namespace",
		Args:  cobra.ExactArgs(1),
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			buildName := name
			if buildName == "" {
				buildName = randomResourceName("build")
			}
			body := map[string]any{
				"name":         buildName,
				"targetImage":  args0(cmd),
				"mode":         "BuildKit",
				"baseImage":    base,
				"buildContext": map[string]string{"type": "Git", "gitURL": buildCtx, "dockerfile": file},
			}
			if cl.Workspace != "" {
				body["workspace"] = cl.Workspace
			}
			return createAndMaybeWait(a, cmd, cl, "/api/v1/imagebuilds", body, "image build")
		}),
	}
	c.Flags().StringVar(&name, "name", "", "ImageBuild object name (auto-generated when omitted)")
	c.Flags().StringVarP(&file, "file", "f", "Dockerfile", "build file path in the context")
	c.Flags().StringVar(&buildCtx, "context", "", "git URL of the build context")
	c.Flags().StringVar(&base, "base", "", "base image")
	return c
}

func newImageCommit(a *ui.Attributes) *cobra.Command {
	var (
		name   string
		target string
	)
	c := &cobra.Command{
		Use:   "commit DEVBOX",
		Short: "Export a devbox system disk as an image",
		Args:  cobra.ExactArgs(1),
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			commitName := name
			if commitName == "" {
				commitName = randomResourceName("commit")
			}
			body := map[string]any{
				"name":        commitName,
				"targetImage": target,
				"mode":        "Snapshot",
				"sourceRef":   args0(cmd),
			}
			if cl.Workspace != "" {
				body["workspace"] = cl.Workspace
			}
			return createAndMaybeWait(a, cmd, cl, "/api/v1/imagebuilds", body, "snapshot export")
		}),
	}
	c.Flags().StringVar(&name, "name", "", "ImageBuild object name (auto-generated when omitted)")
	c.Flags().StringVar(&target, "target", "", "destination image reference")
	return c
}

func newImageImport(a *ui.Attributes) *cobra.Command {
	var (
		name     string
		registry string
	)
	c := &cobra.Command{
		Use:   "import SOURCE_IMAGE",
		Short: "Mirror an external image into the cluster registry",
		Args:  cobra.ExactArgs(1),
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			importName := name
			if importName == "" {
				importName = randomResourceName("import")
			}
			body := map[string]any{
				"name":        importName,
				"mode":        "Import",
				"baseImage":   args0(cmd),
				"targetImage": args0(cmd),
				"registry":    registry,
			}
			if cl.Workspace != "" {
				body["workspace"] = cl.Workspace
			}
			return createAndMaybeWait(a, cmd, cl, "/api/v1/imagebuilds", body, "image import")
		}),
	}
	c.Flags().StringVar(&name, "name", "", "ImageBuild object name (auto-generated when omitted)")
	c.Flags().StringVar(&registry, "registry", "", "destination ImageRegistry")
	return c
}

func newImageInspect(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "inspect IMAGE",
		Short: "Static inspection: digest, size, scopes and warm coverage",
		Args:  cobra.ExactArgs(1),
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			if err := cl.Get(cmd.Context(), "/api/v1/clusterimages/"+url.PathEscape(args0(cmd)), &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

func args0(cmd *cobra.Command) string {
	args := cmd.Flags().Args()
	if len(args) == 0 {
		return ""
	}
	return args[0]
}

// createAndMaybeWait posts a create request and, with --wait, polls the
// returned object until its phase is terminal (or ready for long-lived kinds).
func createAndMaybeWait(a *ui.Attributes, cmd *cobra.Command, cl *apiclient.Client, path string, body map[string]any, what string) error {
	var created map[string]any
	if err := cl.Post(cmd.Context(), path, body, &created); err != nil {
		return err
	}
	if !a.Wait {
		return emit(a, created)
	}
	name := objectName(created)
	self, _ := created["selfURL"].(string)
	if self == "" && name != "" {
		self = path + "/" + url.PathEscape(name)
	}
	if self == "" {
		return emit(a, created)
	}
	waitUntilTerminalOnly := path == "/api/v1/imagebuilds" || path == "/api/v1/benchmarksuites"
	state, err := waitFor(cmd.Context(), a.Timeout.Duration, what+" "+name, func(ctx context.Context) (bool, any, error) {
		var cur map[string]any
		if err := cl.Get(ctx, self, &cur); err != nil {
			return false, nil, err
		}
		switch objectPhase(cur) {
		case "Succeeded", "Failed", "Canceled":
			return true, cur, nil
		case "Running", "Ready", "Bound":
			if !waitUntilTerminalOnly {
				return true, cur, nil
			}
		}
		return false, cur, nil
	})
	if err != nil {
		return err
	}
	return emit(a, state)
}

func objectName(obj map[string]any) string {
	if meta, ok := obj["metadata"].(map[string]any); ok {
		if n, ok := meta["name"].(string); ok && n != "" {
			return n
		}
	}
	n, _ := obj["name"].(string)
	return n
}

func objectPhase(obj map[string]any) string {
	if status, ok := obj["status"].(map[string]any); ok {
		if p, ok := status["phase"].(string); ok && p != "" {
			return p
		}
	}
	p, _ := obj["phase"].(string)
	return p
}
