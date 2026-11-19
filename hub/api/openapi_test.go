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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/scclabs/kubeport/pkg/kinds"
)

// TestEveryKindIsDocumented is the property the generated document exists
// for: adding a CRD to the kind table must put it on the wire, not require a
// second edit in the OpenAPI file.
func TestEveryKindIsDocumented(t *testing.T) {
	doc := Build()
	paths, ok := doc["paths"].(map[string]any)
	if !ok {
		t.Fatal("no paths")
	}
	schemas := doc["components"].(map[string]any)["schemas"].(map[string]any)
	for i := range kinds.Kinds {
		k := &kinds.Kinds[i]
		for _, p := range []string{"/api/v1/" + k.Plural, "/api/v1/" + k.Plural + "/{name}"} {
			if _, ok := paths[p]; !ok {
				t.Fatalf("%s is missing from the document", p)
			}
		}
		if _, ok := schemas[k.Kind]; !ok {
			t.Fatalf("%s has no schema", k.Kind)
		}
	}
}

// TestHandlerSerializes proves the document is JSON-serialisable — a map with
// a non-marshalable value would build fine and fail only in production.
func TestHandlerSerializes(t *testing.T) {
	rec := httptest.NewRecorder()
	Handler()(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/openapi.json", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if doc["openapi"] != "3.1.0" {
		t.Fatalf("openapi version = %v", doc["openapi"])
	}
}
