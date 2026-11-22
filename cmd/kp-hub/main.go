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
	"crypto/tls"
	"flag"
	"log/slog"
	"os"
	"strings"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	"github.com/scclabs/kubeport/hub"
	"github.com/scclabs/kubeport/hub/auth"
	"github.com/scclabs/kubeport/pkg/tunnel"
)

func main() {
	var (
		mode               = flag.String("mode", envOr("KP_HUB_MODE", string(hub.ModeFleet)), "deployment mode: fleet (multi-cluster) or standalone (single-cluster stateless API)")
		clusterName        = flag.String("cluster-name", envOr("KP_HUB_CLUSTER_NAME", "local"), "cluster name advertised in standalone mode")
		clusterDisplayName = flag.String("cluster-display-name", envOr("KP_HUB_CLUSTER_DISPLAY_NAME", ""), "human-readable cluster display name in standalone mode")
		clusterRegion      = flag.String("cluster-region", envOr("KP_HUB_CLUSTER_REGION", ""), "cluster region reported in standalone mode")
		enableConsole      = flag.Bool("enable-console", envBoolOr("KP_HUB_ENABLE_CONSOLE", true), "serve the web console (set false for headless API-only mode)")
		listenAddr         = flag.String("listen-addr", envOr("KP_HUB_LISTEN_ADDR", ":8080"), "HTTP API and console listen address")
		tunnelAddr         = flag.String("tunnel-addr", envOr("KP_HUB_TUNNEL_ADDR", ":9443"), "mTLS reverse-tunnel listen address (empty disables; ignored in standalone mode)")
		consoleDir         = flag.String("console-dir", envOr("KP_HUB_CONSOLE_DIR", ""), "built web/ directory (empty uses embedded console unless --enable-console=false)")
		keysFile           = flag.String("keys-file", envOr("KP_HUB_KEYS_FILE", ""), "API key store (YAML)")
		accountsFile       = flag.String("accounts-file", envOr("KP_HUB_ACCOUNTS_FILE", ""), "password login accounts (YAML, bcrypt hashes)")
		externalURL        = flag.String("external-url", envOr("KP_HUB_EXTERNAL_URL", ""), "public base URL of this hub (SSO redirects back here)")
		oidcIssuer         = flag.String("oidc-issuer", envOr("KP_HUB_OIDC_ISSUER", ""), "OIDC issuer URL (enables SSO)")
		oidcClientID       = flag.String("oidc-client-id", envOr("KP_HUB_OIDC_CLIENT_ID", ""), "OIDC client id")
		oidcSecret         = flag.String("oidc-client-secret", envOr("KP_HUB_OIDC_CLIENT_SECRET", ""), "OIDC client secret")
		anon               = flag.Bool("allow-anonymous", envOr("KP_HUB_ALLOW_ANONYMOUS", "") == "true", "accept requests without an API key (private networks only)")
		tlsCert            = flag.String("tunnel-tls-cert", envOr("KP_HUB_TLS_CERT_FILE", ""), "tunnel listener server certificate")
		tlsKey             = flag.String("tunnel-tls-key", envOr("KP_HUB_TLS_KEY_FILE", ""), "tunnel listener server key")
		tlsCA              = flag.String("tunnel-tls-ca", envOr("KP_HUB_TLS_CA_FILE", ""), "CA bundle that signed the agent certificates")
		enrollCAKey        = flag.String("enroll-ca-key", envOr("KP_HUB_ENROLL_CA_KEY", ""), "private key of the client CA, enabling one-time cluster enrollment")
		databaseURL        = flag.String("database-url", envOr("KP_HUB_DATABASE_URL", ""), "PostgreSQL DSN for the hub store (empty uses in-memory store)")
		stsKey             = flag.String("sts-signing-key", envOr("KP_HUB_STS_SIGNING_KEY", ""), "Ed25519 PKCS#8 PEM private key (file path or inline PEM) for STS JWT issuance")
		metricsAddr        = flag.String("metrics-addr", ":8081", "metrics listen address (fleet mode)")
		healthAddr         = flag.String("health-addr", ":8082", "health probe listen address (fleet mode)")
		brandName          = flag.String("brand-name", envOr("KP_HUB_BRAND_NAME", "kubeport"), "platform brand name advertised by /v1/version")
		cliBinary          = flag.String("cli-binary", envOr("KP_HUB_CLI_BINARY", "kpctl"), "CLI binary name referenced in API error hints")
		debug              = flag.Bool("debug", false, "enable debug logging")
	)
	flag.Parse()

	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(log)
	ctrl.SetLogger(zap.New(zap.UseDevMode(*debug), zap.WriteTo(os.Stderr)))

	hubMode := hub.Mode(strings.ToLower(strings.TrimSpace(*mode)))
	if hubMode != hub.ModeFleet && hubMode != hub.ModeStandalone {
		log.Error("invalid --mode", "mode", *mode, "want", "fleet|standalone")
		os.Exit(1)
	}

	cfg := ctrl.GetConfigOrDie()

	// STS signing key accepts either inline PEM (from an env Secret) or a file path.
	var stsSigningKey []byte
	if *stsKey != "" {
		if strings.Contains(*stsKey, "BEGIN ") {
			stsSigningKey = []byte(*stsKey)
		} else {
			raw, err := os.ReadFile(*stsKey) // #nosec G304 -- operator-supplied path
			if err != nil {
				log.Error("unable to read --sts-signing-key", "err", err)
				os.Exit(1)
			}
			stsSigningKey = raw
		}
	}

	var oidc *auth.OIDCOptions
	if *oidcIssuer != "" {
		if *oidcClientID == "" {
			log.Error("--oidc-issuer needs --oidc-client-id")
			os.Exit(1)
		}
		base := strings.TrimRight(strings.TrimSpace(*externalURL), "/")
		if base == "" {
			log.Error("--oidc-issuer needs --external-url so the OIDC callback URL is absolute")
			os.Exit(1)
		}
		oidc = &auth.OIDCOptions{
			Issuer:       *oidcIssuer,
			ClientID:     *oidcClientID,
			ClientSecret: *oidcSecret,
			RedirectURL:  base + "/api/v1/auth/oidc/callback",
			ConsoleURL:   base,
		}
	}

	// Standalone mode runs as a truly stateless single-cluster API gateway:
	// no ManagedCluster CRD, no controller-runtime manager cache, and no
	// reverse-tunnel listener.
	if hubMode == hub.ModeStandalone {
		h, err := hub.New(hub.Config{
			Mode:               hub.ModeStandalone,
			ClusterName:        *clusterName,
			ClusterDisplayName: *clusterDisplayName,
			ClusterRegion:      *clusterRegion,
			LocalConfig:        cfg,
			ListenAddr:         *listenAddr,
			ConsoleDir:         *consoleDir,
			DisableConsole:     !*enableConsole,
			KeysFile:           *keysFile,
			AccountsFile:       *accountsFile,
			ConsoleURL:         *externalURL,
			OIDC:               oidc,
			AllowAnonymous:     *anon,
			DatabaseURL:        *databaseURL,
			STSSigningKey:      stsSigningKey,
			BrandName:          *brandName,
			CLIBinary:          *cliBinary,
		}, nil, log)
		if err != nil {
			log.Error("unable to build standalone hub", "err", err)
			os.Exit(1)
		}
		log.Info("starting kp-hub", "version", hub.Version, "mode", hubMode, "cluster", *clusterName)
		err = h.Start(ctrl.SetupSignalHandler())
		_ = h.Close()
		if err != nil {
			log.Error("hub exited", "err", err)
			os.Exit(1)
		}
		return
	}

	// The tunnel listener needs mTLS to exist at all: without client
	// certificates the listener is an unauthenticated SSH-into-everything
	// endpoint, so a missing certificate disables it rather than weakening it.
	var tunnelTLS *tls.Config
	if *tunnelAddr != "" {
		if *tlsCert == "" || *tlsKey == "" || *tlsCA == "" {
			log.Error("tunnel listener disabled: --tunnel-tls-cert/key/ca are required", "addr", *tunnelAddr)
			*tunnelAddr = ""
		} else {
			var err error
			tunnelTLS, err = tunnel.ServerTLSConfigFromFiles(*tlsCert, *tlsKey, *tlsCA)
			if err != nil {
				log.Error("unable to load tunnel TLS material", "err", err)
				os.Exit(1)
			}
		}
	}

	// Enrollment reuses the tunnel's client CA, so a certificate it issues can
	// never fail verification for a reason nobody can see. Without the CA key
	// the hub still serves tunnels registered out of band; it just cannot issue
	// a certificate.
	var agentCA *hub.AgentCA
	var tunnelCAPEM string
	if *tlsCA != "" {
		if caPEM, err := os.ReadFile(*tlsCA); err == nil { // #nosec G304 -- operator-supplied path
			tunnelCAPEM = string(caPEM)
			if *enrollCAKey != "" {
				keyPEM, err := os.ReadFile(*enrollCAKey)
				if err != nil {
					log.Error("unable to read --enroll-ca-key; cluster enrollment stays disabled", "err", err)
				} else if agentCA, err = hub.LoadAgentCA(caPEM, keyPEM); err != nil {
					log.Error("unable to load the enrollment CA; cluster enrollment stays disabled", "err", err)
				}
			}
		}
	}

	// The manager's scheme needs the built-in groups as well as kubeport's own;
	// see hub.ManagerScheme for why the hub in particular cannot do without.
	hubScheme, err := hub.ManagerScheme()
	if err != nil {
		log.Error("unable to build the scheme", "err", err)
		os.Exit(1)
	}

	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme:                 hubScheme,
		Metrics:                metricsserver.Options{BindAddress: *metricsAddr},
		HealthProbeBindAddress: *healthAddr,
		WebhookServer:          webhook.NewServer(webhook.Options{Port: 9444}),
		LeaderElection:         false,
	})
	if err != nil {
		log.Error("unable to create manager", "err", err)
		os.Exit(1)
	}

	h, err := hub.New(hub.Config{
		Mode:           hub.ModeFleet,
		ListenAddr:     *listenAddr,
		TunnelAddr:     *tunnelAddr,
		ConsoleDir:     *consoleDir,
		DisableConsole: !*enableConsole,
		KeysFile:       *keysFile,
		AccountsFile:   *accountsFile,
		ConsoleURL:     *externalURL,
		OIDC:           oidc,
		AllowAnonymous: *anon,
		TunnelTLS:      tunnelTLS,
		TunnelCAPEM:    tunnelCAPEM,
		AgentCA:        agentCA,
		DatabaseURL:    *databaseURL,
		STSSigningKey:  stsSigningKey,
		BrandName:      *brandName,
		CLIBinary:      *cliBinary,
	}, mgr.GetClient(), log)
	if err != nil {
		log.Error("unable to build hub", "err", err)
		os.Exit(1)
	}
	if err := func() error {
		defer func() { _ = h.Close() }()

		if err := mgr.Add(ctrlRunnable{start: func(ctx context.Context) error { return h.Start(ctx) }}); err != nil {
			log.Error("unable to add hub runnable", "err", err)
			return err
		}

		if err := mgr.AddHealthzCheck("healthz", ping); err != nil {
			log.Error("unable to set health check", "err", err)
			return err
		}
		if err := mgr.AddReadyzCheck("readyz", ping); err != nil {
			log.Error("unable to set ready check", "err", err)
			return err
		}

		log.Info("starting kp-hub", "version", hub.Version, "mode", hubMode)
		if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
			log.Error("hub exited", "err", err)
			return err
		}
		return nil
	}(); err != nil {
		os.Exit(1)
	}
}

func envOr(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}

func envBoolOr(key string, fallback bool) bool {
	v, ok := os.LookupEnv(key)
	if !ok || strings.TrimSpace(v) == "" {
		return fallback
	}
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}
