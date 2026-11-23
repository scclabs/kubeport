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

package apiserver

import (
	"sync"
	"time"
)

// idempotencyRecord caches one mutating /v1 response for 24h replay and
// payload-mismatch conflict detection.
type idempotencyRecord struct {
	requestHash  string
	statusCode   int
	responseBody []byte
	expiresAt    time.Time
}

// idempotencyCache is a bounded in-memory TTL store for HTTP Idempotency-Key
// replay without any external database dependency.
type idempotencyCache struct {
	mu      sync.Mutex
	entries map[string]idempotencyRecord
}

func newIdempotencyCache() *idempotencyCache {
	return &idempotencyCache{entries: map[string]idempotencyRecord{}}
}

func (c *idempotencyCache) get(scope, key string, now time.Time) (idempotencyRecord, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	k := scope + "\x00" + key
	rec, ok := c.entries[k]
	if !ok {
		return idempotencyRecord{}, false
	}
	if !rec.expiresAt.IsZero() && now.After(rec.expiresAt) {
		delete(c.entries, k)
		return idempotencyRecord{}, false
	}
	cp := rec
	cp.responseBody = append([]byte(nil), rec.responseBody...)
	return cp, true
}

const (
	maxIdempotencyEntries   = 4096
	maxIdempotencyBodyBytes = 1 << 20 // 1 MiB cap per cached JSON response
)

func (c *idempotencyCache) save(scope, key string, rec idempotencyRecord, now time.Time) {
	if len(rec.responseBody) > maxIdempotencyBodyBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// Sweep expired entries when the cache grows, and enforce a hard upper
	// bound so distinct Idempotency-Key headers cannot exhaust server memory.
	if len(c.entries) >= maxIdempotencyEntries {
		for k, v := range c.entries {
			if !v.expiresAt.IsZero() && now.After(v.expiresAt) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= maxIdempotencyEntries {
			var oldestKey string
			var oldestExp time.Time
			for k, v := range c.entries {
				if oldestKey == "" || v.expiresAt.Before(oldestExp) {
					oldestKey = k
					oldestExp = v.expiresAt
				}
			}
			if oldestKey != "" {
				delete(c.entries, oldestKey)
			}
		}
	}
	cp := rec
	cp.responseBody = append([]byte(nil), rec.responseBody...)
	c.entries[scope+"\x00"+key] = cp
}
