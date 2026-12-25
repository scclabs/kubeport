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

// kp-apiserver is the stateless single-cluster management, authentication,
// troubleshooting, and whitelisted Kubernetes CRD aggregation gateway.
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
	"time"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/scclabs/kubeport/apiserver"
	"github.com/scclabs/kubeport/apiserver/auth"
	"github.com/scclabs/kubeport/pkg/version"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "keygen" {
		os.Exit(runKeygen(os.Args[2:], os.Stdout, os.Stderr))
	}

	var (
		kubeconfig                 = flag.String("kubeconfig", envOr("KUBECONFIG", ""), "path to a kubeconfig file (empty uses in-cluster config or default loading rules)")
		clusterName                = flag.String("cluster-name", envOr("KP_APISERVER_CLUSTER_NAME", "local"), "logical cluster name advertised by this API server")
		clusterDisplayName         = flag.String("cluster-display-name", envOr("KP_APISERVER_CLUSTER_DISPLAY_NAME", ""), "human-readable cluster display name shown in the console")
		clusterRegion              = flag.String("cluster-region", envOr("KP_APISERVER_CLUSTER_REGION", ""), "optional cluster region label")
		enableConsole              = flag.Bool("enable-console", envBoolOr("KP_APISERVER_ENABLE_CONSOLE", true), "serve the web console and /docs OpenAPI Explorer (set false for headless API-only mode)")
		listenAddr                 = flag.String("listen-addr", envOr("KP_APISERVER_LISTEN_ADDR", ":8080"), "HTTP API and console listen address")
		metricsAddr                = flag.String("metrics-addr", envOr("KP_APISERVER_METRICS_ADDR", ""), "optional dedicated Prometheus /metrics listen address (e.g. :9090)")
		consoleDir                 = flag.String("console-dir", envOr("KP_APISERVER_CONSOLE_DIR", ""), "serve the web console bundle from this directory instead of the embedded copy (front-end dev only)")
		keysFile                   = flag.String("keys-file", envOr("KP_APISERVER_KEYS_FILE", ""), "API key store (YAML)")
		workspaceAccountsNS        = flag.String("workspace-accounts-namespace", envOr("KP_APISERVER_WORKSPACE_ACCOUNTS_NAMESPACE", auth.DefaultWorkspaceAccountsNS), "namespace holding Tier-2 workspace ServiceAccounts (kubectl ws access)")
		workspaceManagersNS        = flag.String("workspace-managers-namespace", envOr("KP_APISERVER_WORKSPACE_MANAGERS_NAMESPACE", auth.DefaultWorkspaceManagersNS), "namespace holding Tier-1 platform admin ServiceAccounts (kubectl ws platform)")
		externalURL                = flag.String("external-url", envOr("KP_APISERVER_EXTERNAL_URL", ""), "public base URL of this API server (used as STS JWT issuer and OpenAPI server URL)")
		anon                       = flag.Bool("allow-anonymous", envBoolOr("KP_APISERVER_ALLOW_ANONYMOUS", false), "accept requests without an API key (private networks only)")
		stsKey                     = flag.String("sts-signing-key", envOr("KP_APISERVER_STS_SIGNING_KEY", ""), "Ed25519 PKCS#8 PEM private key (file path or inline PEM; multi-key PEM bundle enables zero-downtime key rotation)")
		brandName                  = flag.String("brand-name", envOr("KP_APISERVER_BRAND_NAME", "kubeport"), "platform brand name advertised by /v1/version")
		trustedJWKSURL             = flag.String("trusted-jwks-url", envOr("KP_APISERVER_TRUSTED_JWKS_URL", ""), "JWKS endpoint URL used to verify upstream delegated Bearer JWTs")
		trustedJWTIssuer           = flag.String("trusted-jwt-issuer", envOr("KP_APISERVER_TRUSTED_JWT_ISSUER", ""), "expected JWT iss claim when verifying delegated Bearer JWTs")
		trustedJWTAudience         = flag.String("trusted-jwt-audience", envOr("KP_APISERVER_TRUSTED_JWT_AUDIENCE", ""), "expected JWT aud claim when verifying delegated Bearer JWTs")
		trustedJWTGroups           = flag.String("oidc-groups-claim", envOr("KP_APISERVER_OIDC_GROUPS_CLAIM", "groups"), "IdP claim carrying group membership when a JWT has no namespaces claim")
		jwtNamespacePrefix         = flag.String("oidc-namespace-prefix", envOr("KP_APISERVER_OIDC_NAMESPACE_PREFIX", ""), "IdP group prefix mapped to namespaces (e.g. kp-ns- maps kp-ns-team-a to team-a)")
		jwtAdminGroup              = flag.String("oidc-admin-group", envOr("KP_APISERVER_OIDC_ADMIN_GROUP", ""), "IdP group whose members become cluster admins")
		oidcIssuer                 = flag.String("oidc-issuer", envOr("KP_APISERVER_OIDC_ISSUER", ""), "public IdP issuer advertised to the console for stateless PKCE login")
		oidcClientID               = flag.String("oidc-client-id", envOr("KP_APISERVER_OIDC_CLIENT_ID", ""), "public OIDC client id used by the console (PKCE, no secret)")
		oidcScopes                 = flag.String("oidc-scopes", envOr("KP_APISERVER_OIDC_SCOPES", "openid,profile,email"), "comma-separated OIDC scopes requested by the console")
		oidcRedirectURI            = flag.String("oidc-redirect-uri", envOr("KP_APISERVER_OIDC_REDIRECT_URI", ""), "optional public redirect_uri (defaults to <console>/auth/callback)")
		trustedJWTAdmin            = flag.Bool("trusted-jwt-allow-admin", envBoolOr("KP_APISERVER_TRUSTED_JWT_ALLOW_ADMIN", false), "accept delegated JWTs whose namespaces claim is [\"*\"] (cluster admin)")
		enableImpersonation        = flag.Bool("enable-impersonation", envBoolOr("KP_APISERVER_ENABLE_IMPERSONATION", false), "forward Kubernetes User Impersonation headers for namespace-restricted callers")
		enableK8sProxy             = flag.Bool("enable-k8s-proxy", envBoolOr("KP_APISERVER_ENABLE_K8S_PROXY", true), "expose the whitelisted native Kubernetes passthrough at /v1/k8s/...")
		systemNamespace            = flag.String("system-namespace", envOr("KP_APISERVER_SYSTEM_NAMESPACE", wellknown.DefaultSystemNS), "namespace holding platform ConfigMaps")
		defaultStorageClass        = flag.String("default-storage-class", envOr("KP_APISERVER_DEFAULT_STORAGE_CLASS", ""), "override default block StorageClass reported in catalogs")
		sharedStorageClass         = flag.String("shared-storage-class", envOr("KP_APISERVER_SHARED_STORAGE_CLASS", ""), "override shared ReadWriteMany StorageClass (empty auto-detects a class)")
		defaultRegistry            = flag.String("default-registry", envOr("KP_APISERVER_DEFAULT_REGISTRY", ""), "override default OCI registry prefix reported by /v1/capabilities")
		harborURL                  = flag.String("harbor-url", envOr("KP_HARBOR_URL", ""), "Harbor v2 base URL enabling image catalog, repository management, and scoped push/pull robot tokens")
		harborUsername             = flag.String("harbor-username", envOr("KP_HARBOR_USERNAME", ""), "Harbor dedicated non-admin platform System Robot username")
		harborPassword             = flag.String("harbor-password", envOr("KP_HARBOR_PASSWORD", ""), "Harbor dedicated non-admin platform System Robot password")
		harborCAFile               = flag.String("harbor-ca-file", envOr("KP_HARBOR_CA_FILE", ""), "optional PEM Root CA bundle path for Harbor TLS verification")
		harborInsecure             = flag.Bool("harbor-insecure", envBoolOr("KP_HARBOR_INSECURE", false), "skip TLS certificate verification when connecting to Harbor")
		harborPublicProject        = flag.String("harbor-public-project", envOr("KP_HARBOR_PUBLIC_PROJECT", "public"), "Harbor project serving the platform public image catalog")
		harborProjectPrefix        = flag.String("harbor-project-prefix", envOr("KP_HARBOR_PROJECT_PREFIX", ""), "optional prefix applied when mapping Kubernetes namespaces to Harbor project names")
		harborRobotDefaultDuration = flag.Int("harbor-robot-default-duration-days", envIntOr("KP_HARBOR_ROBOT_DEFAULT_DURATION_DAYS", 30), "default lifetime in days for minted external docker push/pull robot tokens")
		harborRobotMaxDuration     = flag.Int("harbor-robot-max-duration-days", envIntOr("KP_HARBOR_ROBOT_MAX_DURATION_DAYS", 365), "maximum lifetime in days for minted external docker push/pull robot tokens")
		keysReload                 = flag.Duration("keys-reload-interval", envDurationOr("KP_APISERVER_KEYS_RELOAD_INTERVAL", 5*time.Second), "how often --keys-file is re-read for hot key rotation (negative disables)")
		callerQPS                  = flag.Float64("caller-qps", envFloatOr("KP_APISERVER_CALLER_QPS", 0), "default per-caller sustained request rate (0 disables; keys may override via rateLimit)")
		callerBurst                = flag.Int("caller-burst", int(envFloatOr("KP_APISERVER_CALLER_BURST", 0)), "default per-caller burst (0 derives 2x QPS)")
		callerMaxStreams           = flag.Int("caller-max-streams", envIntOr("KP_APISERVER_CALLER_MAX_STREAMS", 64), "default per-caller concurrent watch/logs/exec streams (0 disables)")
		callerIPQPS                = flag.Float64("caller-ip-qps", envFloatOr("KP_APISERVER_CALLER_IP_QPS", 0), "pre-auth invalid-credential rate limit per client IP (0 uses default 100 QPS; negative disables)")
		callerIPBurst              = flag.Int("caller-ip-burst", envIntOr("KP_APISERVER_CALLER_IP_BURST", 0), "pre-auth invalid-credential burst per client IP (0 derives from QPS)")
		debug                      = flag.Bool("debug", envBoolOr("KP_APISERVER_DEBUG", false), "enable debug logging")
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

	var stsSigningKey []byte
	if *stsKey != "" {
		if strings.Contains(*stsKey, "BEGIN ") {
			stsSigningKey = []byte(*stsKey)
		} else {
			raw, readErr := os.ReadFile(*stsKey) // #nosec G304 -- operator-supplied path
			if readErr != nil {
				log.Error("unable to read --sts-signing-key", "err", readErr)
				os.Exit(1)
			}
			stsSigningKey = raw
		}
	}

	s, err := apiserver.New(apiserver.Config{
		ClusterName:                *clusterName,
		ClusterDisplayName:         *clusterDisplayName,
		ClusterRegion:              *clusterRegion,
		LocalConfig:                cfg,
		ListenAddr:                 *listenAddr,
		MetricsAddr:                *metricsAddr,
		ConsoleDir:                 *consoleDir,
		DisableConsole:             !*enableConsole,
		KeysFile:                   *keysFile,
		KeysReloadInterval:         *keysReload,
		WorkspaceAccountsNamespace: *workspaceAccountsNS,
		WorkspaceManagersNamespace: *workspaceManagersNS,
		RateLimit: apiserver.RateLimitDefaults{
			QPS:        *callerQPS,
			Burst:      *callerBurst,
			MaxStreams: *callerMaxStreams,
			IPQPS:      *callerIPQPS,
			IPBurst:    *callerIPBurst,
		},
		ConsoleURL:                     *externalURL,
		AllowAnonymous:                 *anon,
		STSSigningKey:                  stsSigningKey,
		BrandName:                      *brandName,
		TrustedJWKSURL:                 *trustedJWKSURL,
		TrustedJWTIssuer:               *trustedJWTIssuer,
		TrustedJWTAudience:             *trustedJWTAudience,
		TrustedJWTGroupsClaim:          *trustedJWTGroups,
		TrustedJWTNamespacePrefix:      *jwtNamespacePrefix,
		TrustedJWTAdminGroup:           *jwtAdminGroup,
		OIDCIssuer:                     *oidcIssuer,
		OIDCClientID:                   *oidcClientID,
		OIDCScopes:                     splitCSV(*oidcScopes),
		OIDCRedirectURI:                *oidcRedirectURI,
		TrustedJWTAllowAdmin:           *trustedJWTAdmin,
		EnableImpersonation:            *enableImpersonation,
		DisableK8sProxy:                !*enableK8sProxy,
		SystemNamespace:                *systemNamespace,
		DefaultStorageClass:            *defaultStorageClass,
		SharedStorageClass:             *sharedStorageClass,
		DefaultRegistry:                *defaultRegistry,
		HarborURL:                      *harborURL,
		HarborUsername:                 *harborUsername,
		HarborPassword:                 *harborPassword,
		HarborCAFile:                   *harborCAFile,
		HarborInsecure:                 *harborInsecure,
		HarborPublicProject:            *harborPublicProject,
		HarborProjectPrefix:            *harborProjectPrefix,
		HarborRobotDefaultDurationDays: *harborRobotDefaultDuration,
		HarborRobotMaxDurationDays:     *harborRobotMaxDuration,
	}, log)
	if err != nil {
		log.Error("unable to build apiserver", "err", err)
		os.Exit(1)
	}
	ver := version.Version
	if ver == "" {
		ver = "dev"
	}
	log.Info("starting kp-apiserver",
		"version", ver,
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

func splitCSV(raw string) []string {
	var out []string
	for _, item := range strings.Split(raw, ",") {
		if v := strings.TrimSpace(item); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func envOr(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}

func envFloatOr(key string, fallback float64) float64 {
	if v, err := strconv.ParseFloat(strings.TrimSpace(os.Getenv(key)), 64); err == nil {
		return v
	}
	return fallback
}

func envIntOr(key string, fallback int) int {
	if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv(key))); err == nil {
		return v
	}
	return fallback
}

func envDurationOr(key string, fallback time.Duration) time.Duration {
	if v, err := time.ParseDuration(strings.TrimSpace(os.Getenv(key))); err == nil {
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
	}
	return fallback
}
