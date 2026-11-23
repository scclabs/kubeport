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

package apiserver

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestUserStorePersistsAcrossRestartsInK8sSecret(t *testing.T) {
	client := fake.NewSimpleClientset()

	store1 := newUserStoreWithK8s(client, "kubeport-system", nil)
	store1.upsert(&UserRecord{
		ID:           "alice",
		Username:     "alice",
		DisplayName:  "Alice Zhang",
		Email:        "alice@example.com",
		Role:         UserRoleUser,
		Workspaces:   []string{"team-a"},
		PasswordHash: "$2a$10$examplehashvalueforalice12345678901234567890123456789",
	})
	store1.upsert(&UserRecord{
		ID:           "ops",
		Username:     "ops",
		Role:         UserRolePlatformAdmin,
		PasswordHash: "$2a$10$examplehashvalueforops1234567890123456789012345678901",
	})

	// Secret must exist in kubeport-system.
	sec, err := client.CoreV1().Secrets("kubeport-system").Get(context.Background(), ManagedUsersSecretName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("expected Secret %s to exist, got err: %v", ManagedUsersSecretName, err)
	}
	if len(sec.Data[managedUsersSecretKey]) == 0 {
		t.Fatal("expected users.json data inside Secret")
	}

	// Simulate kp-apiserver restart with a brand-new userStore against the same cluster.
	store2 := newUserStoreWithK8s(client, "kubeport-system", nil)
	list := store2.list(nil)
	if len(list) != 2 {
		t.Fatalf("after restart got %d users, want 2", len(list))
	}
	alice, ok := store2.get("alice")
	if !ok {
		t.Fatal("expected alice to survive restart")
	}
	if alice.DisplayName != "Alice Zhang" || len(alice.Workspaces) != 1 || alice.Workspaces[0] != "team-a" {
		t.Fatalf("unexpected restored alice record: %+v", alice)
	}
	if alice.PasswordHash == "" {
		t.Fatal("expected passwordHash to be restored for login after restart")
	}
	// HTTP JSON marshaling of UserRecord must still omit passwordHash.
	httpJSON, err := json.Marshal(alice)
	if err != nil {
		t.Fatalf("marshal UserRecord: %v", err)
	}
	if strings.Contains(string(httpJSON), "passwordHash") || strings.Contains(string(httpJSON), "$2a$") {
		t.Fatalf("HTTP JSON leaked passwordHash: %s", httpJSON)
	}

	// Deleting a user must persist to the Secret so a subsequent restart does not resurrect it.
	store2.delete("ops")
	store3 := newUserStoreWithK8s(client, "kubeport-system", nil)
	if _, exists := store3.get("ops"); exists {
		t.Fatal("deleted user ops should not reappear after restart")
	}
	if len(store3.list(nil)) != 1 {
		t.Fatalf("expected 1 user after delete + restart, got %d", len(store3.list(nil)))
	}
}
