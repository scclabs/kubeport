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

package k8sproxy

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

// strippedMetadataFields are Kubernetes control-plane machinery fields removed
// from proxied CRD/PVC JSON responses by default so internal platform callers
// do not receive bulky Server-Side Apply / GC / deprecated boilerplate.
// Callers may pass ?includeManagedFields=true to receive raw responses verbatim.
var strippedMetadataFields = []string{
	"managedFields",
	"selfLink",
	"clusterName",
	"finalizers",
	"ownerReferences",
	"deletionGracePeriodSeconds",
}

const kubectlLastAppliedAnnotation = "kubectl.kubernetes.io/last-applied-configuration"

// isJSONContentType reports whether an HTTP Content-Type header carries JSON.
func isJSONContentType(ct string) bool {
	ct = strings.ToLower(ct)
	return strings.Contains(ct, "application/json") || strings.Contains(ct, "+json")
}

// sanitizeJSONBody strips Kubernetes management metadata from a single resource
// or a List envelope while preserving integer precision (json.Number) and
// leaving spec/status completely untouched. Non-object JSON passes through
// unmodified.
func sanitizeJSONBody(raw []byte) []byte {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return raw
	}
	obj, ok := decodeJSONObject(trimmed)
	if !ok {
		return raw
	}
	if !pruneResourceObject(obj) {
		return raw
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return raw
	}
	return out
}

// flushSanitizedWatch streams an upstream NDJSON watch response line by line,
// stripping Kubernetes management metadata from each event's "object" field
// before flushing immediately to the client.
func flushSanitizedWatch(w http.ResponseWriter, body io.Reader) {
	flusher, _ := w.(http.Flusher)
	reader := bufio.NewReaderSize(body, 32<<10)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			out := sanitizeWatchEventLine(line)
			if _, writeErr := w.Write(out); writeErr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				return
			}
			return
		}
	}
}

func sanitizeWatchEventLine(line []byte) []byte {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return line
	}
	ev, ok := decodeJSONObject(trimmed)
	if !ok {
		return line
	}
	inner, ok := ev["object"].(map[string]any)
	if !ok || !pruneResourceObject(inner) {
		return line
	}
	out, err := json.Marshal(ev)
	if err != nil {
		return line
	}
	return append(out, '\n')
}

func decodeJSONObject(raw []byte) (map[string]any, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return nil, false
	}
	return obj, true
}

func pruneResourceObject(obj map[string]any) bool {
	changed := false
	if meta, ok := obj["metadata"].(map[string]any); ok {
		if pruneMetadata(meta) {
			changed = true
		}
	}
	if items, ok := obj["items"].([]any); ok {
		for _, rawItem := range items {
			if item, ok := rawItem.(map[string]any); ok {
				if meta, ok := item["metadata"].(map[string]any); ok {
					if pruneMetadata(meta) {
						changed = true
					}
				}
			}
		}
	}
	return changed
}

func pruneMetadata(meta map[string]any) bool {
	changed := false
	for _, field := range strippedMetadataFields {
		if _, exists := meta[field]; exists {
			delete(meta, field)
			changed = true
		}
	}
	if ann, ok := meta["annotations"].(map[string]any); ok {
		if _, exists := ann[kubectlLastAppliedAnnotation]; exists {
			delete(ann, kubectlLastAppliedAnnotation)
			if len(ann) == 0 {
				delete(meta, "annotations")
			}
			changed = true
		}
	}
	return changed
}
