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

package tenancy

import (
	"encoding/base64"
	"encoding/binary"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

// wire builds a real ed25519 public key body: the length-prefixed type
// followed by a length-prefixed 32-byte ed25519 public key.
func wire(keyType string) string {
	seed := strings.Repeat("\x01", 32)
	body := make([]byte, 4+len(keyType)+4+32)
	binary.BigEndian.PutUint32(body[:4], uint32(len(keyType)))
	copy(body[4:], keyType)
	off := 4 + len(keyType)
	binary.BigEndian.PutUint32(body[off:off+4], 32)
	copy(body[off+4:], seed)
	return base64.StdEncoding.EncodeToString(body)
}

func TestParseSSHKey(t *testing.T) {
	line := "ssh-ed25519 " + wire("ssh-ed25519") + " alice@laptop"
	kt, blob, comment, err := ParseSSHKey(line)
	if err != nil {
		t.Fatalf("ParseSSHKey: %v", err)
	}
	if kt != "ssh-ed25519" {
		t.Fatalf("type = %q", kt)
	}
	if len(blob) == 0 {
		t.Fatal("blob is empty")
	}
	if comment != "alice@laptop" {
		t.Fatalf("comment = %q", comment)
	}
	if fp := Fingerprint(blob); !strings.HasPrefix(fp, "SHA256:") || strings.Contains(fp, "=") {
		t.Fatalf("fingerprint = %q, want unpadded SHA256:", fp)
	}
}

func TestParseSSHKeyRejectsBadInput(t *testing.T) {
	cases := map[string]string{
		"missing body":   "ssh-ed25519",
		"unknown type":   "ssh-dss " + wire("ssh-dss"),
		"not base64":     "ssh-rsa !!!notbase64!!!",
		"type mismatch":  "ssh-rsa " + wire("ssh-ed25519"),
		"truncated body": "ssh-rsa " + base64.StdEncoding.EncodeToString([]byte{0, 0}),
	}
	for name, line := range cases {
		if _, _, _, err := ParseSSHKey(line); err == nil {
			t.Errorf("%s: accepted %q", name, line)
		}
	}
}

func TestKeyLinesCollectsAllValidNamespaceSSHKeys(t *testing.T) {
	ws := testWorkspace()
	canonED := "ssh-ed25519 " + wire("ssh-ed25519")
	canonAlice := "ssh-ed25519 " + base64.StdEncoding.EncodeToString(func() []byte {
		kt := "ssh-ed25519"
		b := make([]byte, 4+len(kt)+4+32)
		binary.BigEndian.PutUint32(b[:4], uint32(len(kt)))
		copy(b[4:], kt)
		off := 4 + len(kt)
		binary.BigEndian.PutUint32(b[off:off+4], 32)
		copy(b[off+4:], strings.Repeat("\x02", 32))
		return b
	}())
	keys := []workspacev1alpha1.SSHKey{
		{ObjectMeta: metav1.ObjectMeta{Name: "lisi"}, Spec: workspacev1alpha1.SSHKeySpec{Owner: "lisi", PublicKey: canonED + " lisi@laptop"}},
		{ObjectMeta: metav1.ObjectMeta{Name: "alice"}, Spec: workspacev1alpha1.SSHKeySpec{Owner: "alice", PublicKey: canonAlice + " alice@laptop"}},
		// The same key spelled with extra whitespace must not be duplicated.
		{ObjectMeta: metav1.ObjectMeta{Name: "dup"}, Spec: workspacev1alpha1.SSHKeySpec{Owner: "lisi", PublicKey: "ssh-ed25519   " + wire("ssh-ed25519") + "   lisi@laptop"}},
		// Invalid keys are dropped silently.
		{ObjectMeta: metav1.ObjectMeta{Name: "bad"}, Spec: workspacev1alpha1.SSHKeySpec{Owner: "bad", PublicKey: `command="/bin/id" ` + canonED}},
	}
	got := KeyLines(ws, keys)
	if len(got) != 2 {
		t.Fatalf("KeyLines() = %v, want 2 deduplicated valid keys", got)
	}
	if got[0] != canonED || got[1] != canonAlice {
		t.Fatalf("KeyLines() = %v, want [%q, %q]", got, canonED, canonAlice)
	}
}

func TestAuthorizedKeysSecretCarriesRegisteredKeys(t *testing.T) {
	canonical := "ssh-ed25519 " + wire("ssh-ed25519")
	sec := AuthorizedKeysSecret(testWorkspace(), "acme", []workspacev1alpha1.SSHKey{
		{Spec: workspacev1alpha1.SSHKeySpec{Owner: "lisi", PublicKey: canonical + " lisi@laptop"}},
	})
	body := sec.StringData["authorized_keys"]
	if !strings.Contains(body, canonical) {
		t.Fatalf("authorized_keys missing %q:\n%s", canonical, body)
	}
}
