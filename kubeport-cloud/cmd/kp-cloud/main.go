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

// kp-cloud is the commercial multi-cluster control plane & console server for
// kubeport: IAM + JWKS identity delegation, multi-cluster reverse proxy,
// workspace wallets, guaranteed GPU quota reservations, pricing sync, AI Gateway,
// and metering rating.
package main

import (
	"context"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/scclabs/kubeport/kubeport-cloud/pkg/aigateway"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/api"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/auth"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/clusterclient"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/pricing"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/reconciler"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/store"
)

// Version is injected via ldflags (`-X main.Version=...`).
var Version = "dev"

func main() {
	var (
		listenAddr        = flag.String("listen-addr", envOr("KP_CLOUD_LISTEN_ADDR", ":8090"), "HTTP listen address")
		databaseURL       = flag.String("database-url", os.Getenv("KP_CLOUD_DATABASE_URL"), "PostgreSQL DSN (uses in-memory store when empty)")
		issuer            = flag.String("issuer", envOr("KP_CLOUD_ISSUER", "https://cloud.kubeport.dev"), "JWT issuer advertised in /.well-known/jwks.json and delegated tokens")
		signingKeyPath    = flag.String("signing-key", os.Getenv("KP_CLOUD_SIGNING_KEY"), "Path to PKCS#8 Ed25519 PEM private key (ephemeral key generated when omitted)")
		bootstrapAdmin    = flag.String("bootstrap-admin-user", envOr("KP_CLOUD_ADMIN_USER", "admin"), "Bootstrap platform_admin username")
		bootstrapPassword = flag.String("bootstrap-admin-password", os.Getenv("KP_CLOUD_ADMIN_PASSWORD"), "Bootstrap platform_admin password")
		bootstrapCluster  = flag.String("bootstrap-cluster-name", os.Getenv("KP_CLOUD_CLUSTER_NAME"), "Optional initial cluster name to register on startup")
		bootstrapAPIURL   = flag.String("bootstrap-cluster-url", os.Getenv("KP_CLOUD_CLUSTER_URL"), "Optional initial cluster kp-apiserver URL")
		defaultCluster    = flag.String("default-cluster", os.Getenv("KP_CLOUD_DEFAULT_CLUSTER"), "Default cluster when caller omits X-Kubeport-Cluster")
		pricingFeedURL    = flag.String("pricing-feed-url", os.Getenv("KP_CLOUD_PRICING_FEED_URL"), "Optional custom market pricing JSON/CSV URL")
		consoleDir        = flag.String("console-dir", envOr("KP_CLOUD_CONSOLE_DIR", "web/dist"), "Path to built Web Console static assets")
		reconcileInterval = flag.Duration("reconcile-interval", 15*time.Second, "Background reconciliation interval (outbox, expiry, suspensions, metering pull)")
		version           = flag.String("version", Version, "Reported service version")
	)
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	var pemBytes []byte
	if strings.TrimSpace(*signingKeyPath) != "" {
		raw, err := os.ReadFile(*signingKeyPath)
		if err != nil {
			log.Error("read signing key", "path", *signingKeyPath, "err", err)
			os.Exit(1)
		}
		pemBytes = raw
	}
	signer, err := auth.NewSigner(*issuer, pemBytes)
	if err != nil {
		log.Error("initialize JWT signer", "err", err)
		os.Exit(1)
	}

	var st store.Store
	if strings.TrimSpace(*databaseURL) != "" {
		pg, err := store.NewPGStore(ctx, *databaseURL)
		if err != nil {
			log.Error("connect PostgreSQL store", "err", err)
			os.Exit(1)
		}
		if err := pg.EnsureSchema(ctx); err != nil {
			log.Error("apply PostgreSQL schema", "err", err)
			pg.Close()
			os.Exit(1)
		}
		st = pg
		log.Info("connected PostgreSQL persistence store")
	} else {
		st = store.NewMemoryStore()
		log.Warn("running with ephemeral in-memory store; pass --database-url for PostgreSQL persistence")
	}
	defer st.Close()

	if strings.TrimSpace(*bootstrapAdmin) != "" && strings.TrimSpace(*bootstrapPassword) != "" {
		if _, err := st.GetUser(ctx, *bootstrapAdmin); err != nil {
			hash, err := auth.HashPassword(*bootstrapPassword)
			if err != nil {
				log.Error("hash bootstrap admin password", "err", err)
				os.Exit(1)
			}
			if _, err := st.UpsertUser(ctx, auth.User{
				Username:     *bootstrapAdmin,
				DisplayName:  "Platform Administrator",
				Role:         "platform_admin",
				PasswordHash: hash,
			}); err != nil {
				log.Error("seed bootstrap admin", "err", err)
				os.Exit(1)
			}
			log.Info("seeded bootstrap platform_admin user", "username", *bootstrapAdmin)
		}
	}

	if strings.TrimSpace(*bootstrapCluster) != "" && strings.TrimSpace(*bootstrapAPIURL) != "" {
		if _, err := st.UpsertCluster(ctx, store.ClusterRecord{
			Name:    strings.TrimSpace(*bootstrapCluster),
			APIURL:  strings.TrimRight(strings.TrimSpace(*bootstrapAPIURL), "/"),
			Enabled: true,
		}); err != nil {
			log.Error("register bootstrap cluster", "err", err)
			os.Exit(1)
		}
		log.Info("registered bootstrap cluster", "cluster", *bootstrapCluster, "apiUrl", *bootstrapAPIURL)
	}

	gw := aigateway.New(st)
	go gw.Start(ctx)

	client := clusterclient.New(signer)
	rec := &reconciler.Reconciler{
		Store:           st,
		Client:          client,
		Log:             log,
		OnWalletSettled: gw.InvalidateWalletCache,
	}
	go rec.Start(ctx, *reconcileInterval)

	srv := &api.Server{
		Store:          st,
		Sessions:       auth.NewSessionStore(12 * time.Hour),
		Signer:         signer,
		Client:         client,
		Market:         pricing.NewMarketClient(*pricingFeedURL),
		AIGateway:      gw,
		DefaultCluster: *defaultCluster,
		Version:        *version,
	}
	if dir := strings.TrimSpace(*consoleDir); dir != "" {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			srv.ConsoleFS = os.DirFS(dir)
			log.Info("serving web console bundle", "dir", dir)
		}
	}

	httpSrv := &http.Server{
		Addr:              *listenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		<-ctx.Done()
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer shutCancel()
		_ = httpSrv.Shutdown(shutCtx)
	}()

	log.Info("kp-cloud listening", "addr", *listenAddr, "issuer", signer.Issuer(), "kid", signer.Kid())
	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Error("http server stopped", "err", err)
		os.Exit(1)
	}
	flushCtx, flushCancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = gw.Flush(flushCtx)
	flushCancel()
}

func envOr(k, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return fallback
}
