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
	mu         sync.Mutex
	entries    map[string]idempotencyRecord
	totalBytes int
}

func newIdempotencyCache() *idempotencyCache {
	return &idempotencyCache{entries: map[string]idempotencyRecord{}}
}

func (c *idempotencyCache) deleteLocked(k string) {
	if rec, ok := c.entries[k]; ok {
		c.totalBytes -= len(rec.responseBody)
		if c.totalBytes < 0 {
			c.totalBytes = 0
		}
		delete(c.entries, k)
	}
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
		c.deleteLocked(k)
		return idempotencyRecord{}, false
	}
	cp := rec
	cp.responseBody = append([]byte(nil), rec.responseBody...)
	return cp, true
}

const (
	maxIdempotencyEntries    = 4096
	maxIdempotencyBodyBytes  = 1 << 20  // 1 MiB cap per cached JSON response
	maxIdempotencyTotalBytes = 32 << 20 // 32 MiB total heap budget across all cached responses
)

func (c *idempotencyCache) save(scope, key string, rec idempotencyRecord, now time.Time) {
	if len(rec.responseBody) > maxIdempotencyBodyBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	fullKey := scope + "\x00" + key
	// Evict expired entries first when approaching entry or byte budget.
	if len(c.entries) >= maxIdempotencyEntries || c.totalBytes+len(rec.responseBody) > maxIdempotencyTotalBytes {
		for k, v := range c.entries {
			if !v.expiresAt.IsZero() && now.After(v.expiresAt) {
				c.deleteLocked(k)
			}
		}
	}
	// If replacing an existing key, subtract its old body size before evicting.
	c.deleteLocked(fullKey)
	for len(c.entries) >= maxIdempotencyEntries || (len(c.entries) > 0 && c.totalBytes+len(rec.responseBody) > maxIdempotencyTotalBytes) {
		var oldestKey string
		var oldestExp time.Time
		for k, v := range c.entries {
			if oldestKey == "" || v.expiresAt.Before(oldestExp) {
				oldestKey = k
				oldestExp = v.expiresAt
			}
		}
		if oldestKey == "" {
			break
		}
		c.deleteLocked(oldestKey)
	}
	cp := rec
	cp.responseBody = append([]byte(nil), rec.responseBody...)
	c.entries[fullKey] = cp
	c.totalBytes += len(cp.responseBody)
}
