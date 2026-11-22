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

package wellknown

import (
	"encoding/json"
	"maps"
	"strings"
)

// ExtractExternalLabels reads opaque upstream product labels from an object's
// annotations. Both JSON-encoded AnnotationExternalLabels and per-key
// ExternalLabelAnnotationPrefix annotations are supported; per-key annotations
// take precedence on key conflicts. Returns nil when no external labels exist.
func ExtractExternalLabels(annotations map[string]string) map[string]string {
	if len(annotations) == 0 {
		return nil
	}
	var out map[string]string
	if raw := strings.TrimSpace(annotations[AnnotationExternalLabels]); raw != "" {
		var parsed map[string]string
		if err := json.Unmarshal([]byte(raw), &parsed); err == nil && len(parsed) > 0 {
			out = make(map[string]string, len(parsed))
			for k, v := range parsed {
				if k != "" {
					out[k] = v
				}
			}
		}
	}
	for k, v := range annotations {
		if !strings.HasPrefix(k, ExternalLabelAnnotationPrefix) {
			continue
		}
		short := strings.TrimPrefix(k, ExternalLabelAnnotationPrefix)
		if short == "" {
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		out[short] = v
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ApplyExternalLabels writes opaque upstream product labels into an annotation
// map using ExternalLabelAnnotationPrefix, returning the updated map without
// mutating the caller's input map.
func ApplyExternalLabels(annotations, external map[string]string) map[string]string {
	if len(external) == 0 {
		return annotations
	}
	out := make(map[string]string, len(annotations)+len(external))
	maps.Copy(out, annotations)
	for k, v := range external {
		if k == "" {
			continue
		}
		out[ExternalLabelAnnotationPrefix+k] = v
	}
	return out
}

// CloneStringMap returns a shallow copy of m, or nil if m is empty.
func CloneStringMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	maps.Copy(out, m)
	return out
}
