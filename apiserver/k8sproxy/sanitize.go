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
	"errors"
	"io"
	"net/http"
	"strings"
)

const (
	kubectlLastAppliedAnnotation = "kubectl.kubernetes.io/last-applied-configuration"
	maxWatchLineBytes            = 4 << 20
)

func isStrippedMetaKey(key string) bool {
	switch key {
	case "managedFields",
		"selfLink",
		"clusterName",
		"finalizers",
		"ownerReferences",
		"deletionGracePeriodSeconds":
		return true
	default:
		return false
	}
}

// isJSONContentType reports whether an HTTP Content-Type header carries JSON.
func isJSONContentType(ct string) bool {
	ct = strings.ToLower(ct)
	return strings.Contains(ct, "application/json") || strings.Contains(ct, "+json")
}

// sanitizeJSONBody strips Kubernetes management metadata from a single resource
// or a List envelope in a single zero-reflection byte pass, preserving exact
// numeric precision and allocating at most one output byte slice.
func sanitizeJSONBody(raw []byte) []byte {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' || !hasAnyStrippedKey(trimmed) {
		return raw
	}
	out := make([]byte, 0, len(trimmed))
	out, end, changed, ok := copyResourceOrListObject(out, trimmed, 0)
	if !ok || skipWS(trimmed, end) != len(trimmed) || !changed {
		return raw
	}
	return out
}

func hasAnyStrippedKey(raw []byte) bool {
	for i := 0; i < len(raw); {
		rel := bytes.IndexByte(raw[i:], '"')
		if rel < 0 {
			return false
		}
		pos := i + rel + 1
		if pos >= len(raw) {
			return false
		}
		rem := raw[pos:]
		switch rem[0] {
		case 'm':
			if bytes.HasPrefix(rem, []byte(`managedFields"`)) {
				return true
			}
		case 's':
			if bytes.HasPrefix(rem, []byte(`selfLink"`)) {
				return true
			}
		case 'c':
			if bytes.HasPrefix(rem, []byte(`clusterName"`)) {
				return true
			}
		case 'f':
			if bytes.HasPrefix(rem, []byte(`finalizers"`)) {
				return true
			}
		case 'o':
			if bytes.HasPrefix(rem, []byte(`ownerReferences"`)) {
				return true
			}
		case 'd':
			if bytes.HasPrefix(rem, []byte(`deletionGracePeriodSeconds"`)) {
				return true
			}
		case 'k':
			if bytes.HasPrefix(rem, []byte(`kubectl.kubernetes.io`)) {
				return true
			}
		}
		i = pos
	}
	return false
}

func skipWS(b []byte, i int) int {
	for i < len(b) {
		switch b[i] {
		case ' ', '\t', '\r', '\n':
			i++
		default:
			return i
		}
	}
	return i
}

// scanJSONString scans a JSON string literal starting at b[i] == '"', returning
// the unescaped content (zero-alloc slice when no backslash escapes appear),
// the index immediately after the closing quote, and ok.
func scanJSONString(b []byte, i int) (val string, next int, ok bool) {
	if i >= len(b) || b[i] != '"' {
		return "", 0, false
	}
	start := i + 1
	hasEscape := false
	for j := start; j < len(b); j++ {
		c := b[j]
		if c == '\\' {
			hasEscape = true
			j++
			if j >= len(b) {
				return "", 0, false
			}
			continue
		}
		if c == '"' {
			if !hasEscape {
				return string(b[start:j]), j + 1, true
			}
			return unescapeSimple(b[start:j]), j + 1, true
		}
		if c < 0x20 {
			return "", 0, false
		}
	}
	return "", 0, false
}

func unescapeSimple(b []byte) string {
	var out strings.Builder
	out.Grow(len(b))
	for i := 0; i < len(b); i++ {
		if b[i] == '\\' && i+1 < len(b) {
			i++
			out.WriteByte(b[i])
			continue
		}
		out.WriteByte(b[i])
	}
	return out.String()
}

