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
	"log/slog"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

const (
	// DefaultStateNamespace is the default namespace for kp-apiserver's
	// cluster-backed state Secrets (e.g. managed users).
	DefaultStateNamespace = "kubeport-system"
	// ManagedUsersSecretName is the Kubernetes Secret that persists managed
	// users across kp-apiserver restarts and replicas without an external DB.
	ManagedUsersSecretName = "kp-managed-users"
	managedUsersSecretKey  = "users.json"
)

// storedUserRecord is the on-Secret JSON representation of a UserRecord.
// Unlike UserRecord (which hides PasswordHash via `json:"-"` on HTTP APIs),
// storedUserRecord preserves bcrypt passwordHash inside the Kubernetes Secret.
type storedUserRecord struct {
	ID           string    `json:"id"`
	Username     string    `json:"username"`
	DisplayName  string    `json:"displayName,omitempty"`
	Email        string    `json:"email,omitempty"`
	Role         string    `json:"role"`
	Workspaces   []string  `json:"workspaces,omitempty"`
	Clusters     []string  `json:"clusters,omitempty"`
	Groups       []string  `json:"groups,omitempty"`
	Disabled     bool      `json:"disabled,omitempty"`
	PasswordHash string    `json:"passwordHash,omitempty"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

func toStoredUser(u *UserRecord) storedUserRecord {
	return storedUserRecord{
		ID:           u.ID,
		Username:     u.Username,
		DisplayName:  u.DisplayName,
		Email:        u.Email,
		Role:         u.Role,
		Workspaces:   append([]string(nil), u.Workspaces...),
		Clusters:     append([]string(nil), u.Clusters...),
		Groups:       append([]string(nil), u.Groups...),
		Disabled:     u.Disabled,
		PasswordHash: u.PasswordHash,
		CreatedAt:    u.CreatedAt,
		UpdatedAt:    u.UpdatedAt,
	}
}

func fromStoredUser(r *storedUserRecord) *UserRecord {
	id := strings.ToLower(strings.TrimSpace(r.ID))
	username := strings.ToLower(strings.TrimSpace(r.Username))
	if id == "" {
		id = username
	}
	if username == "" {
		username = id
	}
	return &UserRecord{
		ID:           id,
		Username:     username,
		DisplayName:  r.DisplayName,
		Email:        r.Email,
		Role:         r.Role,
		Workspaces:   append([]string(nil), r.Workspaces...),
		Clusters:     append([]string(nil), r.Clusters...),
		Groups:       append([]string(nil), r.Groups...),
		Disabled:     r.Disabled,
		PasswordHash: r.PasswordHash,
		CreatedAt:    r.CreatedAt,
		UpdatedAt:    r.UpdatedAt,
	}
}

func newUserStoreWithK8s(client kubernetes.Interface, namespace string, log *slog.Logger) *userStore {
	if strings.TrimSpace(namespace) == "" {
		namespace = DefaultStateNamespace
	}
	if log == nil {
		log = slog.Default()
	}
	st := &userStore{
		items:     map[string]*UserRecord{},
		k8s:       client,
		namespace: namespace,
		log:       log,
	}
	if client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := st.loadFromSecret(ctx); err != nil {
			log.Warn("users: unable to load managed users from Kubernetes Secret; starting with empty store",
				"namespace", namespace, "secret", ManagedUsersSecretName, "err", err)
		}
	}
	return st
}

func (s *userStore) loadFromSecret(ctx context.Context) error {
	if s.k8s == nil {
		return nil
	}
	sec, err := s.k8s.CoreV1().Secrets(s.namespace).Get(ctx, ManagedUsersSecretName, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return err
	}
	raw := sec.Data[managedUsersSecretKey]
	if len(raw) == 0 {
		return nil
	}
	var records []storedUserRecord
	if err := json.Unmarshal(raw, &records); err != nil {
		return err
	}
	loaded := make(map[string]*UserRecord, len(records))
	for i := range records {
		u := fromStoredUser(&records[i])
		if u.ID == "" {
			continue
		}
		loaded[u.ID] = u
	}
	s.mu.Lock()
	s.items = loaded
	s.lastSync = time.Now()
	s.mu.Unlock()
	return nil
}

// syncFromSecretIfStale refreshes the in-memory view from Kubernetes Secret
// when another replica may have written updates. Errors are non-fatal so the
// last known in-memory state remains available.
func (s *userStore) syncFromSecretIfStale(force bool) {
	if s == nil || s.k8s == nil {
		return
	}
	s.mu.RLock()
	stale := force || time.Since(s.lastSync) > 5*time.Second
	s.mu.RUnlock()
	if !stale {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = s.loadFromSecret(ctx)
}

func (s *userStore) persistSnapshot(snapshot map[string]*UserRecord) {
	if s == nil || s.k8s == nil {
		return
	}
	records := make([]storedUserRecord, 0, len(snapshot))
	for _, u := range snapshot {
		records = append(records, toStoredUser(u))
	}
	sort.Slice(records, func(i, j int) bool { return records[i].Username < records[j].Username })
	raw, err := json.Marshal(records)
	if err != nil {
		s.log.Warn("users: marshal managed users snapshot failed", "err", err)
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	secrets := s.k8s.CoreV1().Secrets(s.namespace)
	for attempt := 0; attempt < 2; attempt++ {
		existing, err := secrets.Get(ctx, ManagedUsersSecretName, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			sec := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      ManagedUsersSecretName,
					Namespace: s.namespace,
					Labels: map[string]string{
						"app.kubernetes.io/managed-by": "kp-apiserver",
						"kubeport.scclabs.dev/state":   "managed-users",
					},
				},
				Type: corev1.SecretTypeOpaque,
				Data: map[string][]byte{
					managedUsersSecretKey: raw,
				},
			}
			if _, cErr := secrets.Create(ctx, sec, metav1.CreateOptions{}); cErr != nil {
				if apierrors.IsAlreadyExists(cErr) {
					continue
				}
				s.log.Warn("users: create managed users Secret failed",
					"namespace", s.namespace, "secret", ManagedUsersSecretName, "err", cErr)
			}
			return
		}
		if err != nil {
			s.log.Warn("users: read managed users Secret failed",
				"namespace", s.namespace, "secret", ManagedUsersSecretName, "err", err)
			return
		}
		cp := existing.DeepCopy()
		if cp.Data == nil {
			cp.Data = map[string][]byte{}
		}
		cp.Data[managedUsersSecretKey] = raw
		if _, uErr := secrets.Update(ctx, cp, metav1.UpdateOptions{}); uErr != nil {
			if apierrors.IsConflict(uErr) {
				continue
			}
			s.log.Warn("users: update managed users Secret failed",
				"namespace", s.namespace, "secret", ManagedUsersSecretName, "err", uErr)
		}
		return
	}
}
