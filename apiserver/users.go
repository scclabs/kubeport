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
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/identity"
)

// usersConfigMapKey is the ConfigMap entry holding the keys document. Only
// SHA-256 hashes live here, never plaintext keys, so a ConfigMap (readable by
// far more identities than a Secret) is an acceptable store.
const usersConfigMapKey = "keys.yaml"

// errEmptyPassword rejects a PATCH that would blank an existing password;
// omit the field to leave it unchanged.
var errEmptyPassword = errors.New("password must not be empty")

// userRegistry manages the API-managed key overlay in a ConfigMap. The
// bootstrap keys file stays untouched, so a broken registry write can never
// lock the last cluster admin out.
type userRegistry struct {
	cs     kubernetes.Interface
	ns     string
	name   string
	keys   storeSetter
	log    *slog.Logger
	mu     sync.Mutex
	digest [32]byte
}

// storeSetter is the narrow slice of *auth.Store the registry needs.
type storeSetter interface {
	SetManagedKeys([]identity.Key) error
	ManagedKeys() []identity.Key
}

// parseConfigMapRef splits a "namespace/name" reference.
func parseConfigMapRef(ref string) (namespace, name string, err error) {
	parts := strings.Split(strings.TrimSpace(ref), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", errors.New("users ConfigMap reference must be namespace/name")
	}
	return parts[0], parts[1], nil
}

func newUserRegistry(cs kubernetes.Interface, ref string, keys storeSetter, log *slog.Logger) (*userRegistry, error) {
	ns, name, err := parseConfigMapRef(ref)
	if err != nil {
		return nil, err
	}
	if cs == nil {
		return nil, errors.New("users registry requires a Kubernetes client")
	}
	if log == nil {
		log = slog.Default()
	}
	return &userRegistry{cs: cs, ns: ns, name: name, keys: keys, log: log}, nil
}

// load reads and parses the ConfigMap into a key list.
func (u *userRegistry) load(ctx context.Context) ([]identity.Key, []byte, error) {
	cm, err := u.cs.CoreV1().ConfigMaps(u.ns).Get(ctx, u.name, metav1.GetOptions{})
	if err != nil {
		return nil, nil, err
	}
	raw := []byte(cm.Data[usersConfigMapKey])
	if strings.TrimSpace(string(raw)) == "" {
		return nil, raw, nil
	}
	keys, _, err := identity.ParseKeys(raw)
	if err != nil {
		return nil, raw, err
	}
	return keys, raw, nil
}

// Reload refreshes the authenticator's overlay when the ConfigMap changed.
func (u *userRegistry) Reload(ctx context.Context) (bool, error) {
	keys, raw, err := u.load(ctx)
	if err != nil {
		return false, err
	}
	return u.applyKeys(keys, raw)
}

func (u *userRegistry) applyKeys(keys []identity.Key, raw []byte) (bool, error) {
	sum := sha256.Sum256(raw)
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.digest == sum {
		return false, nil
	}
	if err := u.keys.SetManagedKeys(keys); err != nil {
		return false, err
	}
	u.digest = sum
	return true, nil
}

// Watch tracks changes to the users ConfigMap via a Kubernetes Watch stream
// with periodic poll fallback, so multi-replica creations, password resets,
// rotations, deletions, and kubectl edits propagate immediately across pods.
func (u *userRegistry) Watch(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 10 * time.Second
	}
	selector := fields.OneTermEqualSelector("metadata.name", u.name).String()
	for {
		if ctx.Err() != nil {
			return
		}
		u.watchOnce(ctx, selector, interval)
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
			u.logReload(ctx)
		}
	}
}

