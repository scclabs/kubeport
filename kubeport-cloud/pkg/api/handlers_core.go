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

package api

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/scclabs/kubeport/kubeport-cloud/pkg/auth"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/store"
)

type versionOutput struct {
	Body struct {
		Service    string `json:"service"`
		Version    string `json:"version"`
		JWKSURL    string `json:"jwksUrl"`
		Issuer     string `json:"issuer,omitempty"`
		OpenAPIURL string `json:"openapiUrl"`
	}
}

type authMethodsOutput struct {
	Body struct {
		Password     bool     `json:"password"`
		OIDC         bool     `json:"oidc"`
		Methods      []string `json:"methods"`
		LoginPath    string   `json:"loginPath"`
		LogoutPath   string   `json:"logoutPath"`
		WhoamiPath   string   `json:"whoamiPath"`
		JWKSEndpoint string   `json:"jwksEndpoint"`
		Issuer       string   `json:"issuer,omitempty"`
	}
}

type loginInput struct {
	Body struct {
		Username string `json:"username,omitempty" doc:"Platform username"`
		User     string `json:"user,omitempty" doc:"Alias for username (Web Console compatibility)"`
		Password string `json:"password" minLength:"1" doc:"Plaintext password"`
	}
}

type loginOutput struct {
	SetCookie http.Header `header:"Set-Cookie"`
	Body      struct {
		Token         string    `json:"token"`
		User          string    `json:"user"`
		Principal     string    `json:"principal"`
		Username      string    `json:"username"`
		DisplayName   string    `json:"displayName,omitempty"`
		Email         string    `json:"email,omitempty"`
		Role          string    `json:"role"`
		Groups        []string  `json:"groups"`
		Workspaces    []string  `json:"workspaces,omitempty"`
		PlatformAdmin bool      `json:"platformAdmin"`
		ExpiresAt     time.Time `json:"expiresAt"`
	}
}

type logoutInput struct {
	Authorization string `header:"Authorization"`
	Cookie        string `header:"Cookie"`
}

type logoutOutput struct {
	SetCookie http.Header `header:"Set-Cookie"`
	Body      struct {
		OK bool `json:"ok"`
	}
}

type whoamiOutput struct {
	Body struct {
		User          string   `json:"user"`
		Principal     string   `json:"principal"`
		Username      string   `json:"username"`
		DisplayName   string   `json:"displayName,omitempty"`
		Email         string   `json:"email,omitempty"`
		Role          string   `json:"role"`
		Groups        []string `json:"groups"`
		Workspaces    []string `json:"workspaces,omitempty"`
		PlatformAdmin bool     `json:"platformAdmin"`
	}
}

