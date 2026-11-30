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

// Package ssa implements split-fieldManager Server-Side Apply execution and
// stateless Kubernetes-annotation idempotency for kp-apiserver.
package ssa

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/domain/compiler"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

// Executor runs Server-Side Apply, merge patches, and stateless idempotent creates.
type Executor struct {
	dyn dynamic.Interface
}

// NewExecutor creates an Executor backed by dyn.
func NewExecutor(dyn dynamic.Interface) *Executor {
	return &Executor{dyn: dyn}
}

// Apply performs a forced Server-Side Apply for obj under fieldManager.
func (e *Executor) Apply(
	ctx context.Context,
	gvr schema.GroupVersionResource,
	ns string,
	obj *unstructured.Unstructured,
	fieldManager string,
	dryRun bool,
) (*unstructured.Unstructured, error) {
	if obj == nil || obj.GetName() == "" {
		return nil, api.BadRequest("object metadata.name is required for apply", "")
	}
	payload, err := json.Marshal(obj.Object)
	if err != nil {
		return nil, api.BadRequest("encode manifest: "+err.Error(), "")
	}
	force := true
	opts := metav1.PatchOptions{
		FieldManager: fieldManager,
		Force:        &force,
	}
	if dryRun {
		opts.DryRun = []string{metav1.DryRunAll}
	}
	return e.resource(gvr, ns).Patch(ctx, obj.GetName(), types.ApplyPatchType, payload, opts)
}

// ApplyCore applies user-owned core fields under wellknown.FieldManagerCore.
func (e *Executor) ApplyCore(ctx context.Context, gvr schema.GroupVersionResource, ns string, obj *unstructured.Unstructured) (*unstructured.Unstructured, error) {
	return e.Apply(ctx, gvr, ns, obj, wellknown.FieldManagerCore, false)
}

// ApplyInstanceType applies flavor/scheduling fields under wellknown.FieldManagerInstanceType.
func (e *Executor) ApplyInstanceType(ctx context.Context, gvr schema.GroupVersionResource, ns string, obj *unstructured.Unstructured) (*unstructured.Unstructured, error) {
	return e.Apply(ctx, gvr, ns, obj, wellknown.FieldManagerInstanceType, false)
}

// ApplyProjection applies gateway-projected companion objects under wellknown.FieldManagerProjection.
func (e *Executor) ApplyProjection(ctx context.Context, gvr schema.GroupVersionResource, ns string, obj *unstructured.Unstructured) (*unstructured.Unstructured, error) {
	return e.Apply(ctx, gvr, ns, obj, wellknown.FieldManagerProjection, false)
}

// CreateOrReplay performs a stateless idempotent creation check before applying
// obj via SSA under fieldManager. If an object with the same name already exists:
//   - matching Idempotency-Key + canonical hash -> returns (existing, true, nil)
//   - matching Idempotency-Key + mismatched hash -> returns 409 IDEMPOTENCY_CONFLICT
//   - missing/different Idempotency-Key -> returns 409 ALREADY_EXISTS
func (e *Executor) CreateOrReplay(
	ctx context.Context,
	gvr schema.GroupVersionResource,
	ns string,
	obj *unstructured.Unstructured,
	fieldManager string,
	idemKey string,
	reqHash string,
) (*unstructured.Unstructured, bool, error) {
	if obj == nil || obj.GetName() == "" {
		return nil, false, api.BadRequest("object metadata.name is required", "")
	}
	res := e.resource(gvr, ns)
	existing, err := res.Get(ctx, obj.GetName(), metav1.GetOptions{})
	if err == nil && existing != nil {
		switch compiler.CheckIdempotency(existing, idemKey, reqHash) {
		case compiler.IdempotencyReplay:
			return existing, true, nil
		case compiler.IdempotencyConflict:
			return nil, false, &api.Error{
				Status:  http.StatusConflict,
				Code:    api.CodeIdempotencyConflict,
				Message: "Idempotency-Key was already used with a different request payload",
				Hint:    "generate a fresh Idempotency-Key for a different request",
			}
		default:
			kindName := obj.GetKind()
			if kindName == "" {
				kindName = gvr.Resource
			}
			return nil, false, &api.Error{
				Status:  http.StatusConflict,
				Code:    api.CodeAlreadyExists,
				Message: fmt.Sprintf("%s %q already exists", kindName, obj.GetName()),
			}
		}
	}
	if err != nil && !apierrors.IsNotFound(err) {
		return nil, false, err
	}

	compiler.SetIdempotencyAnnotations(obj, idemKey, reqHash)
	applied, err := e.Apply(ctx, gvr, ns, obj, fieldManager, false)
	if err != nil {
		return nil, false, err
	}
	return applied, false, nil
}

// MergePatch applies a JSON Merge Patch to an existing object.
func (e *Executor) MergePatch(ctx context.Context, gvr schema.GroupVersionResource, ns, name string, patch any) (*unstructured.Unstructured, error) {
	raw, err := json.Marshal(patch)
	if err != nil {
		return nil, api.BadRequest("encode patch: "+err.Error(), "")
	}
	return e.resource(gvr, ns).Patch(ctx, name, types.MergePatchType, raw, metav1.PatchOptions{})
}

// DeleteIfExists deletes name if present, ignoring NotFound errors.
func (e *Executor) DeleteIfExists(ctx context.Context, gvr schema.GroupVersionResource, ns, name string) (bool, error) {
	err := e.resource(gvr, ns).Delete(ctx, name, metav1.DeleteOptions{})
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (e *Executor) resource(gvr schema.GroupVersionResource, ns string) dynamic.ResourceInterface {
	ri := e.dyn.Resource(gvr)
	if ns != "" {
		return ri.Namespace(ns)
	}
	return ri
}