func (u *userRegistry) watchOnce(ctx context.Context, selector string, fallbackInterval time.Duration) {
	w, err := u.cs.CoreV1().ConfigMaps(u.ns).Watch(ctx, metav1.ListOptions{
		FieldSelector: selector,
	})
	if err != nil {
		u.log.Debug("users: configmap watch unavailable; falling back to polling", "err", err.Error())
		return
	}
	defer w.Stop()
	// Catch any write that landed between the previous load and watch start.
	u.logReload(ctx)
	t := time.NewTicker(fallbackInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-w.ResultChan():
			if !ok {
				return
			}
			cm, ok := ev.Object.(*corev1.ConfigMap)
			if !ok || cm == nil || cm.Name != u.name {
				continue
			}
			raw := []byte(cm.Data[usersConfigMapKey])
			var keys []identity.Key
			if strings.TrimSpace(string(raw)) != "" {
				parsed, _, perr := identity.ParseKeys(raw)
				if perr != nil {
					u.log.Warn("users: registry watch parse failed; keeping previous keys", "err", perr.Error())
					continue
				}
				keys = parsed
			}
			changed, aerr := u.applyKeys(keys, raw)
			if aerr != nil {
				u.log.Warn("users: registry watch apply failed; keeping previous keys", "err", aerr.Error())
			} else if changed {
				u.log.Info("users: registry reloaded", "users", len(keys))
			}
		case <-t.C:
			u.logReload(ctx)
		}
	}
}

func (u *userRegistry) logReload(ctx context.Context) {
	changed, err := u.Reload(ctx)
	switch {
	case err != nil:
		u.log.Warn("users: registry reload failed; keeping previous keys", "err", err.Error())
	case changed:
		u.log.Info("users: registry reloaded", "users", len(u.keys.ManagedKeys()))
	}
}

// mutate applies fn to the current key list and persists it, retrying on
// concurrent ConfigMap writes.
func (u *userRegistry) mutate(ctx context.Context, fn func([]identity.Key) ([]identity.Key, error)) ([]identity.Key, error) {
	var out []identity.Key
	var outRaw []byte
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		cm, err := u.cs.CoreV1().ConfigMaps(u.ns).Get(ctx, u.name, metav1.GetOptions{})
		if err != nil {
			return err
		}
		raw := []byte(cm.Data[usersConfigMapKey])
		var keys []identity.Key
		if strings.TrimSpace(string(raw)) != "" {
			parsed, _, perr := identity.ParseKeys(raw)
			if perr != nil {
				return perr
			}
			keys = parsed
		}
		next, err := fn(keys)
		if err != nil {
			return err
		}
		encoded, err := identity.MarshalKeys(next)
		if err != nil {
			return err
		}
		if cm.Data == nil {
			cm.Data = map[string]string{}
		}
		cm.Data[usersConfigMapKey] = string(encoded)
		if _, err := u.cs.CoreV1().ConfigMaps(u.ns).Update(ctx, cm, metav1.UpdateOptions{}); err != nil {
			return err
		}
		out = next
		outRaw = encoded
		return nil
	})
	if err != nil {
		return nil, err
	}
	if _, err := u.applyKeys(out, outRaw); err != nil {
		return nil, err
	}
	return out, nil
}

type userView struct {
	User        string        `json:"user"`
	KeyID       string        `json:"keyID,omitempty"`
	Role        identity.Role `json:"role"`
	Namespaces  []string      `json:"namespaces"`
	Scopes      []string      `json:"scopes,omitempty"`
	ExpiresAt   *time.Time    `json:"expiresAt,omitempty"`
	CreatedAt   *time.Time    `json:"createdAt,omitempty"`
	HasPassword bool          `json:"hasPassword"`
}

func viewOf(k *identity.Key) userView {
	return userView{
		User:        k.User,
		KeyID:       k.KeyID,
		Role:        k.EffectiveRole(),
		Namespaces:  k.Namespaces,
		Scopes:      k.Scopes,
		ExpiresAt:   k.ExpiresAt,
		CreatedAt:   k.CreatedAt,
		HasPassword: k.PasswordHash != "",
	}
}

