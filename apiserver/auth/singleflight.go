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

package auth

import (
	"errors"
	"sync"
)

var errSingleflightPanic = errors.New("auth: coalesced call panicked")

type sfCall[T any] struct {
	wg  sync.WaitGroup
	val T
	err error
}

// callGroup deduplicates concurrent in-flight calls for the same key.
// If fn panics in the leader goroutine, c.err remains pre-initialized to a
// non-nil error so coalesced waiters always fail closed instead of observing
// (zero, nil).
type callGroup[T any] struct {
	mu    sync.Mutex
	calls map[string]*sfCall[T]
}

func (g *callGroup[T]) Do(key string, fn func() (T, error)) (T, error) {
	g.mu.Lock()
	if g.calls == nil {
		g.calls = make(map[string]*sfCall[T])
	}
	if c, ok := g.calls[key]; ok {
		g.mu.Unlock()
		c.wg.Wait()
		return c.val, c.err
	}
	c := &sfCall[T]{err: errSingleflightPanic}
	c.wg.Add(1)
	g.calls[key] = c
	g.mu.Unlock()

	defer func() {
		g.mu.Lock()
		delete(g.calls, key)
		g.mu.Unlock()
		c.wg.Done()
	}()

	val, err := fn()
	c.val, c.err = val, err
	return val, err
}
