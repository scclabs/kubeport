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

// kp-apiserver is the stateless single-cluster REST API server and web-console host.
package main

import (
	"flag"
	"log/slog"
	"os"
	"strings"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	"github.com/scclabs/kubeport/apiserver"
)

func main() {
	var (
		clusterName        = flag.String("cluster-name", envOr("KP_APISERVER_CLUSTER_NAME", "KP_HUB_CLUSTER_NAME", "local"), "logical cluster name advertised by this API server")
		clusterDisplayName = flag.String("cluster-display-name", envOr("KP_APISERVER_CLUSTER_DISPLAY_NAME", "KP_HUB_CLUSTER_DISPLAY_NAME", ""), "human-readable cluster display name shown in the console")
		clusterRegion      = flag.String("cluster-region", envOr("KP_APISERVER_CLUSTER_REGION", "KP_HUB_CLUSTER_REGION", ""), "optional cluster region label")
		enableConsole      = flag.Bool("enable-console", envBoolOr("KP_APISERVER_ENABLE_CONSOLE", "KP_HUB_ENABLE_CONSOLE", true), "serve the web console (set false for headless API-only mode)")
		listenAddr         = flag.String("listen-addr", envOr("KP_APISERVER_LISTEN_ADDR", "KP_HUB_LISTEN_ADDR", ":8080"), "HTTP API and console listen address")
		consoleDir         = flag.String("console-dir", envOr("KP_APISERVER_CONSOLE_DIR", "KP_HUB_CONSOLE_DIR", ""), "built web/ directory (empty uses embedded console unless --enable-console=false)")
		inspectorFile      = flag.String("inspector-file", envOr("KP_APISERVER_INSPECTOR_FILE", "", ""), "path to inspector.html on disk for hot-reloading / and /docs without rebuilding (dev only; empty uses embedded HTML)")
		keysFile           = flag.String("keys-file", envOr("KP_APISERVER_KEYS_FILE", "KP_HUB_KEYS_FILE", ""), "API key store (YAML)")
		externalURL        = flag.String("external-url", envOr("KP_APISERVER_EXTERNAL_URL", "KP_HUB_EXTERNAL_URL", ""), "public base URL of this API server (used as STS JWT issuer)")
		anon               = flag.Bool("allow-anonymous", envBoolOr("KP_APISERVER_ALLOW_ANONYMOUS", "KP_HUB_ALLOW_ANONYMOUS", false), "accept requests without an API key (private networks only)")
		stsKey             = flag.String("sts-signing-key", envOr("KP_APISERVER_STS_SIGNING_KEY", "KP_HUB_STS_SIGNING_KEY", ""), "Ed25519 PKCS#8 PEM private key (file path or inline PEM) for STS JWT issuance")
		brandName          = flag.String("brand-name", envOr("KP_APISERVER_BRAND_NAME", "KP_HUB_BRAND_NAME", "kubeport"), "platform brand name advertised by /v1/version")
		cliBinary          = flag.String("cli-binary", envOr("KP_APISERVER_CLI_BINARY", "KP_HUB_CLI_BINARY", "kpctl"), "CLI binary name referenced in API error hints")
		trustedJWKSURL     = flag.String("trusted-jwks-url", envOr("KP_APISERVER_TRUSTED_JWKS_URL", "", ""), "JWKS endpoint URL used to verify upstream delegated Bearer JWTs (e.g. kubeport-cloud)")
		trustedJWTIssuer   = flag.String("trusted-jwt-issuer", envOr("KP_APISERVER_TRUSTED_JWT_ISSUER", "", ""), "expected JWT iss claim when verifying delegated Bearer JWTs")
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

	s, err := apiserver.New(apiserver.Config{
		ClusterName:        *clusterName,
		ClusterDisplayName: *clusterDisplayName,
		ClusterRegion:      *clusterRegion,
		LocalConfig:        cfg,
		ListenAddr:         *listenAddr,
		ConsoleDir:         *consoleDir,
		InspectorFile:      *inspectorFile,
		DisableConsole:     !*enableConsole,
		KeysFile:           *keysFile,
		ConsoleURL:         *externalURL,
		AllowAnonymous:     *anon,
		STSSigningKey:      stsSigningKey,
		BrandName:          *brandName,
		CLIBinary:          *cliBinary,
		TrustedJWKSURL:     *trustedJWKSURL,
		TrustedJWTIssuer:   *trustedJWTIssuer,
	}, log)
	if err != nil {
		log.Error("unable to build apiserver", "err", err)
		os.Exit(1)
	}
	log.Info("starting kp-apiserver", "version", apiserver.Version, "cluster", *clusterName)
	err = s.Start(ctrl.SetupSignalHandler())
	_ = s.Close()
	if err != nil {
		log.Error("apiserver exited", "err", err)
		os.Exit(1)
	}
}

func envOr(key, legacyKey, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	if legacyKey != "" {
		if v, ok := os.LookupEnv(legacyKey); ok && v != "" {
			return v
		}
	}
	return fallback
}

func envBoolOr(key, legacyKey string, fallback bool) bool {
	for _, k := range []string{key, legacyKey} {
		if k == "" {
			continue
		}
		v, ok := os.LookupEnv(k)
		if !ok || strings.TrimSpace(v) == "" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "1", "true", "yes", "on":
			return true
		case "0", "false", "no", "off":
			return false
		}
	}
	return fallback
}
