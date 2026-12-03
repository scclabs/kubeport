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
	"crypto/rand"
	"encoding/hex"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"sigs.k8s.io/yaml"

	"github.com/scclabs/kubeport/cli/ui"
	"github.com/scclabs/kubeport/pkg/identity"
)

// keyPrefix marks kubeport static API keys so the gateway never mistakes
// them for JWTs.
const keyPrefix = "kp_sk_"

// newAuthKeygen generates a fresh API key offline and prints the keys.yaml
// entry (hash only) an admin appends to the kp-apiserver keys Secret. The
// gateway hot-reloads the Secret, so no restart or database is involved.
func newAuthKeygen(a *ui.Attributes) *cobra.Command {
	var (
		user, keyID, expires string
		namespaces, scopes   []string
		qps                  float64
		burst, maxStreams    int
	)
	c := &cobra.Command{
		Use:   "keygen",
		Short: "Generate a new API key and its keys.yaml entry (offline)",
		Long: `Generate a random API key locally and print the keys.yaml entry that
grants it. Only the SHA-256 hash goes into the entry; hand the plain key to
its owner once and never store it.

Examples:
  # External customer: single workspace namespace, expires with the contract, rate limited
  kpctl auth keygen --user acme-platform --key-id acme --namespaces acme \
    --expires-at 2027-12-31T00:00:00Z --qps 10 --max-streams 10

  # Read-only metrics datasource key (for external Grafana -> vmgw)
  kpctl auth keygen --user acme-metrics --key-id acme --namespaces acme \
    --scopes metrics:read --expires-at 2027-12-31T00:00:00Z

  # Internal platform / cluster admin
  kpctl auth keygen --user internal-platform --namespaces '*'

Append the printed entry under keys: in the Secret referenced by
api.keysSecret; kp-apiserver picks it up within seconds.`,
		Args: noArgs,
		RunE: newRunE(a, func(_ *cobra.Command) error {
			if strings.TrimSpace(user) == "" {
				return &ui.Error{Code: "BAD_ARGS", Message: "--user is required"}
			}
			if len(namespaces) == 0 {
				return &ui.Error{
					Code:    "BAD_ARGS",
					Message: "--namespaces is required",
					Hint:    "pass the tenant namespace(s), or '*' for a cluster admin",
				}
			}
			normScopes, err := identity.NormalizeScopes(scopes)
			if err != nil {
				return &ui.Error{Code: "BAD_ARGS", Message: "invalid --scopes: " + err.Error()}
			}
			entry := identity.Key{Principal: identity.Principal{
				User:       user,
				KeyID:      keyID,
				Namespaces: namespaces,
				Scopes:     normScopes,
			}}
			if qps > 0 || burst > 0 || maxStreams > 0 {
				entry.RateLimit = &identity.RateLimit{QPS: qps, Burst: burst, MaxStreams: maxStreams}
			}
			if expires != "" {
				at, err := parseExpiry(expires, time.Now())
				if err != nil {
					return &ui.Error{Code: "BAD_ARGS", Message: "invalid --expires-at: " + err.Error(), Hint: "use RFC 3339 (2027-01-01T00:00:00Z) or a duration (720h)"}
				}
				entry.ExpiresAt = &at
			}
			buf := make([]byte, 24)
			if _, err := rand.Read(buf); err != nil {
				return err
			}
			secret := keyPrefix + hex.EncodeToString(buf)
			entry.Hash = identity.HashToken(secret)

			snippet, err := yaml.Marshal([]identity.Key{entry})
			if err != nil {
				return err
			}
			return emit(a, map[string]any{
				"apiKey": secret,
				"entry":  entry,
				"yaml":   string(snippet),
			})
		}),
	}
	f := c.Flags()
	f.StringVar(&user, "user", "", "principal user recorded in audit annotations and logs")
	f.StringVar(&keyID, "key-id", "", "optional key/tenant tag appended as user@key-id")
	f.StringSliceVar(&namespaces, "namespaces", nil, "allowed namespaces (exact, 'prefix-*', or '*'); required")
	f.StringSliceVar(&scopes, "scopes", nil, "optional data-plane scope restrictions (e.g. metrics:read); blocks control-plane API access")
	f.StringVar(&expires, "expires-at", "", "expiry as RFC 3339 time or duration from now (e.g. 8760h)")
	f.Float64Var(&qps, "qps", 0, "per-key sustained request rate (0 uses the gateway default)")
	f.IntVar(&burst, "burst", 0, "per-key burst (0 uses the gateway default)")
	f.IntVar(&maxStreams, "max-streams", 0, "per-key concurrent watch/logs/exec streams (0 uses the gateway default)")
	return c
}

func parseExpiry(v string, now time.Time) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t.UTC(), nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return time.Time{}, err
	}
	return now.Add(d).UTC().Truncate(time.Second), nil
}
