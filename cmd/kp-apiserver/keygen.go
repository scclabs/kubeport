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

package main

import (
	"crypto/rand"
	"encoding/hex"
	"flag"
	"io"
	"strings"

	"sigs.k8s.io/yaml"

	"github.com/scclabs/kubeport/pkg/identity"
)

// runKeygen implements `kp-apiserver keygen`, minting a high-entropy static
// Bearer API key and its pre-hashed keys.yaml entry without external tools.
func runKeygen(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		user       = fs.String("user", "", "required principal username (e.g. platform-ci)")
		keyID      = fs.String("key-id", "default", "key identifier tag")
		role       = fs.String("role", "", "optional role (cluster-admin | workspace-admin | workspace-member | workspace-viewer)")
		namespaces = fs.String("namespaces", "", "required comma-separated allowed namespaces (use * for cluster-admin)")
		scopes     = fs.String("scopes", "", "optional comma-separated data-plane scopes (e.g. metrics:read)")
		qps        = fs.Float64("qps", 0, "optional per-key sustained QPS override")
		burst      = fs.Int("burst", 0, "optional per-key burst override")
		maxStreams = fs.Int("max-streams", 0, "optional per-key max concurrent streams override")
	)
	if err := fs.Parse(args); err != nil {
		return 2
	}

	u := strings.TrimSpace(*user)
	if u == "" {
		_, _ = io.WriteString(stderr, "keygen: --user is required\n")
		return 2
	}
	nsList := splitCSV(*namespaces)
	if len(nsList) == 0 {
		_, _ = io.WriteString(stderr, "keygen: --namespaces is required (e.g. --namespaces team-a or --namespaces '*')\n")
		return 2
	}

	rawBytes := make([]byte, 24)
	if _, err := rand.Read(rawBytes); err != nil {
		_, _ = io.WriteString(stderr, "keygen: read crypto/rand: "+err.Error()+"\n")
		return 1
	}
	secret := "kp_sk_" + hex.EncodeToString(rawBytes)
	keyEntry := identity.Key{
		Principal: identity.Principal{
			User:       u,
			KeyID:      strings.TrimSpace(*keyID),
			Role:       identity.Role(strings.TrimSpace(*role)),
			Namespaces: nsList,
			Scopes:     splitCSV(*scopes),
		},
		Hash: identity.HashToken(secret),
	}
	if *qps > 0 || *burst > 0 || *maxStreams > 0 {
		keyEntry.RateLimit = &identity.RateLimit{
			QPS:        *qps,
			Burst:      *burst,
			MaxStreams: *maxStreams,
		}
	}

	if _, err := identity.NewStore([]identity.Key{keyEntry}, false); err != nil {
		_, _ = io.WriteString(stderr, "keygen: invalid key specification: "+err.Error()+"\n")
		return 2
	}

	snippet, err := yaml.Marshal([]identity.Key{keyEntry})
	if err != nil {
		_, _ = io.WriteString(stderr, "keygen: marshal yaml: "+err.Error()+"\n")
		return 1
	}

	_, _ = io.WriteString(stderr, "# One-time Bearer token (save now; only SHA-256 hash is stored in keys.yaml):\n# "+secret+"\n")
	_, _ = stdout.Write(snippet)
	return 0
}
