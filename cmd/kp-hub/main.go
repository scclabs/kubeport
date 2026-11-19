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

// kp-hub is the global multi-cluster aggregation gateway and web-console host.
package main

import (
	"context"
	"flag"
	"log/slog"
	"os"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	apis "github.com/scclabs/kubeport/apis/scheme"
	"github.com/scclabs/kubeport/hub"
)

func main() {
	var (
		listenAddr  = flag.String("listen-addr", envOr("KP_HUB_LISTEN_ADDR", ":8080"), "HTTP API and console listen address")
		tunnelAddr  = flag.String("tunnel-addr", envOr("KP_HUB_TUNNEL_ADDR", ":9443"), "mTLS reverse-tunnel listen address (empty disables)")
		consoleDir  = flag.String("console-dir", envOr("KP_HUB_CONSOLE_DIR", ""), "built web/ directory (empty disables the console)")
		metricsAddr = flag.String("metrics-addr", ":8081", "metrics listen address")
		healthAddr  = flag.String("health-addr", ":8082", "health probe listen address")
		debug       = flag.Bool("debug", false, "enable debug logging")
	)
	flag.Parse()

	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(log)
	ctrl.SetLogger(zap.New(zap.UseDevMode(*debug), zap.WriteTo(os.Stderr)))

	cfg := ctrl.GetConfigOrDie()

	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme:                 apis.Scheme(),
		Metrics:                metricsserver.Options{BindAddress: *metricsAddr},
		HealthProbeBindAddress: *healthAddr,
		WebhookServer:          webhook.NewServer(webhook.Options{Port: 9443}),
		LeaderElection:         false,
	})
	if err != nil {
		log.Error("unable to create manager", "err", err)
		os.Exit(1)
	}

	h := hub.New(hub.Config{
		ListenAddr: *listenAddr,
		TunnelAddr: *tunnelAddr,
		ConsoleDir: *consoleDir,
	}, mgr.GetClient(), log)

	if err := mgr.Add(ctrlRunnable{start: func(ctx context.Context) error { return h.Start(ctx) }}); err != nil {
		log.Error("unable to add hub runnable", "err", err)
		os.Exit(1)
	}

	if err := mgr.AddHealthzCheck("healthz", ping); err != nil {
		log.Error("unable to set health check", "err", err)
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("readyz", ping); err != nil {
		log.Error("unable to set ready check", "err", err)
		os.Exit(1)
	}

	log.Info("starting kp-hub")
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		log.Error("hub exited", "err", err)
		os.Exit(1)
	}
}

func envOr(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}
