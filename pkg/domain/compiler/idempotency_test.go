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
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestCanonicalJSONHashAndCheckIdempotency(t *testing.T) {
	h1 := CanonicalJSONHash([]byte(`{ "b": 2, "a": {"y": 1, "x": 0} }`))
	h2 := CanonicalJSONHash([]byte(`{"a":{"x":0,"y":1},"b":2}`))
	if h1 != h2 {
		t.Fatalf("canonical hashes differ: %s != %s", h1, h2)
	}
	h3 := CanonicalJSONHash([]byte(`{"a":{"x":0,"y":9},"b":2}`))
	if h1 == h3 {
		t.Fatal("different JSON payloads produced identical hash")
	}

	if got := CheckIdempotency(nil, "k1", h1); got != IdempotencyProceed {
		t.Fatalf("nil existing = %v, want Proceed", got)
	}

	obj := &unstructured.Unstructured{Object: map[string]any{}}
	if got := CheckIdempotency(obj, "k1", h1); got != IdempotencyAlreadyExists {
		t.Fatalf("unannotated existing = %v, want AlreadyExists", got)
	}

	SetIdempotencyAnnotations(obj, "k1", h1)
	if got := CheckIdempotency(obj, "k1", h1); got != IdempotencyReplay {
		t.Fatalf("matching key+hash = %v, want Replay", got)
	}
	if got := CheckIdempotency(obj, "k1", h3); got != IdempotencyConflict {
		t.Fatalf("matching key + mismatched hash = %v, want Conflict", got)
	}
	if got := CheckIdempotency(obj, "k2", h1); got != IdempotencyAlreadyExists {
		t.Fatalf("different key = %v, want AlreadyExists", got)
	}
}