type userSummary struct {
	ID          string    `json:"id"`
	Username    string    `json:"username"`
	DisplayName string    `json:"displayName,omitempty"`
	Email       string    `json:"email,omitempty"`
	Role        string    `json:"role"`
	Workspaces  []string  `json:"workspaces,omitempty"`
	Groups      []string  `json:"groups,omitempty"`
	Disabled    bool      `json:"disabled,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

func toUserSummary(u *auth.User) userSummary {
	return userSummary{
		ID:          u.Username,
		Username:    u.Username,
		DisplayName: u.DisplayName,
		Email:       u.Email,
		Role:        u.Role,
		Workspaces:  append([]string(nil), u.Workspaces...),
		Groups:      auth.DeriveGroups(u.Role, u.Groups),
		Disabled:    u.Disabled,
		CreatedAt:   u.CreatedAt,
		UpdatedAt:   u.UpdatedAt,
	}
}

type listUsersInput struct {
	Workspace string `query:"workspace" doc:"Optional workspace membership filter"`
	Role      string `query:"role" doc:"Optional role filter"`
}

type listUsersOutput struct {
	Body struct {
		Items []userSummary `json:"items"`
		Total int           `json:"total"`
	}
}

type upsertUserInput struct {
	Body struct {
		Username    string   `json:"username" minLength:"1"`
		Password    string   `json:"password,omitempty"`
		DisplayName string   `json:"displayName,omitempty"`
		Email       string   `json:"email,omitempty"`
		Role        string   `json:"role,omitempty" enum:"platform_admin,user,"`
		Workspaces  []string `json:"workspaces,omitempty"`
		Groups      []string `json:"groups,omitempty"`
		Disabled    bool     `json:"disabled,omitempty"`
	}
}

type patchUserInput struct {
	Username string `path:"username" minLength:"1"`
	Body     struct {
		DisplayName *string  `json:"displayName,omitempty"`
		Email       *string  `json:"email,omitempty"`
		Role        *string  `json:"role,omitempty"`
		Workspaces  []string `json:"workspaces,omitempty"`
		Groups      []string `json:"groups,omitempty"`
		Password    *string  `json:"password,omitempty"`
		Disabled    *bool    `json:"disabled,omitempty"`
	}
}

type deleteUserOutput struct {
	Body struct {
		Deleted bool   `json:"deleted"`
		User    string `json:"user"`
	}
}

type userOutput struct {
	Body userSummary
}

type usernameInput struct {
	Username string `path:"username" minLength:"1"`
}

type resetPasswordInput struct {
	Username string `path:"username" minLength:"1"`
	Body     struct {
		Password string `json:"password" minLength:"1"`
	}
}

type apiKeySummary struct {
	KeyID      string    `json:"keyId"`
	Username   string    `json:"username"`
	Prefix     string    `json:"prefix"`
	Role       string    `json:"role"`
	Workspaces []string  `json:"workspaces,omitempty"`
	Revoked    bool      `json:"revoked,omitempty"`
	CreatedAt  time.Time `json:"createdAt"`
}

type createKeyInput struct {
	Body struct {
		Username   string   `json:"username,omitempty"`
		Workspaces []string `json:"workspaces,omitempty"`
		Role       string   `json:"role,omitempty"`
	}
}

type createKeyOutput struct {
	Body struct {
		KeyID      string    `json:"keyId"`
		Token      string    `json:"token"`
		Prefix     string    `json:"prefix"`
		Username   string    `json:"username"`
		Role       string    `json:"role"`
		Workspaces []string  `json:"workspaces,omitempty"`
		CreatedAt  time.Time `json:"createdAt"`
	}
}

type listKeysInput struct {
	Username string `query:"username"`
}

type listKeysOutput struct {
	Body struct {
		Items []apiKeySummary `json:"items"`
	}
}

type clusterInput struct {
	Body struct {
		Name        string `json:"name" minLength:"1"`
		DisplayName string `json:"displayName,omitempty"`
		APIURL      string `json:"apiUrl" minLength:"1"`
		Region      string `json:"region,omitempty"`
		CAPEM       string `json:"caPem,omitempty"`
		Enabled     *bool  `json:"enabled,omitempty"`
	}
}

type clusterNameInput struct {
	Name string `path:"name" minLength:"1"`
}

type clusterOutput struct {
	Body store.ClusterRecord
}

type listClustersOutput struct {
	Body struct {
		Items []store.ClusterRecord `json:"items"`
		Total int                   `json:"total"`
	}
}

type clusterOverviewItem struct {
	Cluster   string         `json:"cluster"`
	Region    string         `json:"region,omitempty"`
	Reachable bool           `json:"reachable"`
	Error     string         `json:"error,omitempty"`
	Overview  map[string]any `json:"overview,omitempty"`
}

type overviewInput struct {
	Cluster string `query:"cluster" doc:"Optional cluster filter"`
	Header  string `header:"X-Kubeport-Cluster" doc:"Optional target cluster header"`
}

type clusterSummary struct {
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
	Region      string `json:"region"`
	Phase       string `json:"phase"`
	Ready       bool   `json:"ready"`
}

type podSummary struct {
	Running int `json:"running"`
	Total   int `json:"total"`
}

type overviewOutput struct {
	Body struct {
		Cluster         clusterSummary        `json:"cluster"`
		Pods            *podSummary           `json:"pods,omitempty"`
		TotalClusters   int                   `json:"totalClusters"`
		HealthyClusters int                   `json:"healthyClusters"`
		Clusters        []clusterOverviewItem `json:"clusters"`
	}
}

type inventoryItem struct {
	Cluster   string `json:"cluster"`
	Pool      string `json:"pool"`
	Flavor    string `json:"flavor"`
	GPUs      int32  `json:"gpus"`
	GPUType   string `json:"gpuType"`
	FreeGPU   int32  `json:"freeGPU"`
	Startable int32  `json:"startable"`
}

type inventoryInput struct {
	Cluster      string `query:"cluster"`
	Header       string `header:"X-Kubeport-Cluster"`
	ResourcePool string `query:"resourcePool" doc:"Optional ResourcePool name filter"`
	Pool         string `query:"pool" doc:"Alias for resourcePool"`
}

type inventoryOutput struct {
	Body struct {
		Cluster      string          `json:"cluster,omitempty"`
		Items        []inventoryItem `json:"items"`
		Availability []inventoryItem `json:"availability"`
	}
}

type fleetResourcePoolsInput struct {
	Cluster   string `query:"cluster" doc:"Optional single-cluster filter; omit to fan out across all enabled clusters"`
	Workspace string `query:"workspace" doc:"Optional workspace scope filter"`
}

type fleetResourcePoolItem struct {
	Cluster            string         `json:"cluster"`
	ClusterDisplayName string         `json:"clusterDisplayName,omitempty"`
	Region             string         `json:"region,omitempty"`
	Object             map[string]any `json:"object"`
}

type fleetResourcePoolsOutput struct {
	Body struct {
		Items  []fleetResourcePoolItem `json:"items"`
		Total  int                     `json:"total"`
		Errors map[string]string       `json:"errors,omitempty"`
	}
}

func (s *Server) registerCoreRoutes(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "getVersion",
		Method:      http.MethodGet,
		Path:        "/v1/version",
		Summary:     "Service version & JWKS discovery",
		Tags:        []string{"System"},
	}, func(_ context.Context, _ *struct{}) (*versionOutput, error) {
		out := &versionOutput{}
		out.Body.Service = "kubeport-cloud"
		out.Body.Version = s.Version
		out.Body.JWKSURL = "/.well-known/jwks.json"
		out.Body.OpenAPIURL = "/v1/openapi.json"
		if s.Signer != nil {
			out.Body.Issuer = s.Signer.Issuer()
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "authMethods",
		Method:      http.MethodGet,
		Path:        "/v1/auth/methods",
		Summary:     "Discover supported authentication methods",
		Tags:        []string{"Auth"},
	}, func(_ context.Context, _ *struct{}) (*authMethodsOutput, error) {
		out := &authMethodsOutput{}
		out.Body.Password = true
		out.Body.OIDC = false
		out.Body.Methods = []string{"password", "apiKey"}
		out.Body.LoginPath = "/v1/auth/login"
		out.Body.LogoutPath = "/v1/auth/logout"
		out.Body.WhoamiPath = "/v1/whoami"
		out.Body.JWKSEndpoint = "/.well-known/jwks.json"
		if s.Signer != nil {
			out.Body.Issuer = s.Signer.Issuer()
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "authLogin",
		Method:      http.MethodPost,
		Path:        "/v1/auth/login",
		Summary:     "Authenticate with username/password and issue a session token",
		Tags:        []string{"Auth"},
	}, func(ctx context.Context, in *loginInput) (*loginOutput, error) {
		uname := strings.TrimSpace(in.Body.Username)
		if uname == "" {
			uname = strings.TrimSpace(in.Body.User)
		}
		if uname == "" {
			return nil, newAPIError(http.StatusBadRequest, "INVALID_ARGUMENT", "username or user is required", "")
		}
		u, err := s.Store.GetUser(ctx, uname)
		if err != nil {
			return nil, newAPIError(http.StatusUnauthorized, "INVALID_CREDENTIALS", "invalid username or password", "")
		}
		if u.Disabled {
			return nil, newAPIError(http.StatusForbidden, "ACCOUNT_DISABLED", "account is disabled", "contact platform administrator")
		}
		if !auth.VerifyPassword(u.PasswordHash, in.Body.Password) {
			return nil, newAPIError(http.StatusUnauthorized, "INVALID_CREDENTIALS", "invalid username or password", "")
		}
		tok, exp, err := s.Sessions.Issue(u.Username)
		if err != nil {
			return nil, newAPIError(http.StatusInternalServerError, "INTERNAL_ERROR", err.Error(), "")
		}
		p := auth.PrincipalFromUser(u)
		cookie := (&http.Cookie{
			Name:     "kp_session",
			Value:    tok,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			MaxAge:   43200,
		}).String()
		out := &loginOutput{
			SetCookie: http.Header{"Set-Cookie": []string{cookie}},
		}
		out.Body.Token = tok
		out.Body.User = p.Username
		out.Body.Principal = p.Username
		out.Body.Username = p.Username
		out.Body.DisplayName = p.DisplayName
		out.Body.Email = p.Email
		out.Body.Role = p.Role
		out.Body.Groups = p.Groups
		out.Body.Workspaces = p.Workspaces
		out.Body.PlatformAdmin = p.PlatformAdmin
		out.Body.ExpiresAt = exp
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "authLogout",
		Method:      http.MethodPost,
		Path:        "/v1/auth/logout",
		Summary:     "Revoke the caller's session token",
		Tags:        []string{"Auth"},
	}, func(_ context.Context, in *logoutInput) (*logoutOutput, error) {
		if strings.HasPrefix(in.Authorization, "Bearer ") {
			s.Sessions.Revoke(strings.TrimSpace(in.Authorization[7:]))
		}
		for _, part := range strings.Split(in.Cookie, ";") {
			part = strings.TrimSpace(part)
			if strings.HasPrefix(part, "kp_session=") {
				s.Sessions.Revoke(strings.TrimPrefix(part, "kp_session="))
			}
		}
		cleared := (&http.Cookie{
			Name:     "kp_session",
			Value:    "",
			Path:     "/",
			HttpOnly: true,
			MaxAge:   -1,
		}).String()
		out := &logoutOutput{SetCookie: http.Header{"Set-Cookie": []string{cleared}}}
		out.Body.OK = true
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "whoami",
		Method:      http.MethodGet,
		Path:        "/v1/whoami",
		Summary:     "Inspect current caller principal and authorized workspaces",
		Tags:        []string{"Auth"},
	}, func(ctx context.Context, _ *struct{}) (*whoamiOutput, error) {
		p, err := requireAuth(ctx)
		if err != nil {
			return nil, err
		}
		out := &whoamiOutput{}
		out.Body.User = p.Username
		out.Body.Principal = p.Username
		out.Body.Username = p.Username
		out.Body.DisplayName = p.DisplayName
		out.Body.Email = p.Email
		out.Body.Role = p.Role
		out.Body.Groups = p.Groups
		out.Body.Workspaces = p.Workspaces
		out.Body.PlatformAdmin = p.PlatformAdmin
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "listUsers",
		Method:      http.MethodGet,
		Path:        "/v1/users",
		Summary:     "List commercial users (platform_admin)",
		Tags:        []string{"IAM"},
	}, func(ctx context.Context, in *listUsersInput) (*listUsersOutput, error) {
		if _, err := requireAdmin(ctx); err != nil {
			return nil, err
		}
		users, err := s.Store.ListUsers(ctx, in.Workspace, in.Role)
		if err != nil {
			return nil, mapStoreError(err)
		}
		out := &listUsersOutput{}
		out.Body.Items = make([]userSummary, 0, len(users))
		for i := range users {
			out.Body.Items = append(out.Body.Items, toUserSummary(&users[i]))
		}
		out.Body.Total = len(out.Body.Items)
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "upsertUser",
		Method:      http.MethodPost,
		Path:        "/v1/users",
		Summary:     "Create or update a platform user (platform_admin)",
		Tags:        []string{"IAM"},
	}, func(ctx context.Context, in *upsertUserInput) (*userOutput, error) {
		if _, err := requireAdmin(ctx); err != nil {
			return nil, err
		}
		uname := strings.TrimSpace(in.Body.Username)
		if uname == "" {
			return nil, newAPIError(http.StatusBadRequest, "INVALID_ARGUMENT", "username is required", "")
		}
		role := strings.TrimSpace(in.Body.Role)
		if role == "" {
			role = "user"
		}
		var hash string
		if strings.TrimSpace(in.Body.Password) != "" {
			var err error
			hash, err = auth.HashPassword(in.Body.Password)
			if err != nil {
				return nil, newAPIError(http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), "")
			}
		} else if existing, err := s.Store.GetUser(ctx, uname); err == nil {
			hash = existing.PasswordHash
		} else {
			return nil, newAPIError(http.StatusBadRequest, "INVALID_ARGUMENT", "password is required for new user", "")
		}
		saved, err := s.Store.UpsertUser(ctx, auth.User{
			Username:     uname,
			DisplayName:  in.Body.DisplayName,
			Email:        in.Body.Email,
			Role:         role,
			Workspaces:   in.Body.Workspaces,
			Groups:       auth.DeriveGroups(role, in.Body.Groups),
			PasswordHash: hash,
			Disabled:     in.Body.Disabled,
		})
		if err != nil {
			return nil, mapStoreError(err)
		}
		return &userOutput{Body: toUserSummary(saved)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "getUser",
		Method:      http.MethodGet,
		Path:        "/v1/users/{username}",
		Summary:     "Read a platform user",
		Tags:        []string{"IAM"},
	}, func(ctx context.Context, in *usernameInput) (*userOutput, error) {
		p, err := requireAuth(ctx)
		if err != nil {
			return nil, err
		}
		if !p.PlatformAdmin && p.Username != in.Username {
			return nil, newAPIError(http.StatusForbidden, "PERMISSION_DENIED", "cannot view another user", "")
		}
		u, err := s.Store.GetUser(ctx, in.Username)
		if err != nil {
			return nil, mapStoreError(err)
		}
		return &userOutput{Body: toUserSummary(u)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "patchUser",
		Method:      http.MethodPatch,
		Path:        "/v1/users/{username}",
		Summary:     "Update a platform user partially (platform_admin)",
		Tags:        []string{"IAM"},
	}, func(ctx context.Context, in *patchUserInput) (*userOutput, error) {
		if _, err := requireAdmin(ctx); err != nil {
			return nil, err
		}
		u, err := s.Store.GetUser(ctx, in.Username)
		if err != nil {
			return nil, mapStoreError(err)
		}
		if in.Body.DisplayName != nil {
			u.DisplayName = *in.Body.DisplayName
		}
		if in.Body.Email != nil {
			u.Email = *in.Body.Email
		}
		if in.Body.Role != nil && strings.TrimSpace(*in.Body.Role) != "" {
			u.Role = strings.TrimSpace(*in.Body.Role)
			u.Groups = auth.DeriveGroups(u.Role, in.Body.Groups)
		} else if len(in.Body.Groups) > 0 {
			u.Groups = auth.DeriveGroups(u.Role, in.Body.Groups)
		}
		if in.Body.Workspaces != nil {
			u.Workspaces = append([]string(nil), in.Body.Workspaces...)
		}
		if in.Body.Password != nil && strings.TrimSpace(*in.Body.Password) != "" {
			hash, hashErr := auth.HashPassword(*in.Body.Password)
			if hashErr != nil {
				return nil, newAPIError(http.StatusBadRequest, "INVALID_ARGUMENT", hashErr.Error(), "")
			}
			u.PasswordHash = hash
		}
		if in.Body.Disabled != nil {
			u.Disabled = *in.Body.Disabled
		}
		saved, err := s.Store.UpsertUser(ctx, *u)
		if err != nil {
			return nil, mapStoreError(err)
		}
		return &userOutput{Body: toUserSummary(saved)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "deleteUser",
		Method:      http.MethodDelete,
		Path:        "/v1/users/{username}",
		Summary:     "Delete a platform user (platform_admin)",
		Tags:        []string{"IAM"},
	}, func(ctx context.Context, in *usernameInput) (*deleteUserOutput, error) {
		if _, err := requireAdmin(ctx); err != nil {
			return nil, err
		}
		if err := s.Store.DeleteUser(ctx, in.Username); err != nil {
			return nil, mapStoreError(err)
		}
		out := &deleteUserOutput{}
		out.Body.Deleted = true
		out.Body.User = in.Username
		return out, nil
	})

	for _, toggle := range []struct {
		opID     string
		suffix   string
		disabled bool
		summary  string
	}{
		{opID: "enableUser", suffix: ":enable", disabled: false, summary: "Enable a disabled user"},
		{opID: "disableUser", suffix: ":disable", disabled: true, summary: "Disable a user"},
	} {
		t := toggle
		huma.Register(api, huma.Operation{
			OperationID: t.opID,
			Method:      http.MethodPost,
			Path:        "/v1/users/{username}" + t.suffix,
			Summary:     t.summary,
			Tags:        []string{"IAM"},
		}, func(ctx context.Context, in *usernameInput) (*userOutput, error) {
			if _, err := requireAdmin(ctx); err != nil {
				return nil, err
			}
			u, err := s.Store.GetUser(ctx, in.Username)
			if err != nil {
				return nil, mapStoreError(err)
			}
			u.Disabled = t.disabled
			saved, err := s.Store.UpsertUser(ctx, *u)
			if err != nil {
				return nil, mapStoreError(err)
			}
			return &userOutput{Body: toUserSummary(saved)}, nil
		})
	}

	huma.Register(api, huma.Operation{
		OperationID: "resetUserPassword",
		Method:      http.MethodPost,
		Path:        "/v1/users/{username}:resetPassword",
		Summary:     "Reset a user password (platform_admin)",
		Tags:        []string{"IAM"},
	}, func(ctx context.Context, in *resetPasswordInput) (*userOutput, error) {
		if _, err := requireAdmin(ctx); err != nil {
			return nil, err
		}
		u, err := s.Store.GetUser(ctx, in.Username)
		if err != nil {
			return nil, mapStoreError(err)
		}
		hash, err := auth.HashPassword(in.Body.Password)
		if err != nil {
			return nil, newAPIError(http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), "")
		}
		u.PasswordHash = hash
		saved, err := s.Store.UpsertUser(ctx, *u)
		if err != nil {
			return nil, mapStoreError(err)
		}
		return &userOutput{Body: toUserSummary(saved)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "listKeys",
		Method:      http.MethodGet,
		Path:        "/v1/keys",
		Summary:     "List API keys owned by the caller (or user for platform_admin)",
		Tags:        []string{"IAM"},
	}, func(ctx context.Context, in *listKeysInput) (*listKeysOutput, error) {
		p, err := requireAuth(ctx)
		if err != nil {
			return nil, err
		}
		target := p.Username
		if in.Username != "" {
			if !p.PlatformAdmin && in.Username != p.Username {
				return nil, newAPIError(http.StatusForbidden, "PERMISSION_DENIED", "cannot list another user's keys", "")
			}
			target = in.Username
		}
		keys, err := s.Store.ListAPIKeys(ctx, target)
		if err != nil {
			return nil, mapStoreError(err)
		}
		out := &listKeysOutput{}
		out.Body.Items = make([]apiKeySummary, 0, len(keys))
		for _, k := range keys {
			out.Body.Items = append(out.Body.Items, apiKeySummary{
				KeyID:      k.KeyID,
				Username:   k.Username,
				Prefix:     k.Prefix,
				Role:       k.Role,
				Workspaces: k.Workspaces,
				Revoked:    k.Revoked,
				CreatedAt:  k.CreatedAt,
			})
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "createKey",
		Method:      http.MethodPost,
		Path:        "/v1/keys",
		Summary:     "Create an API key (kp_sk_...)",
		Tags:        []string{"IAM"},
	}, func(ctx context.Context, in *createKeyInput) (*createKeyOutput, error) {
		p, err := requireAuth(ctx)
		if err != nil {
			return nil, err
		}
		target := p.Username
		if in.Body.Username != "" && in.Body.Username != p.Username {
			if !p.PlatformAdmin {
				return nil, newAPIError(http.StatusForbidden, "PERMISSION_DENIED", "only platform_admin can create keys for other users", "")
			}
			target = in.Body.Username
		}
		u, err := s.Store.GetUser(ctx, target)
		if err != nil {
			return nil, mapStoreError(err)
		}
		role := u.Role
		if in.Body.Role != "" && p.PlatformAdmin {
			role = in.Body.Role
		}
		workspaces := append([]string(nil), u.Workspaces...)
		if len(in.Body.Workspaces) > 0 {
			if !p.PlatformAdmin {
				for _, ws := range in.Body.Workspaces {
					if !slices.Contains(p.Workspaces, ws) {
						return nil, newAPIError(http.StatusForbidden, "PERMISSION_DENIED", "workspace outside caller scope: "+ws, "")
					}
				}
			}
			workspaces = in.Body.Workspaces
		}
		plain, hash, err := auth.RandomToken(auth.KeyPrefix)
		if err != nil {
			return nil, newAPIError(http.StatusInternalServerError, "INTERNAL_ERROR", err.Error(), "")
		}
		keyID := "key-" + hash[:12]
		prefix := plain[:min(14, len(plain))]
		now := time.Now().UTC()
		if err := s.Store.CreateAPIKey(ctx, auth.APIKey{
			KeyID:      keyID,
			Username:   u.Username,
			Prefix:     prefix,
			TokenHash:  hash,
			Role:       role,
			Workspaces: workspaces,
			CreatedAt:  now,
		}); err != nil {
			return nil, mapStoreError(err)
		}
		out := &createKeyOutput{}
		out.Body.KeyID = keyID
		out.Body.Token = plain
		out.Body.Prefix = prefix
		out.Body.Username = u.Username
		out.Body.Role = role
		out.Body.Workspaces = workspaces
		out.Body.CreatedAt = now
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "revokeKey",
		Method:      http.MethodDelete,
		Path:        "/v1/keys/{keyId}",
		Summary:     "Revoke an API key",
		Tags:        []string{"IAM"},
	}, func(ctx context.Context, in *struct {
		KeyID string `path:"keyId"`
	}) (*struct{}, error) {
		p, err := requireAuth(ctx)
		if err != nil {
			return nil, err
		}
		if !p.PlatformAdmin {
			keys, err := s.Store.ListAPIKeys(ctx, p.Username)
			if err != nil {
				return nil, mapStoreError(err)
			}
			owned := false
			for _, k := range keys {
				if k.KeyID == in.KeyID {
					owned = true
					break
				}
			}
			if !owned {
				return nil, newAPIError(http.StatusNotFound, "NOT_FOUND", "API key not found", "")
			}
		}
		if err := s.Store.RevokeAPIKey(ctx, in.KeyID); err != nil {
			return nil, mapStoreError(err)
		}
		return nil, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "listClusters",
		Method:      http.MethodGet,
		Path:        "/v1/clusters",
		Summary:     "List registered single-cluster kp-apiserver endpoints",
		Tags:        []string{"Clusters"},
	}, func(ctx context.Context, _ *struct{}) (*listClustersOutput, error) {
		if _, err := requireAuth(ctx); err != nil {
			return nil, err
		}
		items, err := s.Store.ListClusters(ctx)
		if err != nil {
			return nil, mapStoreError(err)
		}
		return &listClustersOutput{Body: struct {
			Items []store.ClusterRecord `json:"items"`
			Total int                   `json:"total"`
		}{Items: items, Total: len(items)}}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "upsertCluster",
		Method:      http.MethodPost,
		Path:        "/v1/clusters",
		Summary:     "Register or update a single-cluster kp-apiserver (platform_admin)",
		Tags:        []string{"Clusters"},
	}, func(ctx context.Context, in *clusterInput) (*clusterOutput, error) {
		if _, err := requireAdmin(ctx); err != nil {
			return nil, err
		}
		enabled := true
		if in.Body.Enabled != nil {
			enabled = *in.Body.Enabled
		}
		saved, err := s.Store.UpsertCluster(ctx, store.ClusterRecord{
			Name:        strings.TrimSpace(in.Body.Name),
			DisplayName: strings.TrimSpace(in.Body.DisplayName),
			APIURL:      strings.TrimRight(strings.TrimSpace(in.Body.APIURL), "/"),
			Region:      strings.TrimSpace(in.Body.Region),
			CAPEM:       in.Body.CAPEM,
			Enabled:     enabled,
		})
		if err != nil {
			return nil, mapStoreError(err)
		}
		return &clusterOutput{Body: *saved}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "getCluster",
		Method:      http.MethodGet,
		Path:        "/v1/clusters/{name}",
		Summary:     "Read one registered cluster",
		Tags:        []string{"Clusters"},
	}, func(ctx context.Context, in *clusterNameInput) (*clusterOutput, error) {
		if _, err := requireAuth(ctx); err != nil {
			return nil, err
		}
		c, err := s.Store.GetCluster(ctx, in.Name)
		if err != nil {
			return nil, mapStoreError(err)
		}
		return &clusterOutput{Body: *c}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "deleteCluster",
		Method:      http.MethodDelete,
		Path:        "/v1/clusters/{name}",
		Summary:     "Unregister a cluster (platform_admin)",
		Tags:        []string{"Clusters"},
	}, func(ctx context.Context, in *clusterNameInput) (*struct{}, error) {
		if _, err := requireAdmin(ctx); err != nil {
			return nil, err
		}
		if err := s.Store.DeleteCluster(ctx, in.Name); err != nil {
			return nil, mapStoreError(err)
		}
		return nil, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "multiClusterOverview",
		Method:      http.MethodGet,
		Path:        "/v1/overview",
		Summary:     "Fan out /v1/overview across enabled clusters with delegated JWTs",
		Tags:        []string{"Clusters"},
	}, func(ctx context.Context, in *overviewInput) (*overviewOutput, error) {
		p, err := requireAuth(ctx)
		if err != nil {
			return nil, err
		}
		target := strings.TrimSpace(in.Cluster)
		if target == "" {
			target = strings.TrimSpace(in.Header)
		}
		clusters, err := s.selectClusters(ctx, target)
		if err != nil {
			return nil, err
		}
		items := make([]clusterOverviewItem, len(clusters))
		var wg sync.WaitGroup
		for i := range clusters {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				cl := clusters[idx]
				ov, ovErr := s.Client.GetOverview(ctx, &cl, p)
				item := clusterOverviewItem{Cluster: cl.Name, Region: cl.Region}
				if ovErr != nil {
					item.Error = ovErr.Error()
				} else {
					item.Reachable = true
					item.Overview = ov
				}
				items[idx] = item
			}(i)
		}
		wg.Wait()

		out := &overviewOutput{}
		out.Body.TotalClusters = len(items)
		var runningPods, totalPods int
		hasPods := false
		for _, it := range items {
			if it.Reachable {
				out.Body.HealthyClusters++
			}
			if podsMap, ok := it.Overview["pods"].(map[string]any); ok {
				hasPods = true
				if rVal, ok := podsMap["running"].(float64); ok {
					runningPods += int(rVal)
				}
				if tVal, ok := podsMap["total"].(float64); ok {
					totalPods += int(tVal)
				}
			}
		}
		if hasPods {
			out.Body.Pods = &podSummary{Running: runningPods, Total: totalPods}
		}
		if len(clusters) == 0 {
			out.Body.Cluster = clusterSummary{
				Name:        "kubeport-cloud",
				DisplayName: "KubePort Cloud",
				Region:      "global",
				Phase:       "Ready",
				Ready:       true,
			}
		} else {
			primary := clusters[0]
			if s.DefaultCluster != "" {
				for _, c := range clusters {
					if c.Name == s.DefaultCluster {
						primary = c
						break
					}
				}
			}
			out.Body.Cluster = clusterSummary{
				Name:        primary.Name,
				DisplayName: primary.DisplayName,
				Region:      primary.Region,
				Phase:       "Ready",
				Ready:       out.Body.HealthyClusters > 0,
			}
		}
		out.Body.Clusters = items
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "multiClusterInventory",
		Method:      http.MethodGet,
		Path:        "/v1/inventory",
		Summary:     "Aggregate live GPU/CPU pool availability across clusters",
		Tags:        []string{"Clusters"},
	}, func(ctx context.Context, in *inventoryInput) (*inventoryOutput, error) {
		p, err := requireAuth(ctx)
		if err != nil {
			return nil, err
		}
		target := strings.TrimSpace(in.Cluster)
		if target == "" {
			target = strings.TrimSpace(in.Header)
		}
		pool := strings.TrimSpace(in.ResourcePool)
		poolAlias := strings.TrimSpace(in.Pool)
		if pool != "" && poolAlias != "" && pool != poolAlias {
			return nil, newAPIError(
				http.StatusBadRequest,
				"INVALID_ARGUMENT",
				fmt.Sprintf("conflicting resourcePool %q and pool %q filters", pool, poolAlias),
				"pass only one of ?resourcePool=<name> or ?pool=<name>",
			)
		}
		if pool == "" {
			pool = poolAlias
		}
		clusters, err := s.selectClusters(ctx, target)
		if err != nil {
			return nil, err
		}
		perCluster := make([][]inventoryItem, len(clusters))
		var wg sync.WaitGroup
		for i := range clusters {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				cl := clusters[idx]
				avail, invErr := s.Client.GetInventory(ctx, &cl, p, pool)
				if invErr != nil {
					return
				}
				rows := make([]inventoryItem, 0, len(avail))
				for _, a := range avail {
					if pool != "" && a.Pool != pool {
						continue
					}
					rows = append(rows, inventoryItem{
						Cluster:   cl.Name,
						Pool:      a.Pool,
						Flavor:    a.Flavor,
						GPUs:      a.GPUs,
						GPUType:   a.GPUType,
						FreeGPU:   a.FreeGPU,
						Startable: a.Startable,
					})
				}
				perCluster[idx] = rows
			}(i)
		}
		wg.Wait()

		merged := []inventoryItem{}
		for _, rows := range perCluster {
			merged = append(merged, rows...)
		}
		out := &inventoryOutput{}
		out.Body.Cluster = target
		out.Body.Items = merged
		out.Body.Availability = merged
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "multiClusterResourcePools",
		Method:      http.MethodGet,
		Path:        "/v1/fleet/resourcepools",
		Summary:     "Fan out ResourcePool lists across enabled clusters with tenant/workspace filtering",
		Tags:        []string{"Clusters"},
	}, func(ctx context.Context, in *fleetResourcePoolsInput) (*fleetResourcePoolsOutput, error) {
		p, err := requireAuth(ctx)
		if err != nil {
			return nil, err
		}
		ws := strings.TrimSpace(in.Workspace)
		if ws != "" {
			if err := p.Authorize(ws); err != nil {
				return nil, newAPIError(http.StatusForbidden, "PERMISSION_DENIED", err.Error(), "")
			}
		}
		clusters, err := s.selectClusters(ctx, strings.TrimSpace(in.Cluster))
		if err != nil {
			return nil, err
		}

		type clusterPoolsResult struct {
			cluster store.ClusterRecord
			items   []map[string]any
			err     error
		}
		results := make([]clusterPoolsResult, len(clusters))
		var wg sync.WaitGroup
		for i := range clusters {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				cl := clusters[idx]
				raw, listErr := s.Client.ListResourcePoolsRaw(ctx, &cl, p)
				results[idx] = clusterPoolsResult{
					cluster: cl,
					items:   raw,
					err:     listErr,
				}
			}(i)
		}
		wg.Wait()

		items := []fleetResourcePoolItem{}
		errs := map[string]string{}
		for _, res := range results {
			if res.err != nil {
				errs[res.cluster.Name] = res.err.Error()
				continue
			}
			for _, obj := range res.items {
				if obj == nil {
					continue
				}
				if !p.PlatformAdmin && !itemVisibleToPrincipal(p, "/v1/resourcepools", obj) {
					continue
				}
				if ws != "" {
					spec, _ := obj["spec"].(map[string]any)
					if reserved := stringSliceField(spec, "reservedForWorkspaces"); len(reserved) > 0 && !slices.Contains(reserved, ws) {
						continue
					}
				}
				items = append(items, fleetResourcePoolItem{
					Cluster:            res.cluster.Name,
					ClusterDisplayName: res.cluster.DisplayName,
					Region:             res.cluster.Region,
					Object:             obj,
				})
			}
		}

		slices.SortFunc(items, func(a, b fleetResourcePoolItem) int {
			if a.Cluster != b.Cluster {
				return strings.Compare(a.Cluster, b.Cluster)
			}
			return strings.Compare(itemName(a.Object), itemName(b.Object))
		})

		out := &fleetResourcePoolsOutput{}
		out.Body.Items = items
		out.Body.Total = len(items)
		if len(errs) > 0 {
			out.Body.Errors = errs
		}
		return out, nil
	})
}

func (s *Server) selectClusters(ctx context.Context, filter string) ([]store.ClusterRecord, error) {
	if filter = strings.TrimSpace(filter); filter != "" {
		c, err := s.Store.GetCluster(ctx, filter)
		if err != nil {
			return nil, mapStoreError(err)
		}
		return []store.ClusterRecord{*c}, nil
	}
	all, err := s.Store.ListClusters(ctx)
	if err != nil {
		return nil, mapStoreError(err)
	}
	out := make([]store.ClusterRecord, 0, len(all))
	for _, c := range all {
		if c.Enabled {
			out = append(out, c)
		}
	}
	return out, nil
}
