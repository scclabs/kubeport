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

// Command vmgw runs the stateless VictoriaMetrics tenant query gateway.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/scclabs/kubeport/pkg/version"
	"github.com/scclabs/kubeport/vmgw"
)

func main() {
	var (
		listenAddr       = flag.String("listen-addr", envStr("VMGW_LISTEN_ADDR", ":8081"), "HTTP listen address")
		upstreamURL      = flag.String("upstream-url", envStr("VMGW_UPSTREAM_URL", ""), "VictoriaMetrics query base URL (e.g. http://vmsingle-vmc-vmstack.mon.svc:8428)")
		kubeportURL      = flag.String("kubeport-url", envStr("VMGW_KUBEPORT_URL", ""), "kp-apiserver base URL for /v1/auth/verify and /.well-known/jwks.json")
		expectedAudience = flag.String("expected-audience", envStr("VMGW_EXPECTED_AUDIENCE", "metrics"), "Expected aud claim on STS JWTs")
		requiredScope    = flag.String("required-scope", envStr("VMGW_REQUIRED_SCOPE", "metrics:read"), "Required scope on STS JWTs and scoped API keys")
		authCacheTTL     = flag.Duration("auth-cache-ttl", envDur("VMGW_AUTH_CACHE_TTL", 30*time.Second), "In-memory cache TTL for /v1/auth/verify API key responses")
		maxRange         = flag.Duration("max-range", envDur("VMGW_MAX_RANGE", 14*24*time.Hour), "Maximum allowed (end - start) span on /api/v1/query_range")
		maxPoints        = flag.Int("max-points", envInt("VMGW_MAX_POINTS", 11000), "Maximum allowed (end - start)/step points on /api/v1/query_range")
		maxConcurrentNS  = flag.Int("max-concurrent-per-ns", envInt("VMGW_MAX_CONCURRENT_PER_NS", 8), "Maximum concurrent in-flight queries per namespace")
		upstreamTimeout  = flag.Duration("upstream-timeout", envDur("VMGW_UPSTREAM_TIMEOUT", 30*time.Second), "Upstream VictoriaMetrics query timeout")
	)
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(log)

	auth, err := vmgw.NewAuthenticator(vmgw.AuthConfig{
		KubeportURL:      *kubeportURL,
		ExpectedAudience: *expectedAudience,
		RequiredScope:    *requiredScope,
		CacheTTL:         *authCacheTTL,
	})
	if err != nil {
		log.Error("vmgw: invalid auth configuration", "err", err.Error())
		os.Exit(1)
	}

	gw, err := vmgw.New(&vmgw.Config{
		UpstreamURL:               *upstreamURL,
		Auth:                      auth,
		MaxRange:                  *maxRange,
		MaxPoints:                 *maxPoints,
		MaxConcurrentPerNamespace: *maxConcurrentNS,
		UpstreamTimeout:           *upstreamTimeout,
		Log:                       log,
	})
	if err != nil {
		log.Error("vmgw: invalid gateway configuration", "err", err.Error())
		os.Exit(1)
	}

	srv := &http.Server{
		Addr:              *listenAddr,
		Handler:           gw,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-ctx.Done()
		shCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shCtx)
	}()

	log.Info("vmgw: listening",
		"addr", *listenAddr,
		"upstream", *upstreamURL,
		"kubeport", *kubeportURL,
		"audience", *expectedAudience,
		"scope", *requiredScope,
		"version", version.Version,
		"commit", version.Commit,
		"buildDate", version.BuildDate,
	)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		stop()
		log.Error("vmgw: server failed", "err", err.Error())
		os.Exit(1)
	}
	stop()
}

func envStr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envDur(key string, def time.Duration) time.Duration {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return def
}

func envInt(key string, def int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}
