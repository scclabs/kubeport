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
	"bytes"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/scclabs/kubeport/pkg/identity"
)

func TestKeygenMintsVerifiableKeyAndRejectsBadNamespace(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runKeygen([]string{"--user", "ci-bot", "--key-id", "gh", "--role", "workspace-member", "--namespaces", "team-a"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("runKeygen exit = %d, stderr = %s", code, stderr.String())
	}

	var secret string
	for line := range strings.SplitSeq(stderr.String(), "\n") {
		if after, ok := strings.CutPrefix(strings.TrimSpace(line), "# kp_sk_"); ok {
			secret = "kp_sk_" + after
		}
	}
	if len(secret) != len("kp_sk_")+48 {
		t.Fatalf("unexpected generated secret %q in stderr: %s", secret, stderr.String())
	}

	var keys []identity.Key
	if err := yaml.Unmarshal(stdout.Bytes(), &keys); err != nil || len(keys) != 1 {
		t.Fatalf("unmarshal keys yaml: %v (%s)", err, stdout.String())
	}
	store, err := identity.NewStore(keys, false)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	p, err := store.Authenticate(secret)
	if err != nil || p.QualifiedUser() != "ci-bot@gh" || !p.AllowsNamespace("team-a") {
		t.Fatalf("Authenticate minted key = (%+v, %v)", p, err)
	}

	// System namespace on non-admin key must fail validation.
	stdout.Reset()
	stderr.Reset()
	if bad := runKeygen([]string{"--user", "ci-bot", "--role", "workspace-member", "--namespaces", "kube-system"}, &stdout, &stderr); bad == 0 {
		t.Fatal("expected non-zero exit when non-admin key targets system namespace kube-system")
	}
}
