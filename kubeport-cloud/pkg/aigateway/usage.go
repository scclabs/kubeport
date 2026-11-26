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

package aigateway

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode"

	"github.com/scclabs/kubeport/kubeport-cloud/pkg/pricing"
)

// ParseRequestMeta extracts model, streaming flag, and prompt text for fallback estimation,
// and injects stream_options.include_usage=true when streaming without explicit stream_options.
func ParseRequestMeta(body []byte) (model string, stream bool, promptText string, rewrittenBody []byte, err error) {
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		return "", false, "", nil, fmt.Errorf("invalid JSON request body: %w", err)
	}
	if m, ok := doc["model"].(string); ok {
		model = strings.TrimSpace(m)
	}
	if s, ok := doc["stream"].(bool); ok {
		stream = s
	}

	promptText = extractPromptText(doc)
	rewrittenBody = body
	if stream {
		so, hasSO := doc["stream_options"].(map[string]any)
		if !hasSO {
			doc["stream_options"] = map[string]any{"include_usage": true}
			rewrittenBody, _ = json.Marshal(doc)
		} else if _, set := so["include_usage"]; !set {
			so["include_usage"] = true
			rewrittenBody, _ = json.Marshal(doc)
		}
	}
	return model, stream, promptText, rewrittenBody, nil
}

// RewriteModel replaces the JSON body's "model" field when upstreamModel overrides it.
func RewriteModel(body []byte, upstreamModel string) []byte {
	upstreamModel = strings.TrimSpace(upstreamModel)
	if upstreamModel == "" {
		return body
	}
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		return body
	}
	doc["model"] = upstreamModel
	out, err := json.Marshal(doc)
	if err != nil {
		return body
	}
	return out
}

func extractPromptText(doc map[string]any) string {
	var parts []string
	if msgs, ok := doc["messages"].([]any); ok {
		for _, item := range msgs {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			appendTextValue(&parts, m["content"])
		}
	}
	appendTextValue(&parts, doc["prompt"])
	appendTextValue(&parts, doc["input"])
	appendTextValue(&parts, doc["instructions"])
	return strings.Join(parts, "\n")
}

func appendTextValue(dst *[]string, v any) {
	switch tv := v.(type) {
	case string:
		if tv != "" {
			*dst = append(*dst, tv)
		}
	case []any:
		for _, item := range tv {
			switch inner := item.(type) {
			case string:
				if inner != "" {
					*dst = append(*dst, inner)
				}
			case map[string]any:
				if s, ok := inner["text"].(string); ok && s != "" {
					*dst = append(*dst, s)
				}
				appendTextValue(dst, inner["content"])
			}
		}
	}
}

// ExtractUsageFromJSON reads usage counters from OpenAI Chat Completions,
// Completions, Embeddings, and Responses API payloads.
func ExtractUsageFromJSON(raw []byte) (pricing.TokenUsage, bool) {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return pricing.TokenUsage{}, false
	}
	uMap, ok := doc["usage"].(map[string]any)
	if !ok {
		if resp, ok2 := doc["response"].(map[string]any); ok2 {
			uMap, ok = resp["usage"].(map[string]any)
		}
	}
	if !ok || uMap == nil {
		return pricing.TokenUsage{}, false
	}

	var u pricing.TokenUsage
	if v, ok := int64Field(uMap, "prompt_tokens"); ok {
		u.PromptTokens = v
	} else if v, ok := int64Field(uMap, "input_tokens"); ok {
		u.PromptTokens = v
	}
	if v, ok := int64Field(uMap, "completion_tokens"); ok {
		u.CompletionTokens = v
	} else if v, ok := int64Field(uMap, "output_tokens"); ok {
		u.CompletionTokens = v
	}
	if v, ok := int64Field(uMap, "total_tokens"); ok {
		u.TotalTokens = v
	}
	if details, ok := uMap["prompt_tokens_details"].(map[string]any); ok {
		if v, ok := int64Field(details, "cached_tokens"); ok {
			u.CachedInputTokens = v
		}
	} else if details, ok := uMap["input_tokens_details"].(map[string]any); ok {
		if v, ok := int64Field(details, "cached_tokens"); ok {
			u.CachedInputTokens = v
		}
	}
	if details, ok := uMap["completion_tokens_details"].(map[string]any); ok {
		if v, ok := int64Field(details, "reasoning_tokens"); ok {
			u.ReasoningTokens = v
		}
	} else if details, ok := uMap["output_tokens_details"].(map[string]any); ok {
		if v, ok := int64Field(details, "reasoning_tokens"); ok {
			u.ReasoningTokens = v
		}
	}
	if u.TotalTokens == 0 {
		u.TotalTokens = u.PromptTokens + u.CompletionTokens
	}
	return u, true
}

