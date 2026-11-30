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

package compiler

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/scclabs/kubeport/pkg/wellknown"
)

// IdempotencyOutcome classifies a stateless Idempotency-Key check against an
// existing Kubernetes object.
type IdempotencyOutcome int

const (
	// IdempotencyProceed means no conflicting object exists; proceed with creation.
	IdempotencyProceed IdempotencyOutcome = iota
	// IdempotencyReplay means the existing object carries the same key and payload hash.
	IdempotencyReplay
	// IdempotencyConflict means the existing object carries the same key with a different payload hash.
	IdempotencyConflict
	// IdempotencyAlreadyExists means an object with the same name already exists without this key.
	IdempotencyAlreadyExists
)

// CanonicalJSONHash computes a deterministic SHA-256 hex digest of a JSON
// payload (independent of key order or whitespace). Non-JSON inputs fall back
// to hashing trimmed bytes.
func CanonicalJSONHash(raw []byte) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		sum := sha256.Sum256(nil)
		return hex.EncodeToString(sum[:])
	}
	var parsed any
	if err := json.Unmarshal(trimmed, &parsed); err == nil {
		if canonical, mErr := json.Marshal(parsed); mErr == nil {
			sum := sha256.Sum256(canonical)
			return hex.EncodeToString(sum[:])
		}
	}
	sum := sha256.Sum256(trimmed)
	return hex.EncodeToString(sum[:])
}

// CheckIdempotency compares an incoming Idempotency-Key and canonical request
// hash against annotations persisted on existing.
func CheckIdempotency(existing *unstructured.Unstructured, idemKey, reqHash string) IdempotencyOutcome {
	if existing == nil {
		return IdempotencyProceed
	}
	if idemKey == "" {
		return IdempotencyAlreadyExists
	}
	ann := existing.GetAnnotations()
	if len(ann) == 0 {
		return IdempotencyAlreadyExists
	}
	storedKey := ann[wellknown.AnnotationIdempotencyKey]
	if storedKey == "" || storedKey != idemKey {
		return IdempotencyAlreadyExists
	}
	storedHash := ann[wellknown.AnnotationIdempotencyHash]
	if storedHash != "" && reqHash != "" && storedHash != reqHash {
		return IdempotencyConflict
	}
	return IdempotencyReplay
}

// SetIdempotencyAnnotations attaches the idempotency key and canonical payload
// digest onto obj when idemKey is non-empty.
func SetIdempotencyAnnotations(obj *unstructured.Unstructured, idemKey, reqHash string) {
	if obj == nil || idemKey == "" {
		return
	}
	ann := obj.GetAnnotations()
	if ann == nil {
		ann = map[string]string{}
	}
	ann[wellknown.AnnotationIdempotencyKey] = idemKey
	if reqHash != "" {
		ann[wellknown.AnnotationIdempotencyHash] = reqHash
	}
	obj.SetAnnotations(ann)
}

func buildAnnotationsAny(actor string, external, extra map[string]string) map[string]any {
	merged := map[string]string{}
	if actor != "" {
		merged[wellknown.AnnotationCreatedBy] = actor
	}
	for k, v := range extra {
		if k != "" && v != "" {
			merged[k] = v
		}
	}
	merged = wellknown.ApplyExternalLabels(merged, external)
	if len(merged) == 0 {
		return nil
	}
	out := make(map[string]any, len(merged))
	for k, v := range merged {
		out[k] = v
	}
	return out
}