// skipJSONValue advances past any valid JSON value starting at b[i].
func skipJSONValue(b []byte, i int) (int, bool) {
	i = skipWS(b, i)
	if i >= len(b) {
		return 0, false
	}
	switch b[i] {
	case '"':
		_, next, ok := scanJSONString(b, i)
		return next, ok
	case '{':
		i = skipWS(b, i+1)
		if i < len(b) && b[i] == '}' {
			return i + 1, true
		}
		for {
			i = skipWS(b, i)
			_, nextKey, ok := scanJSONString(b, i)
			if !ok {
				return 0, false
			}
			i = skipWS(b, nextKey)
			if i >= len(b) || b[i] != ':' {
				return 0, false
			}
			nextVal, ok := skipJSONValue(b, i+1)
			if !ok {
				return 0, false
			}
			i = skipWS(b, nextVal)
			if i >= len(b) {
				return 0, false
			}
			if b[i] == '}' {
				return i + 1, true
			}
			if b[i] != ',' {
				return 0, false
			}
			i++
		}
	case '[':
		i = skipWS(b, i+1)
		if i < len(b) && b[i] == ']' {
			return i + 1, true
		}
		for {
			nextVal, ok := skipJSONValue(b, i)
			if !ok {
				return 0, false
			}
			i = skipWS(b, nextVal)
			if i >= len(b) {
				return 0, false
			}
			if b[i] == ']' {
				return i + 1, true
			}
			if b[i] != ',' {
				return 0, false
			}
			i++
		}
	case 't':
		if i+4 <= len(b) && string(b[i:i+4]) == "true" {
			return i + 4, true
		}
		return 0, false
	case 'f':
		if i+5 <= len(b) && string(b[i:i+5]) == "false" {
			return i + 5, true
		}
		return 0, false
	case 'n':
		if i+4 <= len(b) && string(b[i:i+4]) == "null" {
			return i + 4, true
		}
		return 0, false
	default:
		// Number literal.
		start := i
		for i < len(b) {
			c := b[i]
			if (c >= '0' && c <= '9') || c == '-' || c == '+' || c == '.' || c == 'e' || c == 'E' {
				i++
				continue
			}
			break
		}
		return i, i > start
	}
}

// appendCompactJSON appends b[start:end] into dst while eliding insignificant
// JSON whitespace outside string literals.
func appendCompactJSON(dst, src []byte) []byte {
	inStr := false
	for i := 0; i < len(src); i++ {
		c := src[i]
		if inStr {
			dst = append(dst, c)
			if c == '\\' && i+1 < len(src) {
				i++
				dst = append(dst, src[i])
				continue
			}
			if c == '"' {
				inStr = false
			}
			continue
		}
		switch c {
		case ' ', '\t', '\r', '\n':
			continue
		case '"':
			inStr = true
			dst = append(dst, c)
		default:
			dst = append(dst, c)
		}
	}
	return dst
}

func copyResourceOrListObject(dst, b []byte, i int) (out []byte, next int, changed, ok bool) {
	i = skipWS(b, i)
	if i >= len(b) || b[i] != '{' {
		return dst, 0, false, false
	}
	dst = append(dst, '{')
	i = skipWS(b, i+1)
	if i < len(b) && b[i] == '}' {
		return append(dst, '}'), i + 1, false, true
	}
	wroteField := false
	for {
		i = skipWS(b, i)
		keyStart := i
		key, keyEnd, strOK := scanJSONString(b, i)
		if !strOK {
			return dst, 0, false, false
		}
		i = skipWS(b, keyEnd)
		if i >= len(b) || b[i] != ':' {
			return dst, 0, false, false
		}
		valStart := skipWS(b, i+1)

		switch key {
		case "metadata":
			if wroteField {
				dst = append(dst, ',')
			}
			dst = append(dst, b[keyStart:keyEnd]...)
			dst = append(dst, ':')
			var c bool
			var mOK bool
			dst, i, c, mOK = copyMetadataObject(dst, b, valStart)
			if !mOK {
				return dst, 0, false, false
			}
			if c {
				changed = true
			}
			wroteField = true
		case "items":
			if valStart < len(b) && b[valStart] == '[' {
				if wroteField {
					dst = append(dst, ',')
				}
				dst = append(dst, b[keyStart:keyEnd]...)
				dst = append(dst, ':')
				var c bool
				var aOK bool
				dst, i, c, aOK = copyItemsArray(dst, b, valStart)
				if !aOK {
					return dst, 0, false, false
				}
				if c {
					changed = true
				}
				wroteField = true
				break
			}
			fallthrough
		case "object":
			if valStart < len(b) && b[valStart] == '{' {
				if wroteField {
					dst = append(dst, ',')
				}
				dst = append(dst, b[keyStart:keyEnd]...)
				dst = append(dst, ':')
				var c bool
				var oOK bool
				dst, i, c, oOK = copyResourceOrListObject(dst, b, valStart)
				if !oOK {
					return dst, 0, false, false
				}
				if c {
					changed = true
				}
				wroteField = true
				break
			}
			fallthrough
		default:
			valEnd, vOK := skipJSONValue(b, valStart)
			if !vOK {
				return dst, 0, false, false
			}
			if wroteField {
				dst = append(dst, ',')
			}
			dst = append(dst, b[keyStart:keyEnd]...)
			dst = append(dst, ':')
			dst = appendCompactJSON(dst, b[valStart:valEnd])
			i = valEnd
			wroteField = true
		}

		i = skipWS(b, i)
		if i >= len(b) {
			return dst, 0, false, false
		}
		if b[i] == '}' {
			return append(dst, '}'), i + 1, changed, true
		}
		if b[i] != ',' {
			return dst, 0, false, false
		}
		i++
	}
}

