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
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/apiclient"
	"github.com/scclabs/kubeport/cli/ui"
)

// NewApplyCommand builds `kpctl apply -f <path|->`.
func NewApplyCommand(a *ui.Attributes) *cobra.Command {
	var files []string
	c := &cobra.Command{
		Use:   "apply",
		Short: "Server-side apply one or more Kubernetes YAML/JSON manifests",
		Long: `Submit single- or multi-document YAML/JSON manifests to kp-apiserver's
universal Server-Side Apply endpoint (/v1/apply or /v1/namespaces/{ns}/apply).`,
		Args: noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			if len(files) == 0 {
				return &ui.Error{
					Code:    "MISSING_FILE",
					Message: "-f / --file is required",
					Hint:    "pass `-f manifest.yaml` or `-f -` for stdin",
				}
			}
			var combined []byte
			for _, fpath := range files {
				var chunk []byte
				var err error
				if fpath == "-" {
					chunk, err = io.ReadAll(io.LimitReader(cmd.InOrStdin(), 16<<20))
				} else {
					chunk, err = os.ReadFile(fpath)
				}
				if err != nil {
					return &ui.Error{Code: "READ_FAILED", Message: fmt.Sprintf("read %s: %v", fpath, err)}
				}
				if len(combined) > 0 && !strings.HasSuffix(string(combined), "\n") {
					combined = append(combined, '\n')
				}
				if len(combined) > 0 {
					combined = append(combined, []byte("---\n")...)
				}
				combined = append(combined, chunk...)
			}

			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			reqPath := "/v1/apply"
			if cl.TargetNamespace() != "" {
				reqPath = cl.NamespacedPath(true, "apply")
			}

			var out map[string]any
			if err := cl.DoRaw(cmd.Context(), http.MethodPost, reqPath, combined, "application/yaml", &out); err != nil {
				return err
			}
			if a.Wait {
				waited, err := waitAppliedObjects(cmd.Context(), cl, a.Timeout.Duration, out)
				if err != nil {
					return err
				}
				if waited != nil {
					out = waited
				}
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringSliceVarP(&files, "file", "f", nil, "manifest file path or - for stdin (required)")
	_ = c.MarkFlagRequired("file")
	return c
}

func waitAppliedObjects(ctx context.Context, cl *apiclient.Client, timeout time.Duration, applied map[string]any) (map[string]any, error) {
	items, _ := applied["items"].([]any)
	if len(items) == 0 {
		// Single object response or unrecognized shape.
		if meta, ok := applied["metadata"].(map[string]any); ok {
			items = []any{applied}
			_ = meta
		} else {
			return applied, nil
		}
	}
	deadline := time.Now().Add(timeout)
	if timeout <= 0 {
		deadline = time.Now().Add(ui.DefaultWaitTimeout)
	}
	cat := fetchKindCatalog(ctx, cl)
	results := make([]any, len(items))
	copy(results, items)

	for {
		allDone := true
		for i, raw := range results {
			obj, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			phase := extractPhase(obj)
			if isSuccessPhase(phase) {
				continue
			}
			if isFailurePhase(phase) {
				return nil, &ui.Error{
					Code:    "APPLY_WAIT_FAILED",
					Message: fmt.Sprintf("object reached terminal failure phase %q", phase),
				}
			}
			kindStr, _ := obj["kind"].(string)
			meta, _ := obj["metadata"].(map[string]any)
			name, _ := meta["name"].(string)
			ns, _ := meta["namespace"].(string)
			if kindStr == "" || name == "" {
				continue
			}
			k, found := cat.Lookup(kindStr)
			if !found {
				continue
			}
			path := "/v1/" + k.Plural + "/" + name
			if k.Namespaced {
				if ns == "" {
					ns = cl.TargetNamespace()
				}
				if ns != "" {
					path = "/v1/namespaces/" + ns + "/" + k.Plural + "/" + name
				}
			}
			var latest map[string]any
			if err := cl.Get(ctx, path, &latest); err == nil && latest != nil {
				results[i] = latest
				phase = extractPhase(latest)
				if isFailurePhase(phase) {
					return nil, &ui.Error{
						Code:    "APPLY_WAIT_FAILED",
						Message: fmt.Sprintf("%s %s entered phase %q", k.Kind, name, phase),
					}
				}
				if !isSuccessPhase(phase) {
					allDone = false
				}
			} else {
				allDone = false
			}
		}
		if allDone {
			if _, hasItems := applied["items"]; !hasItems && len(results) == 1 {
				if single, ok := results[0].(map[string]any); ok {
					return single, nil
				}
			}
			out := map[string]any{"items": results}
			return out, nil
		}
		if time.Now().After(deadline) {
			return nil, &ui.Error{
				Code:      "WAIT_TIMEOUT",
				Message:   "timed out waiting for applied resources to become ready",
				Retryable: true,
			}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(1500 * time.Millisecond):
		}
	}
}

func extractPhase(obj map[string]any) string {
	st, _ := obj["status"].(map[string]any)
	if st == nil {
		return ""
	}
	for _, key := range []string{"phase", "state"} {
		if s, _ := st[key].(string); s != "" {
			return s
		}
	}
	return ""
}

func isSuccessPhase(phase string) bool {
	switch strings.ToLower(phase) {
	case "running", "ready", "succeeded", "bound", "active", "available":
		return true
	default:
		return false
	}
}

func isFailurePhase(phase string) bool {
	switch strings.ToLower(phase) {
	case "failed", "error", "crashloopbackoff":
		return true
	default:
		return false
	}
}
