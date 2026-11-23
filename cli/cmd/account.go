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
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/ui"
	"github.com/scclabs/kubeport/pkg/identity"
)

// NewAccountCommand builds `kpctl account`.
//
// Accounts live in kp-apiserver's accounts file, which is a Secret the operator
// manages; there is no account API to call. What kpctl can do is the one step
// that must not leak: turning a password into a bcrypt hash without it
// appearing in a shell history, an argv list or a terminal scrollback.
func NewAccountCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:   "account",
		Short: "Prepare password logins for kp-apiserver's accounts file",
	}
	c.AddCommand(newAccountHash(a))
	return c
}

func newAccountHash(a *ui.Attributes) *cobra.Command {
	var name string
	c := &cobra.Command{
		Use:   "hash",
		Short: "Hash a password into the stanza an accounts file needs",
		Long: `Hash a password into the stanza an accounts file needs.

The password is read from stdin, never from argv: an argument is visible in
the process list and lands in shell history. Pipe it in, or let the command
prompt:

  kpctl account hash --name alice@acme < /run/secrets/alice

Paste the printed stanza into the Secret referenced by api.accountsSecret.`,
		Args: noArgs,
		RunE: newRunE(a, func(c *cobra.Command) error {
			if name == "" || !strings.Contains(name, "@") {
				return &ui.Error{
					Code:    "NAME_REQUIRED",
					Message: "--name must be the account login, name@tenant",
					Hint:    "the tenant part is what scopes the account's workspaces",
				}
			}
			password, err := readPassword(c.InOrStdin())
			if err != nil {
				return &ui.Error{Code: "PASSWORD_REQUIRED", Message: err.Error()}
			}
			hash, err := identity.HashPassword(password)
			if err != nil {
				return &ui.Error{
					Code:    "WEAK_PASSWORD",
					Message: err.Error(),
					Hint:    "use at least 8 characters; a generated passphrase is better",
				}
			}
			stanza := map[string]any{"name": strings.ToLower(name), "passwordHash": hash}
			if a.Output == "table" {
				_, _ = fmt.Fprintf(os.Stdout, "  - name: %s\n    passwordHash: %q\n", stanza["name"], hash)
				return nil
			}
			return emit(a, stanza)
		}),
	}
	c.Flags().StringVar(&name, "name", "", "account login, name@tenant (required)")
	return c
}

// readPassword takes the first line of stdin and trims the trailing newline a
// heredoc or `echo` adds. A trailing newline in a hash input is the difference
// between a working login and an unexplainable failure.
func readPassword(in io.Reader) (string, error) {
	r := bufio.NewReader(io.LimitReader(in, 4096))
	line, err := r.ReadString('\n')
	if err != nil && err != io.EOF {
		return "", err
	}
	password := strings.TrimRight(line, "\r\n")
	if password == "" {
		return "", fmt.Errorf("no password on stdin; pipe one in: kpctl account hash --name a@b < /run/secrets/x")
	}
	return password, nil
}
