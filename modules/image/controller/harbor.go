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

package controller

import (
	"context"
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"

	imagev1alpha1 "github.com/scclabs/kubeport/apis/image/v1alpha1"
	"github.com/scclabs/kubeport/pkg/harbor"
)

// HarborClient is the Harbor-backed implementation of both interfaces the
// image reconcilers depend on.
//
// It lives in the controller package rather than pkg/ because it converts
// Kubernetes objects into Harbor calls; pkg/harbor stays a pure HTTP client.
type HarborClient struct{}

// NewHarborClient returns the production provisioner.
func NewHarborClient() *HarborClient { return &HarborClient{} }

// client builds a Harbor client from the registry spec and its secret.
func (h *HarborClient) client(spec imagev1alpha1.ImageRegistrySpec, admin *corev1.Secret) (*harbor.Client, error) {
	cfg := harbor.Config{Host: spec.Host, Insecure: spec.Insecure}
	if admin != nil {
		cfg.Username = string(admin.Data["username"])
		cfg.Password = string(admin.Data["password"])
	}
	return harbor.New(cfg)
}

// Probe verifies Harbor API reachability and credential validity via
// /api/v2.0/users/current when credentials are configured.
func (h *HarborClient) Probe(ctx context.Context, spec imagev1alpha1.ImageRegistrySpec, admin *corev1.Secret) error {
	c, err := h.client(spec, admin)
	if err != nil {
		return err
	}
	if admin != nil {
		if err := c.CurrentUser(ctx); err != nil {
			return fmt.Errorf("harbor probe: %w", err)
		}
		return nil
	}
	_, err = c.Project(ctx, "kp-reachability-probe")
	if err != nil && !errors.Is(err, harbor.ErrNotFound) {
		return fmt.Errorf("harbor probe: %w", err)
	}
	return nil
}

// EnsureProject creates the tenant project when absent.
func (h *HarborClient) EnsureProject(ctx context.Context, spec imagev1alpha1.ImageRegistrySpec, admin *corev1.Secret, project string) (int, error) {
	c, err := h.client(spec, admin)
	if err != nil {
		return 0, err
	}
	return c.EnsureProject(ctx, harbor.Project{Name: project})
}

// SetQuota applies the tenant storage cap.
func (h *HarborClient) SetQuota(ctx context.Context, spec imagev1alpha1.ImageRegistrySpec, admin *corev1.Secret, project string, limitBytes int64) error {
	c, err := h.client(spec, admin)
	if err != nil {
		return err
	}
	return c.SetQuota(ctx, project, limitBytes)
}

// Robot returns the tenant robot credential, minting it once.
//
// Harbor stores the token only at creation time, so a robot that already
// exists yields an empty secret rather than a new one: re-minting on every
// reconcile would rotate the credential out from under every running pull.
func (h *HarborClient) Robot(ctx context.Context, spec imagev1alpha1.ImageRegistrySpec, admin *corev1.Secret, project, name string) (username, password string, err error) {
	c, err := h.client(spec, admin)
	if err != nil {
		return "", "", err
	}
	existing, err := c.FindRobot(ctx, project, name)
	if err != nil {
		return "", "", fmt.Errorf("find robot: %w", err)
	}
	if existing != nil {
		return existing.Name, "", nil
	}
	created, err := c.CreateRobotAccount(ctx, project, name)
	if err != nil {
		return "", "", fmt.Errorf("create robot: %w", err)
	}
	return created.Name, created.Token, nil
}

// UsageGiB reports project storage usage.
func (h *HarborClient) UsageGiB(ctx context.Context, spec imagev1alpha1.ImageRegistrySpec, admin *corev1.Secret, project string) (float64, error) {
	c, err := h.client(spec, admin)
	if err != nil {
		return 0, err
	}
	return c.ProjectUsageGiB(ctx, project)
}
