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

package reconciler

import (
	"context"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/scclabs/kubeport/apiserver/cache"
	"github.com/scclabs/kubeport/pkg/domain/compiler"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

// ReconcileDevBoxes converges the northbound companions for every DevBox in ns.
// DevBoxes that still carry spec.access.ssh.gatewayRef are left alone: the old
// devbox controller owns their SSHRoute until they are upgraded.
func (r *Reconciler) ReconcileDevBoxes(ctx context.Context, ns string) error {
	if r == nil || r.cache == nil || r.ssa == nil {
		return nil
	}
	if !r.cache.HasKind("devbox.scclabs.dev", "devboxes") {
		return nil
	}
	boxes, err := r.cache.List(ctx, cache.GVRDevBoxes, ns)
	if err != nil {
		return err
	}
	for i := range boxes {
		box := &boxes[i]
		if box.GetDeletionTimestamp() != nil || legacyGatewayRef(box) {
			continue
		}
		if err := r.ProjectDevBoxAccess(ctx, box); err != nil {
			r.log.Warn("reconciler: project DevBox access failed", "namespace", ns, "devbox", box.GetName(), "err", err)
		}
	}
	return nil
}

// ProjectDevBoxAccess idempotently assembles every northbound companion a
// DevBox needs: the gateway identity key in authorizedKeys, the SSHRoute, and
// the HTTPRoute/GRPCRoute or Ingress objects for JupyterLab and custom ports.
func (r *Reconciler) ProjectDevBoxAccess(ctx context.Context, box *unstructured.Unstructured) error {
	if r == nil || r.cache == nil || r.ssa == nil || box == nil || box.GetNamespace() == "" {
		return nil
	}
	if legacyGatewayRef(box) {
		return nil
	}
	pc := r.cache.PlatformConfig(ctx)
	opts := compiler.DevBoxAccessOptions{
		SSHGatewayName:      pc.DevBoxSSHGatewayName,
		SSHGatewayNamespace: pc.DevBoxSSHGatewayNamespace,
		HTTPMode:            pc.DevBoxHTTPMode,
		HTTPParentName:      pc.DevBoxHTTPParentName,
		HTTPParentNamespace: pc.DevBoxHTTPParentNamespace,
		IngressClass:        pc.DevBoxIngressClass,
		Domain:              pc.DevBoxDomain,
		PublicHTTPSPort:     pc.DevBoxPublicHTTPSPort,
	}

	var userKeys []string
	if compiler.DevBoxSSHEnabled(box) {
		identityKey := ""
		if opts.SSHGatewayName != "" {
			identityKey = r.devBoxSSHIdentityKey(ctx, opts.SSHGatewayNamespace)
		}
		patch, keys := compiler.DevBoxAuthorizedKeysPatch(box, identityKey)
		userKeys = keys
		if patch != nil {
			if _, err := r.ssa.ApplyProjection(ctx, cache.GVRDevBoxes, box.GetNamespace(), patch); err != nil {
				return err
			}
		}
	}

	if err := r.projectDevBoxSSHRoute(ctx, box, &opts, userKeys); err != nil {
		return err
	}
	return r.projectDevBoxHTTP(ctx, box, &opts)
}

func (r *Reconciler) projectDevBoxSSHRoute(
	ctx context.Context,
	box *unstructured.Unstructured,
	opts *compiler.DevBoxAccessOptions,
	userKeys []string,
) error {
	if !r.cache.HasKind("sshgw.scclabs.dev", "sshroutes") {
		return nil
	}
	name := compiler.DevBoxSSHRouteName(box.GetName())
	// The pre-decoupling name is no longer produced; remove it once.
	_ = r.deleteProjected(ctx, cache.GVRSSHRoutes, box.GetNamespace(), compiler.DevBoxLegacySSHRouteName(box.GetName()), box.GetName())

	if opts.SSHGatewayName == "" || len(userKeys) == 0 {
		return r.deleteProjected(ctx, cache.GVRSSHRoutes, box.GetNamespace(), name, box.GetName())
	}
	sourceCIDRs := devBoxSourceCIDRs(box)
	route := compiler.CompileDevBoxSSHRoute(box, opts.SSHGatewayName, opts.SSHGatewayNamespace, userKeys, sourceCIDRs)
	if route == nil {
		return r.deleteProjected(ctx, cache.GVRSSHRoutes, box.GetNamespace(), name, box.GetName())
	}
	_, err := r.ssa.ApplyProjection(ctx, cache.GVRSSHRoutes, box.GetNamespace(), route)
	return err
}

func (r *Reconciler) projectDevBoxHTTP(
	ctx context.Context,
	box *unstructured.Unstructured,
	opts *compiler.DevBoxAccessOptions,
) error {
	mode := compiler.ResolveDevBoxHTTPMode(
		opts.HTTPMode,
		r.cache.HasKind("gateway.networking.k8s.io", "httproutes"),
		r.cache.HasKind("networking.k8s.io", "ingresses"),
	)
	bundle := compiler.CompileDevBoxHTTPAccess(box, opts, mode)

	desired := map[schema.GroupVersionResource]map[string]bool{
		cache.GVRHTTPRoutes: {},
		cache.GVRGRPCRoutes: {},
		cache.GVRIngresses:  {},
	}
	apply := func(gvr schema.GroupVersionResource, objs []*unstructured.Unstructured) error {
		if !r.cache.HasKind(gvr.Group, gvr.Resource) {
			return nil
		}
		for _, obj := range objs {
			desired[gvr][obj.GetName()] = true
			if _, err := r.ssa.ApplyProjection(ctx, gvr, box.GetNamespace(), obj); err != nil {
				return err
			}
		}
		return nil
	}
	if err := apply(cache.GVRHTTPRoutes, bundle.HTTPRoutes); err != nil {
		return err
	}
	if err := apply(cache.GVRGRPCRoutes, bundle.GRPCRoutes); err != nil {
		return err
	}
	if err := apply(cache.GVRIngresses, bundle.Ingresses); err != nil {
		return err
	}

	for gvr, keep := range desired {
		if !r.cache.HasKind(gvr.Group, gvr.Resource) {
			continue
		}
		if err := r.pruneDevBoxObjects(ctx, gvr, box.GetNamespace(), box.GetName(), keep); err != nil {
			return err
		}
	}
	return nil
}

// pruneDevBoxObjects deletes companions this gateway created for box that the
// current spec no longer needs.
func (r *Reconciler) pruneDevBoxObjects(
	ctx context.Context,
	gvr schema.GroupVersionResource,
	ns, devboxName string,
	keep map[string]bool,
) error {
	items, err := r.cache.List(ctx, gvr, ns)
	if err != nil {
		return err
	}
	for i := range items {
		item := &items[i]
		if keep[item.GetName()] || !ownedByDevBox(item, devboxName) {
			continue
		}
		if _, err := r.ssa.DeleteIfExists(ctx, gvr, ns, item.GetName()); err != nil {
			return err
		}
	}
	return nil
}

func (r *Reconciler) deleteProjected(ctx context.Context, gvr schema.GroupVersionResource, ns, name, devboxName string) error {
	if !r.cache.HasKind(gvr.Group, gvr.Resource) {
		return nil
	}
	obj, err := r.cache.Get(ctx, gvr, ns, name)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return err
	}
	if !ownedByDevBox(obj, devboxName) {
		return nil
	}
	_, err = r.ssa.DeleteIfExists(ctx, gvr, ns, name)
	return err
}