type userWriteRequest struct {
	User       string        `json:"user"`
	KeyID      string        `json:"keyID"`
	Role       identity.Role `json:"role"`
	Namespaces []string      `json:"namespaces"`
	Scopes     []string      `json:"scopes"`
	ExpiresAt  *time.Time    `json:"expiresAt"`
	// Password sets (create) or resets (PATCH) the console password. Omitted
	// leaves the existing verifier untouched; it is never echoed back.
	Password *string `json:"password"`
}

// users is the cluster-admin-only user registry endpoint. It serves
// /v1/admin/users and /v1/admin/users/{user}[/rotate].
func (s *Server) users(w http.ResponseWriter, r *http.Request) {
	p, ok := s.caller(w, r)
	if !ok {
		return
	}
	if !p.CanManageUsers() {
		writeErr(w, api.Forbidden(
			"caller "+p.QualifiedUser()+" cannot manage users",
			"cluster-admin scope is required",
		))
		return
	}
	if s.usersReg == nil {
		writeErr(w, api.NotFound("the user registry is not configured", "enable api.users in the Helm chart"))
		return
	}

	target := chi.URLParam(r, "user")
	rotate := strings.HasSuffix(r.URL.Path, "/rotate")
	switch {
	case target == "" && r.Method == http.MethodGet:
		s.listUsers(w, r)
	case target == "" && r.Method == http.MethodPost:
		s.createUser(w, r)
	case target != "" && rotate && r.Method == http.MethodPost:
		s.rotateUser(w, r, target)
	case target != "" && r.Method == http.MethodPatch:
		s.updateUser(w, r, target)
	case target != "" && r.Method == http.MethodDelete:
		s.deleteUser(w, r, p, target)
	default:
		writeErr(w, api.BadRequest("unsupported user registry request", "use GET/POST /v1/admin/users or PATCH/DELETE /v1/admin/users/{user}"))
	}
}

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request) {
	keys, _, err := s.usersReg.load(r.Context())
	if err != nil {
		s.writeRegistryErr(w, err)
		return
	}
	views := make([]userView, 0, len(keys))
	for i := range keys {
		views = append(views, viewOf(&keys[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": views})
}

func (s *Server) createUser(w http.ResponseWriter, r *http.Request) {
	var req userWriteRequest
	if !decodeUserBody(w, r, &req) {
		return
	}
	secret, err := identity.NewKeySecret()
	if err != nil {
		writeErr(w, api.BadRequest("failed to generate an API key", err.Error()))
		return
	}
	now := time.Now().UTC()
	key := identity.Key{
		Principal: identity.Principal{
			User:       req.User,
			KeyID:      req.KeyID,
			Role:       req.Role,
			Namespaces: req.Namespaces,
			Scopes:     req.Scopes,
		},
		Hash:      identity.HashToken(secret),
		ExpiresAt: req.ExpiresAt,
		CreatedAt: &now,
	}
	if err := identity.NormalizePrincipal(&key.Principal); err != nil {
		writeErr(w, api.BadRequest(err.Error(), ""))
		return
	}
	if req.Password != nil && *req.Password != "" {
		hash, err := identity.HashPassword(*req.Password)
		if err != nil {
			writeErr(w, api.BadRequest(err.Error(), ""))
			return
		}
		key.PasswordHash = hash
	}
	_, err = s.usersReg.mutate(r.Context(), func(keys []identity.Key) ([]identity.Key, error) {
		if identity.FindKeyByUser(keys, key.User) >= 0 {
			return nil, identity.ErrUserExists
		}
		return append(keys, key), nil
	})
	if err != nil {
		s.writeRegistryErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user":   viewOf(&key),
		"apiKey": secret,
		"note":   "store this key now; it cannot be shown again",
	})
}

func (s *Server) updateUser(w http.ResponseWriter, r *http.Request, target string) {
	var req userWriteRequest
	if !decodeUserBody(w, r, &req) {
		return
	}
	keys, err := s.usersReg.mutate(r.Context(), func(keys []identity.Key) ([]identity.Key, error) {
		i := identity.FindKeyByUser(keys, target)
		if i < 0 {
			return nil, apierrors.NewNotFound(schema.GroupResource{Resource: "user"}, target)
		}
		if req.KeyID != "" {
			keys[i].KeyID = req.KeyID
		}
		if req.Role != "" {
			keys[i].Role = req.Role
		}
		if req.Namespaces != nil {
			keys[i].Namespaces = req.Namespaces
		}
		if req.Scopes != nil {
			keys[i].Scopes = req.Scopes
		}
		if req.Password != nil {
			if *req.Password == "" {
				return nil, errEmptyPassword
			}
			hash, err := identity.HashPassword(*req.Password)
			if err != nil {
				return nil, err
			}
			keys[i].PasswordHash = hash
		}
		keys[i].ExpiresAt = req.ExpiresAt
		if err := identity.NormalizePrincipal(&keys[i].Principal); err != nil {
			return nil, err
		}
		return keys, nil
	})
	if err != nil {
		s.writeRegistryErr(w, err)
		return
	}
	i := identity.FindKeyByUser(keys, target)
	writeJSON(w, http.StatusOK, map[string]any{"user": viewOf(&keys[i])})
}

func (s *Server) deleteUser(w http.ResponseWriter, r *http.Request, p *identity.Principal, target string) {
	if target == p.User {
		writeErr(w, api.BadRequest("cannot delete the credential you are using", "rotate it instead, or delete it from another admin key"))
		return
	}
	_, err := s.usersReg.mutate(r.Context(), func(keys []identity.Key) ([]identity.Key, error) {
		i := identity.FindKeyByUser(keys, target)
		if i < 0 {
			return nil, apierrors.NewNotFound(schema.GroupResource{Resource: "user"}, target)
		}
		return append(keys[:i:i], keys[i+1:]...), nil
	})
	if err != nil {
		s.writeRegistryErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "user": target})
}

func (s *Server) rotateUser(w http.ResponseWriter, r *http.Request, target string) {
	secret, err := identity.NewKeySecret()
	if err != nil {
		writeErr(w, api.BadRequest("failed to generate an API key", err.Error()))
		return
	}
	keys, err := s.usersReg.mutate(r.Context(), func(keys []identity.Key) ([]identity.Key, error) {
		i := identity.FindKeyByUser(keys, target)
		if i < 0 {
			return nil, apierrors.NewNotFound(schema.GroupResource{Resource: "user"}, target)
		}
		keys[i].Hash = identity.HashToken(secret)
		return keys, nil
	})
	if err != nil {
		s.writeRegistryErr(w, err)
		return
	}
	i := identity.FindKeyByUser(keys, target)
	writeJSON(w, http.StatusOK, map[string]any{
		"user":   viewOf(&keys[i]),
		"apiKey": secret,
		"note":   "store this key now; it cannot be shown again",
	})
}

func (s *Server) writeRegistryErr(w http.ResponseWriter, err error) {
	switch {
	case apierrors.IsNotFound(err):
		writeErr(w, api.NotFound("user not found", ""))
	case errors.Is(err, errEmptyPassword):
		writeErr(w, api.BadRequest(err.Error(), "omit password to keep the current one"))
	case errors.Is(err, identity.ErrUserExists):
		writeErr(w, api.BadRequest("a user with this name already exists", "use PATCH to change the existing user"))
	default:
		writeErr(w, api.BadRequest("user registry update failed", err.Error()))
	}
}

// decodeUserBody decodes a bounded JSON body, replying with a 400 on failure.
func decodeUserBody(w http.ResponseWriter, r *http.Request, out any) bool {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		writeErr(w, api.BadRequest("invalid JSON body", err.Error()))
		return false
	}
	return true
}
