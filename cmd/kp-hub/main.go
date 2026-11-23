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

// kp-hub is the stateless single-cluster REST API gateway and web-console host.
package main

import (
	"flag"
	"log/slog"
	"os"
	"strings"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	"github.com/scclabs/kubeport/hub"
	"github.com/scclabs/kubeport/hub/auth"
)

func main() {
	var (
		clusterName        = flag.String("cluster-name", envOr("KP_HUB_CLUSTER_NAME", "local"), "logical cluster name advertised by this gateway")
		clusterDisplayName = flag.String("cluster-display-name", envOr("KP_HUB_CLUSTER_DISPLAY_NAME", ""), "human-readable cluster display name shown in the console")
		clusterRegion      = flag.String("cluster-region", envOr("KP_HUB_CLUSTER_REGION", ""), "optional cluster region label")
		enableConsole      = flag.Bool("enable-console", envBoolOr("KP_HUB_ENABLE_CONSOLE", true), "serve the web console (set false for headless API-only mode)")
		listenAddr         = flag.String("listen-addr", envOr("KP_HUB_LISTEN_ADDR", ":8080"), "HTTP API and console listen address")
		consoleDir         = flag.String("console-dir", envOr("KP_HUB_CONSOLE_DIR", ""), "built web/ directory (empty uses embedded console unless --enable-console=false)")
		keysFile           = flag.String("keys-file", envOr("KP_HUB_KEYS_FILE", ""), "API key store (YAML)")
		accountsFile       = flag.String("accounts-file", envOr("KP_HUB_ACCOUNTS_FILE", ""), "password login accounts (YAML, bcrypt hashes)")
		externalURL        = flag.String("external-url", envOr("KP_HUB_EXTERNAL_URL", ""), "public base URL of this gateway (SSO redirects back here)")
		oidcIssuer         = flag.String("oidc-issuer", envOr("KP_HUB_OIDC_ISSUER", ""), "OIDC issuer URL (enables SSO)")
		oidcClientID       = flag.String("oidc-client-id", envOr("KP_HUB_OIDC_CLIENT_ID", ""), "OIDC client id")
		oidcSecret         = flag.String("oidc-client-secret", envOr("KP_HUB_OIDC_CLIENT_SECRET", ""), "OIDC client secret")
		anon               = flag.Bool("allow-anonymous", envOr("KP_HUB_ALLOW_ANONYMOUS", "") == "true", "accept requests without an API key (private networks only)")
		stsKey             = flag.String("sts-signing-key", envOr("KP_HUB_STS_SIGNING_KEY", ""), "Ed25519 PKCS#8 PEM private key (file path or inline PEM) for STS JWT issuance")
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

	h, err := hub.New(hub.Config{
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
		STSSigningKey:      stsSigningKey,
		BrandName:          *brandName,
		CLIBinary:          *cliBinary,
	}, log)
	if err != nil {
		log.Error("unable to build hub", "err", err)
		os.Exit(1)
	}
	log.Info("starting kp-hub", "version", hub.Version, "cluster", *clusterName)
	err = h.Start(ctrl.SetupSignalHandler())
	_ = h.Close()
	if err != nil {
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