func copyItemsArray(dst, b []byte, i int) (out []byte, next int, changed, ok bool) {
	i = skipWS(b, i)
	if i >= len(b) || b[i] != '[' {
		return dst, 0, false, false
	}
	dst = append(dst, '[')
	i = skipWS(b, i+1)
	if i < len(b) && b[i] == ']' {
		return append(dst, ']'), i + 1, false, true
	}
	first := true
	for {
		i = skipWS(b, i)
		if !first {
			dst = append(dst, ',')
		}
		first = false
		if i < len(b) && b[i] == '{' {
			var c bool
			var itemOK bool
			dst, i, c, itemOK = copyResourceOrListObject(dst, b, i)
			if !itemOK {
				return dst, 0, false, false
			}
			if c {
				changed = true
			}
		} else {
			end, vOK := skipJSONValue(b, i)
			if !vOK {
				return dst, 0, false, false
			}
			dst = appendCompactJSON(dst, b[i:end])
			i = end
		}
		i = skipWS(b, i)
		if i >= len(b) {
			return dst, 0, false, false
		}
		if b[i] == ']' {
			return append(dst, ']'), i + 1, changed, true
		}
		if b[i] != ',' {
			return dst, 0, false, false
		}
		i++
	}
}

func copyMetadataObject(dst, b []byte, i int) (out []byte, next int, changed, ok bool) {
	i = skipWS(b, i)
	if i >= len(b) || b[i] != '{' {
		valEnd, vOK := skipJSONValue(b, i)
		if !vOK {
			return dst, 0, false, false
		}
		return appendCompactJSON(dst, b[i:valEnd]), valEnd, false, true
	}
	dst = append(dst, '{')
	i = skipWS(b, i+1)
	if i < len(b) && b[i] == '}' {
		return append(dst, '}'), i + 1, false, true
	}
	wroteField := false
	for {
		i = skipWS(b, i)
		keyStart := i
		key, keyEnd, strOK := scanJSONString(b, i)
		if !strOK {
			return dst, 0, false, false
		}
		i = skipWS(b, keyEnd)
		if i >= len(b) || b[i] != ':' {
			return dst, 0, false, false
		}
		valStart := skipWS(b, i+1)

		switch {
		case isStrippedMetaKey(key):
			valEnd, vOK := skipJSONValue(b, valStart)
			if !vOK {
				return dst, 0, false, false
			}
			changed = true
			i = valEnd
		case key == "annotations" && valStart < len(b) && b[valStart] == '{':
			checkpoint := len(dst)
			if wroteField {
				dst = append(dst, ',')
			}
			dst = append(dst, b[keyStart:keyEnd]...)
			dst = append(dst, ':')
			var annChanged, annEmpty, annOK bool
			dst, i, annChanged, annEmpty, annOK = copyAnnotationsObject(dst, b, valStart)
			if !annOK {
				return dst, 0, false, false
			}
			if annChanged {
				changed = true
			}
			if annChanged && annEmpty {
				// Drop `"annotations":{}` when last-applied-configuration was its only entry.
				dst = dst[:checkpoint]
			} else {
				wroteField = true
			}
		default:
			valEnd, vOK := skipJSONValue(b, valStart)
			if !vOK {
				return dst, 0, false, false
			}
			if wroteField {
				dst = append(dst, ',')
			}
			dst = append(dst, b[keyStart:keyEnd]...)
			dst = append(dst, ':')
			dst = appendCompactJSON(dst, b[valStart:valEnd])
			i = valEnd
			wroteField = true
		}

		i = skipWS(b, i)
		if i >= len(b) {
			return dst, 0, false, false
		}
		if b[i] == '}' {
			return append(dst, '}'), i + 1, changed, true
		}
		if b[i] != ',' {
			return dst, 0, false, false
		}
		i++
	}
}