// WithdrawDevBoxAccess removes companions this gateway created for a DevBox
// that is being deleted. OwnerReferences already cascade them, but deleting
// eagerly keeps a recreated DevBox from briefly inheriting stale routes.
func (r *Reconciler) WithdrawDevBoxAccess(ctx context.Context, ns, name string) {
	if r == nil || r.cache == nil || r.ssa == nil || ns == "" || name == "" {
		return
	}
	for _, gvr := range []schema.GroupVersionResource{
		cache.GVRSSHRoutes, cache.GVRHTTPRoutes, cache.GVRGRPCRoutes, cache.GVRIngresses,
	} {
		if !r.cache.HasKind(gvr.Group, gvr.Resource) {
			continue
		}
		_ = r.pruneDevBoxObjects(ctx, gvr, ns, name, nil)
	}
}

// devBoxSSHIdentityKey reads the gateway's public key. It is tolerant of a
// missing Secret: the gateway creates it on first use, and the periodic
// reconciler sweeps again once it exists.
func (r *Reconciler) devBoxSSHIdentityKey(ctx context.Context, namespace string) string {
	if r.cs == nil {
		return ""
	}
	if namespace == "" {
		namespace = r.systemNS
	}
	secret, err := r.cs.CoreV1().Secrets(namespace).Get(ctx, compiler.DevBoxSSHIdentitySecretName, metav1.GetOptions{})
	if err != nil {
		if !apierrors.IsNotFound(err) {
			r.log.Debug("reconciler: read SSH identity secret failed", "namespace", namespace, "err", err)
		}
		return ""
	}
	raw, ok := secret.Data[compiler.DevBoxSSHIdentityPublicKey]
	if !ok {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func devBoxSourceCIDRs(box *unstructured.Unstructured) []string {
	raw := strings.TrimSpace(box.GetAnnotations()["kubeport.scclabs.dev/ssh-cidrs"])
	if raw == "" {
		return nil
	}
	out := make([]string, 0, 4)
	for _, part := range strings.Split(raw, ",") {
		if cidr := strings.TrimSpace(part); cidr != "" {
			out = append(out, cidr)
		}
	}
	return out
}

func legacyGatewayRef(box *unstructured.Unstructured) bool {
	if box == nil {
		return false
	}
	ref, found, _ := unstructured.NestedMap(box.Object, "spec", "access", "ssh", "gatewayRef")
	if !found {
		return false
	}
	name, _ := ref["name"].(string)
	return strings.TrimSpace(name) != ""
}

func ownedByDevBox(obj *unstructured.Unstructured, name string) bool {
	if obj == nil {
		return false
	}
	labels := obj.GetLabels()
	return labels[wellknown.LabelManagedBy] == wellknown.ManagedByValue &&
		labels[wellknown.LabelParentKind] == "DevBox" &&
		labels[wellknown.LabelParentName] == name
}
