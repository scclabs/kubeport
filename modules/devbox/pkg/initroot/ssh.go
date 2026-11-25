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

package initroot

import (
	"context"
	"os"

	"github.com/scclabs/kubeport/modules/devbox/pkg/sshhost"
)

// SSHDir is where the controller mounts the per-DevBox host key Secret. It
// sits outside RunDirPrefix (/run/kp-devbox) on purpose: migrateSubmounts keeps
// that prefix out of the merged root, so a key mounted there would vanish after
// pivot_root.
const SSHDir = "/run/kp-devbox-ssh"

// DefaultSSHListen is the default built-in SSH server bind address.
const DefaultSSHListen = ":22"

// SSHOptions configures the built-in SSH server. A nil SSH in BootOptions
// disables it.
type SSHOptions struct {
	Listen             string
	HostKeyPath        string
	AuthorizedKeysPath string
	Shell              string
	Env                []string
	Serve              func(ctx context.Context, cfg *sshhost.Config) error
}

// Resolve populates default paths and environment.
func (o *SSHOptions) Resolve() {
	if o.Listen == "" {
		o.Listen = DefaultSSHListen
	}
	if o.HostKeyPath == "" {
		o.HostKeyPath = SSHDir + "/ssh_host_ed25519_key"
	}
	if o.AuthorizedKeysPath == "" {
		o.AuthorizedKeysPath = SSHDir + "/" + sshhost.SSHAuthorizedKeysFile
	}
	if o.Env == nil {
		o.Env = os.Environ()
	}
}

func startSSH(ctx context.Context, o *SSHOptions, logf LogFunc) {
	if o == nil {
		return
	}
	resolved := *o
	resolved.Resolve()
	serve := resolved.Serve
	if serve == nil {
		serve = sshhost.Serve
	}

	cfg := sshhost.Config{
		Addr:  resolved.Listen,
		Shell: resolved.Shell,
		Env:   resolved.Env,
		Logf:  logf,
	}
	if err := cfg.Load(resolved.HostKeyPath, resolved.AuthorizedKeysPath); err != nil {
		logf("Could not load SSH key material; the built-in server stays off", "err", err.Error())
		return
	}

	go func() {
		if err := serve(ctx, &cfg); err != nil {
			logf("SSH server stopped", "err", err.Error())
		}
	}()
}