func copyAnnotationsObject(dst, b []byte, i int) (out []byte, next int, changed, empty, ok bool) {
	i = skipWS(b, i)
	if i >= len(b) || b[i] != '{' {
		return dst, 0, false, false, false
	}
	dst = append(dst, '{')
	i = skipWS(b, i+1)
	if i < len(b) && b[i] == '}' {
		return append(dst, '}'), i + 1, false, true, true
	}
	wroteField := false
	for {
		i = skipWS(b, i)
		keyStart := i
		key, keyEnd, strOK := scanJSONString(b, i)
		if !strOK {
			return dst, 0, false, false, false
		}
		i = skipWS(b, keyEnd)
		if i >= len(b) || b[i] != ':' {
			return dst, 0, false, false, false
		}
		valStart := skipWS(b, i+1)
		valEnd, vOK := skipJSONValue(b, valStart)
		if !vOK {
			return dst, 0, false, false, false
		}

		if key == kubectlLastAppliedAnnotation {
			changed = true
		} else {
			if wroteField {
				dst = append(dst, ',')
			}
			dst = append(dst, b[keyStart:keyEnd]...)
			dst = append(dst, ':')
			dst = appendCompactJSON(dst, b[valStart:valEnd])
			wroteField = true
		}
		i = skipWS(b, valEnd)
		if i >= len(b) {
			return dst, 0, false, false, false
		}
		if b[i] == '}' {
			return append(dst, '}'), i + 1, changed, !wroteField, true
		}
		if b[i] != ',' {
			return dst, 0, false, false, false
		}
		i++
	}
}

// readBoundedLine reads one '\n'-delimited watch event bounded to maxBytes so a
// malformed or oversized watch frame cannot exhaust gateway memory.
func readBoundedLine(r *bufio.Reader, maxBytes int) ([]byte, error) {
	line, err := r.ReadSlice('\n')
	if err == nil {
		return line, nil
	}
	if !errors.Is(err, bufio.ErrBufferFull) {
		return line, err
	}
	var buf []byte
	buf = append(buf, line...)
	for errors.Is(err, bufio.ErrBufferFull) {
		if len(buf) > maxBytes {
			return nil, errors.New("watch event exceeds maximum line size")
		}
		var frag []byte
		frag, err = r.ReadSlice('\n')
		buf = append(buf, frag...)
	}
	if len(buf) > maxBytes {
		return nil, errors.New("watch event exceeds maximum line size")
	}
	return buf, err
}

// flushSanitizedWatch streams an upstream NDJSON watch response line by line
// with bounded per-line memory and zero-reflection sanitization.
func flushSanitizedWatch(w http.ResponseWriter, body io.Reader, prune bool) {
	flusher, _ := w.(http.Flusher)
	reader := bufio.NewReaderSize(body, 32<<10)
	for {
		line, err := readBoundedLine(reader, maxWatchLineBytes)
		if len(line) > 0 {
			out := processWatchEventLine(line, prune)
			if len(out) > 0 {
				if _, writeErr := w.Write(out); writeErr != nil {
					return
				}
				if flusher != nil {
					flusher.Flush()
				}
			}
		}
		if err != nil {
			return
		}
	}
}

func processWatchEventLine(line []byte, prune bool) []byte {
	if !prune {
		return line
	}
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 || trimmed[0] != '{' || !hasAnyStrippedKey(trimmed) {
		return line
	}
	cleaned := sanitizeJSONBody(trimmed)
	if len(cleaned) == len(trimmed) && bytes.Equal(cleaned, trimmed) {
		return line
	}
	return append(cleaned, '\n')
}
