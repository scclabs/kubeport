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
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/hubapi"
	"github.com/scclabs/kubeport/cli/ui"
)

// NewSSHKeyCommand builds `kpctl sshkey`.
//
// The key is registered once against the hub and the workspace module injects
// it into every DevBox and AICoder in that tenant, on every cluster, so a user
// never re-uploads the same key per cluster.
func NewSSHKeyCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:     "sshkey",
		Aliases: []string{"sshkeys", "ssh"},
		Short:   "SSH public keys registered once and injected into every dev machine",
	}
	c.AddCommand(newSSHKeyAdd(a), newSSHKeyList(a), newSSHKeyRemove(a))
	return c
}

func newSSHKeyAdd(a *ui.Attributes) *cobra.Command {
	var (
		name    string
		owner   string
		keyFile string
	)
	c := &cobra.Command{
		Use:   "add [PUBLIC_KEY]",
		Short: "Register a public key for a workspace member",
		Long: "Register a public key under the current workspace. Read the key from the argument,\n" +
			"from -f FILE, or from stdin (typically ~/.ssh/id_ed25519.pub). The key is validated\n" +
			"before it is stored and your SSH login is the member name it is filed under.",
		Args: cobra.MaximumNArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			line, err := readKeyLine(args, keyFile)
			if err != nil {
				return err
			}
			cl, err := hubapi.NewClient(a)
			if err != nil {
				return err
			}
			if cl.Workspace == "" {
				return &ui.Error{Code: "NO_WORKSPACE", Message: "no workspace selected",
					Hint: "pass --workspace, set KP_WORKSPACE, or run `kpctl workspace use <name>`"}
			}
			if owner == "" {
				// The key is opaque, so only the hub can say whose it is.
				var me struct {
					Principal string `json:"principal"`
				}
				if err := cl.Get(cmd.Context(), "/api/v1/whoami", &me); err != nil {
					return err
				}
				owner = me.Principal
			}
			if owner == "" {
				return &ui.Error{Code: "NO_OWNER", Message: "cannot tell who owns the key",
					Hint: "pass --owner, or log in again so kpctl knows your member name"}
			}
			keyName := name
			if keyName == "" {
				keyName = defaultSSHKeyName(owner, line)
			}
			body := map[string]any{
				"name":      keyName,
				"workspace": cl.Workspace,
				"owner":     owner,
				"publicKey": line,
			}
			return createAndMaybeWait(a, cmd, cl, "/api/v1/sshkeys", body, "ssh key")
		}),
	}
	c.Flags().StringVar(&name, "name", "", "SSHKey resource name (default: derived from owner and key fingerprint)")
	c.Flags().StringVar(&owner, "owner", "", "WorkspaceMember.Name the key belongs to (default: you)")
	c.Flags().StringVarP(&keyFile, "file", "f", "", "read the public key from FILE (- for stdin)")
	return c
}

func defaultSSHKeyName(owner, keyLine string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(owner) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevDash = false
		case !prevDash && b.Len() > 0:
			b.WriteByte('-')
			prevDash = true
		}
		if b.Len() >= 40 {
			break
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		slug = "key"
	}
	sum := sha256.Sum256([]byte(keyLine))
	return slug + "-" + hex.EncodeToString(sum[:4])
}

// readKeyLine resolves the key from the argument, a file, or stdin.
//
// Accepting all three keeps `kpctl sshkey add`, `kpctl sshkey add -f
// ~/.ssh/id_ed25519.pub` and `cat ~/.ssh/id_ed25519.pub | kpctl sshkey add`
// working, which is what people try first.
func readKeyLine(args []string, keyFile string) (string, error) {
	var raw []byte
	var err error
	switch {
	case len(args) == 1:
		raw = []byte(args[0])
	case keyFile != "" && keyFile != "-":
		raw, err = os.ReadFile(keyFile) // #nosec G304 -- user-supplied key path
		if err != nil {
			return "", &ui.Error{Code: "READ_FAILED", Message: err.Error()}
		}
	default:
		raw, err = io.ReadAll(io.LimitReader(os.Stdin, 8<<10))
		if err != nil {
			return "", &ui.Error{Code: "READ_FAILED", Message: err.Error()}
		}
	}
	line := strings.TrimSpace(string(raw))
	if line == "" {
		return "", &ui.Error{Code: "EMPTY_KEY", Message: "no public key given",
			Hint: "pass the key, -f ~/.ssh/id_ed25519.pub, or pipe it on stdin"}
	}
	if strings.Contains(line, "\n") {
		return "", &ui.Error{Code: "MANY_KEYS", Message: "expected one public key line",
			Hint: "register keys one at a time"}
	}
	return line, nil
}

func newSSHKeyList(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List registered keys and their fingerprints",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := hubapi.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			if err := cl.Get(cmd.Context(), "/api/v1/sshkeys", &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

func newSSHKeyRemove(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "rm NAME",
		Short: "Revoke a registered key",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := hubapi.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			path := fmt.Sprintf("/api/v1/sshkeys/%s", url.PathEscape(args[0]))
			if err := cl.Delete(cmd.Context(), path, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}
