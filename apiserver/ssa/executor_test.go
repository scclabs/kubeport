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

package ssa

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/domain/compiler"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

func TestExecutorStatelessIdempotencyAcrossReplicas(t *testing.T) {
	var mu sync.Mutex
	objects := map[string]map[string]any{}
	fieldManagers := []string{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		key := r.URL.Path
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodGet:
			obj, ok := objects[key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"NotFound","code":404}`))
				return
			}
			_ = json.NewEncoder(w).Encode(obj)
		case http.MethodPatch:
			fieldManagers = append(fieldManagers, r.URL.Query().Get("fieldManager"))
			raw, _ := io.ReadAll(r.Body)
			var doc map[string]any
			_ = json.Unmarshal(raw, &doc)
			objects[key] = doc
			_ = json.NewEncoder(w).Encode(doc)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dyn1, err := dynamic.NewForConfig(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	dyn2, err := dynamic.NewForConfig(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	execReplica1 := NewExecutor(dyn1)
	execReplica2 := NewExecutor(dyn2)

	gvr := schema.GroupVersionResource{Group: "devbox.scclabs.dev", Version: "v1alpha1", Resource: "devboxes"}
	makeObj := func() *unstructured.Unstructured {
		return &unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "devbox.scclabs.dev/v1alpha1",
				"kind":       "DevBox",
				"metadata": map[string]any{
					"name":      "box-1",
					"namespace": "team-a",
				},
				"spec": map[string]any{"image": "ubuntu:24.04"},
			},
		}
	}

	hashA := compiler.CanonicalJSONHash([]byte(`{"name":"box-1","image":"ubuntu:24.04"}`))
	created, replayed, err := execReplica1.CreateOrReplay(t.Context(), gvr, "team-a", makeObj(), wellknown.FieldManagerCore, "idem-1", hashA)
	if err != nil || replayed || created.GetName() != "box-1" {
		t.Fatalf("first create = (%v, replayed=%v, err=%v)", created, replayed, err)
	}

	// Second independent replica sees annotations on Kubernetes object and replays cleanly.
	gotReplay, replayed2, err := execReplica2.CreateOrReplay(t.Context(), gvr, "team-a", makeObj(), wellknown.FieldManagerCore, "idem-1", hashA)
	if err != nil || !replayed2 || gotReplay.GetName() != "box-1" {
		t.Fatalf("replica 2 replay = (%v, replayed=%v, err=%v)", gotReplay, replayed2, err)
	}

	// Different payload hash with same Idempotency-Key returns 409 IDEMPOTENCY_CONFLICT.
	hashB := compiler.CanonicalJSONHash([]byte(`{"name":"box-1","image":"python:3.12"}`))
	_, _, errConflict := execReplica2.CreateOrReplay(t.Context(), gvr, "team-a", makeObj(), wellknown.FieldManagerCore, "idem-1", hashB)
	var apiErr *api.Error
	if !errors.As(errConflict, &apiErr) || apiErr.Code != api.CodeIdempotencyConflict || apiErr.Status != http.StatusConflict {
		t.Fatalf("expected 409 IDEMPOTENCY_CONFLICT, got %v", errConflict)
	}

	// Different Idempotency-Key returns 409 ALREADY_EXISTS.
	_, _, errExists := execReplica2.CreateOrReplay(t.Context(), gvr, "team-a", makeObj(), wellknown.FieldManagerCore, "idem-2", hashA)
	if !errors.As(errExists, &apiErr) || apiErr.Code != api.CodeAlreadyExists || apiErr.Status != http.StatusConflict {
		t.Fatalf("expected 409 ALREADY_EXISTS, got %v", errExists)
	}

	// InstanceType apply passes FieldManagerInstanceType.
	if _, err := execReplica1.ApplyInstanceType(t.Context(), gvr, "team-a", makeObj()); err != nil {
		t.Fatalf("ApplyInstanceType: %v", err)
	}
	if len(fieldManagers) != 2 || fieldManagers[0] != wellknown.FieldManagerCore || fieldManagers[1] != wellknown.FieldManagerInstanceType {
		t.Fatalf("unexpected fieldManagers = %v", fieldManagers)
	}
}
