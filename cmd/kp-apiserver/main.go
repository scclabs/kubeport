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
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/scclabs/kubeport/apiserver"
	"github.com/scclabs/kubeport/apiserver/deprecation"
	"github.com/scclabs/kubeport/pkg/version"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

func main() {
	var (
		kubeconfig          = flag.String("kubeconfig", envOr("KUBECONFIG", ""), "path to a kubeconfig file (empty uses in-cluster config or default loading rules)")
		clusterName         = flag.String("cluster-name", envOr("KP_APISERVER_CLUSTER_NAME", "local"), "logical cluster name advertised by this API server")
		clusterDisplayName  = flag.String("cluster-display-name", envOr("KP_APISERVER_CLUSTER_DISPLAY_NAME", ""), "human-readable cluster display name shown in the console")
		clusterRegion       = flag.String("cluster-region", envOr("KP_APISERVER_CLUSTER_REGION", ""), "optional cluster region label")
		enableConsole       = flag.Bool("enable-console", envBoolOr("KP_APISERVER_ENABLE_CONSOLE", true), "serve the web console (set false for headless API-only mode)")
		listenAddr          = flag.String("listen-addr", envOr("KP_APISERVER_LISTEN_ADDR", ":8080"), "HTTP API and console listen address")
		consoleDir          = flag.String("console-dir", envOr("KP_APISERVER_CONSOLE_DIR", ""), "built web/ directory (empty uses embedded console unless --enable-console=false)")
		inspectorFile       = flag.String("inspector-file", envOr("KP_APISERVER_INSPECTOR_FILE", ""), "path to inspector.html on disk for hot-reloading / and /docs without rebuilding (dev only; empty uses embedded HTML)")
		keysFile            = flag.String("keys-file", envOr("KP_APISERVER_KEYS_FILE", ""), "API key store (YAML)")
		externalURL         = flag.String("external-url", envOr("KP_APISERVER_EXTERNAL_URL", ""), "public base URL of this API server (used as STS JWT issuer)")
		anon                = flag.Bool("allow-anonymous", envBoolOr("KP_APISERVER_ALLOW_ANONYMOUS", false), "accept requests without an API key (private networks only)")
		stsKey              = flag.String("sts-signing-key", envOr("KP_APISERVER_STS_SIGNING_KEY", ""), "Ed25519 PKCS#8 PEM private key (file path or inline PEM) for STS JWT issuance")
		brandName           = flag.String("brand-name", envOr("KP_APISERVER_BRAND_NAME", "kubeport"), "platform brand name advertised by /v1/version")
		cliBinary           = flag.String("cli-binary", envOr("KP_APISERVER_CLI_BINARY", "kpctl"), "CLI binary name referenced in API error hints")
		trustedJWKSURL      = flag.String("trusted-jwks-url", envOr("KP_APISERVER_TRUSTED_JWKS_URL", ""), "JWKS endpoint URL used to verify upstream delegated Bearer JWTs")
		trustedJWTIssuer    = flag.String("trusted-jwt-issuer", envOr("KP_APISERVER_TRUSTED_JWT_ISSUER", ""), "expected JWT iss claim when verifying delegated Bearer JWTs")
		enableImpersonation = flag.Bool("enable-impersonation", envBoolOr("KP_APISERVER_ENABLE_IMPERSONATION", false), "forward Kubernetes User Impersonation headers for namespace-restricted callers")
		enableK8sProxy      = flag.Bool("enable-k8s-proxy", envBoolOr("KP_APISERVER_ENABLE_K8S_PROXY", false), "expose the whitelisted native Kubernetes passthrough at /v1/k8s/... (internal platforms only)")
		systemNamespace     = flag.String("system-namespace", envOr("KP_APISERVER_SYSTEM_NAMESPACE", wellknown.DefaultSystemNS), "namespace holding platform ConfigMaps and leader-election Leases")
		leaderElect         = flag.Bool("leader-elect", envBoolOr("KP_APISERVER_LEADER_ELECT", false), "enable Lease leader election for background projection self-healing")
		deprecationSunset   = flag.String("deprecation-sunset", envOr("KP_APISERVER_DEPRECATION_SUNSET", ""), "Sunset date (YYYY-MM-DD or RFC3339) advertised on retiring domain write endpoints; empty omits the Sunset header")
		defaultStorageClass = flag.String("default-storage-class", envOr("KP_APISERVER_DEFAULT_STORAGE_CLASS", ""), "override default block StorageClass for DevBoxes and Volumes")
		sharedStorageClass  = flag.String("shared-storage-class", envOr("KP_APISERVER_SHARED_STORAGE_CLASS", ""), "override shared ReadWriteMany StorageClass (empty auto-detects a class)")
		defaultRegistry     = flag.String("default-registry", envOr("KP_APISERVER_DEFAULT_REGISTRY", ""), "override default OCI registry prefix for ImageBuilds and DevBoxCommits")
		devboxSSHGateway    = flag.String("devbox-ssh-gateway", envOr("KP_APISERVER_DEVBOX_SSH_GATEWAY", ""), "publish DevBoxes on this SSH gateway as <namespace>/<name> (empty auto-detects the first installed SSHGateway)")
		devboxHTTPEnabled   = flag.Bool("devbox-http-enabled", envBoolOr("KP_APISERVER_DEVBOX_HTTP_ENABLED", true), "project Gateway API HTTPRoute/GRPCRoute companions for DevBox custom ports")
		devboxHTTPParentRef = flag.String("devbox-http-parent-ref", envOr("KP_APISERVER_DEVBOX_HTTP_PARENT_REF", ""), "Gateway API parent gateway for DevBox HTTPRoutes as <namespace>/<name>")
		devboxHTTPSection   = flag.String("devbox-http-section-name", envOr("KP_APISERVER_DEVBOX_HTTP_SECTION_NAME", ""), "optional Gateway listener sectionName for DevBox routes")
		devboxDomain        = flag.String("devbox-domain", envOr("KP_APISERVER_DEVBOX_DOMAIN", ""), "public DNS suffix for DevBox HTTP endpoints (empty uses the platform gateway or ingress domain)")
		devboxScheme        = flag.String("devbox-http-scheme", envOr("KP_APISERVER_DEVBOX_HTTP_SCHEME", "https"), "URL scheme for DevBox HTTP endpoints: https or http")
		devboxHTTPSPort     = flag.Int("devbox-public-https-port", envIntOr("KP_APISERVER_DEVBOX_PUBLIC_HTTPS_PORT", 0), "external port used in DevBox URLs (0 uses the platform gateway port, then the ingress port, then 443/80)")
		devboxRootDiskSC    = flag.String("devbox-root-disk-storage-class", envOr("KP_APISERVER_DEVBOX_ROOT_DISK_STORAGE_CLASS", ""), "default StorageClass for DevBox root disks (empty uses the cluster default StorageClass)")
		devboxRootDiskSize  = flag.String("devbox-default-root-disk-size", envOr("KP_APISERVER_DEVBOX_DEFAULT_ROOT_DISK_SIZE", ""), "default DevBox root disk size when the request omits it (empty uses the InstanceType system disk, then 50Gi)")
		debug               = flag.Bool("debug", envBoolOr("KP_APISERVER_DEBUG", false), "enable debug logging")
	)
	flag.Parse()

	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(log)

	cfg, err := loadKubeConfig(*kubeconfig)
	if err != nil {
		log.Error("unable to load kubernetes config", "err", err)
		os.Exit(1)
	}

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

	deprecationSunsetTime, sunsetErr := deprecation.ParseSunsetDate(*deprecationSunset)
	if sunsetErr != nil {
		log.Error("invalid --deprecation-sunset", "value", *deprecationSunset, "err", sunsetErr)
		os.Exit(1)
	}

	s, err := apiserver.New(apiserver.Config{
		ClusterName:                *clusterName,
		ClusterDisplayName:         *clusterDisplayName,
		ClusterRegion:              *clusterRegion,
		LocalConfig:                cfg,
		ListenAddr:                 *listenAddr,
		ConsoleDir:                 *consoleDir,
		InspectorFile:              *inspectorFile,
		DisableConsole:             !*enableConsole,
		KeysFile:                   *keysFile,
		ConsoleURL:                 *externalURL,
		AllowAnonymous:             *anon,
		STSSigningKey:              stsSigningKey,
		BrandName:                  *brandName,
		CLIBinary:                  *cliBinary,
		TrustedJWKSURL:             *trustedJWKSURL,
		TrustedJWTIssuer:           *trustedJWTIssuer,
		EnableImpersonation:        *enableImpersonation,
		EnableK8sProxy:             *enableK8sProxy,
		SystemNamespace:            *systemNamespace,
		LeaderElect:                *leaderElect,
		DeprecationSunset:          deprecationSunsetTime,
		DefaultStorageClass:        *defaultStorageClass,
		SharedStorageClass:         *sharedStorageClass,
		DefaultRegistry:            *defaultRegistry,
		DevBoxSSHGateway:           *devboxSSHGateway,
		DevBoxHTTPEnabled:          devboxHTTPEnabled,
		DevBoxHTTPParentRef:        *devboxHTTPParentRef,
		DevBoxHTTPSectionName:      *devboxHTTPSection,
		DevBoxDomain:               *devboxDomain,
		DevBoxScheme:               *devboxScheme,
		DevBoxPublicHTTPSPort:      *devboxHTTPSPort,
		DevBoxRootDiskStorageClass: *devboxRootDiskSC,
		DevBoxDefaultRootDiskSize:  *devboxRootDiskSize,
	}, log)
	if err != nil {
		log.Error("unable to build apiserver", "err", err)
		os.Exit(1)
	}
	log.Info("starting kp-apiserver",
		"version", versionOrFallback(),
		"commit", version.Commit,
		"buildDate", version.BuildDate,
		"cluster", *clusterName,
	)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err = s.Start(ctx)
	stop()
	_ = s.Close()
	if err != nil {
		log.Error("apiserver exited", "err", err)
		os.Exit(1)
	}
}

func versionOrFallback() string {
	if version.Version != "" && version.Version != "dev" {
		return version.Version
	}
	return apiserver.Version
}

func loadKubeConfig(kubeconfig string) (*rest.Config, error) {
	if strings.TrimSpace(kubeconfig) != "" {
		return clientcmd.BuildConfigFromFlags("", kubeconfig)
	}
	if cfg, err := rest.InClusterConfig(); err == nil {
		return cfg, nil
	}
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	return clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, &clientcmd.ConfigOverrides{}).ClientConfig()
}

func envOr(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}

func envIntOr(key string, fallback int) int {
	raw, ok := os.LookupEnv(key)
	if !ok || strings.TrimSpace(raw) == "" {
		return fallback
	}
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return fallback
	}
	return value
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
	}
	return fallback
}
