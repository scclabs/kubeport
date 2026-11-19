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

package main

import (
	"context"
	"net/http"

	"sigs.k8s.io/controller-runtime/pkg/healthz"
)

// ctrlRunnable adapts a Start(ctx) function into a manager Runnable.
type ctrlRunnable struct {
	start func(context.Context) error
}

// Start implements manager.Runnable.
func (c ctrlRunnable) Start(ctx context.Context) error { return c.start(ctx) }

// ping is the trivial liveness/readiness probe.
func ping(*http.Request) error { return nil }

var _ healthz.Checker = ping