func int64Field(m map[string]any, key string) (int64, bool) {
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return int64(n), true
	case int64:
		return n, true
	case json.Number:
		parsed, err := n.Int64()
		return parsed, err == nil
	default:
		return 0, false
	}
}

// StreamSSEAndCapture forwards SSE lines immediately without buffering the full response
// while capturing usage chunks and generated delta text for disconnect fallback.
func StreamSSEAndCapture(
	w http.ResponseWriter,
	src io.Reader,
	onFirstToken func(),
) (usage pricing.TokenUsage, hasUsage bool, streamedText string, err error) {
	reader := bufio.NewReaderSize(src, 32<<10)
	flusher, _ := w.(http.Flusher)
	var textBuf strings.Builder
	firstTokenFired := false

	for {
		line, readErr := reader.ReadString('\n')
		if len(line) > 0 {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "data:") {
				payload := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
				if payload != "" && payload != "[DONE]" {
					if !firstTokenFired {
						firstTokenFired = true
						if onFirstToken != nil {
							onFirstToken()
						}
					}
					if u, ok := ExtractUsageFromJSON([]byte(payload)); ok {
						usage = u
						hasUsage = true
					}
					if dt := extractDeltaText([]byte(payload)); dt != "" {
						textBuf.WriteString(dt)
					}
				}
			}
			if _, werr := io.WriteString(w, line); werr != nil {
				return usage, hasUsage, textBuf.String(), werr
			}
			if flusher != nil && (trimmed == "" || strings.HasPrefix(trimmed, "data:")) {
				flusher.Flush()
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				return usage, hasUsage, textBuf.String(), nil
			}
			return usage, hasUsage, textBuf.String(), readErr
		}
	}
}

func extractDeltaText(payload []byte) string {
	var doc map[string]any
	if err := json.Unmarshal(payload, &doc); err != nil {
		return ""
	}
	var sb strings.Builder
	if choices, ok := doc["choices"].([]any); ok {
		for _, ch := range choices {
			cm, ok := ch.(map[string]any)
			if !ok {
				continue
			}
			if delta, ok := cm["delta"].(map[string]any); ok {
				if s, ok := delta["content"].(string); ok {
					sb.WriteString(s)
				}
				if s, ok := delta["reasoning_content"].(string); ok {
					sb.WriteString(s)
				}
			}
			if txt, ok := cm["text"].(string); ok {
				sb.WriteString(txt)
			}
		}
	}
	if d, ok := doc["delta"].(string); ok {
		sb.WriteString(d)
	}
	return sb.String()
}

// EstimateTokens estimates token count for UTF-8 text when upstream omits usage
// or a streaming response terminates before the final usage event arrives.
func EstimateTokens(text string) int64 {
	s := strings.TrimSpace(text)
	if s == "" {
		return 0
	}
	var cjkCount, otherBytes int64
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hangul, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) {
			cjkCount++
		} else {
			otherBytes += int64(len(string(r)))
		}
	}
	asciiTokens := (otherBytes + 3) / 4
	total := cjkCount + asciiTokens
	if total < 1 {
		return 1
	}
	return total
}
