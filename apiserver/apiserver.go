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

// Package apiserver implements KubePort's stateless single-cluster management,
// authentication, catalog, troubleshooting, and whitelisted Kubernetes CRD
// aggregation REST gateway, Ed25519 STS token issuer, and embedded OpenAPI 3.1
// Inspector.
package apiserver

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/scclabs/kubeport/apiserver/auth"
	"github.com/scclabs/kubeport/apiserver/cache"
	"github.com/scclabs/kubeport/apiserver/handlers"
	"github.com/scclabs/kubeport/apiserver/harbor"
	"github.com/scclabs/kubeport/apiserver/k8sproxy"
	"github.com/scclabs/kubeport/apiserver/server"
	"github.com/scclabs/kubeport/apiserver/sts"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

const defaultClusterName = "local"

// Version is the API server build, injected with -ldflags at release time.
var Version = "dev"

// Config configures the stateless single-cluster kp-apiserver process.
type Config struct {
	// ListenAddr is the API/console listen address.
	ListenAddr string
	// InspectorFile points at an inspector.html file on disk for dev live-reload.
	InspectorFile string
	// ConsoleDir serves the web console bundle from a directory instead of the
	// copy embedded at build time (front-end development only).
	ConsoleDir string
	// DisableConsole disables serving the web console (including the embedded bundle).
	DisableConsole bool
	// DefaultTimeout bounds a single upstream request with no deadline of its own.
	DefaultTimeout time.Duration
	// KeysFile is the API key store. Empty with AllowAnonymous=false and no
	// TrustedJWKSURL rejects every request.
	KeysFile string
	// AllowAnonymous admits requests without a token (private networks only).
	AllowAnonymous bool
	// KeysReloadInterval is how often KeysFile is re-read for hot key
	// rotation/revocation (default 5s; negative disables reloading).
	KeysReloadInterval time.Duration
	// WorkspaceAccountsNamespace holds Tier-2 workspace ServiceAccounts
	// reconciled by NamespaceAccess / `kubectl ws access` (default "workspace-accounts").
	WorkspaceAccountsNamespace string
	// WorkspaceManagersNamespace holds Tier-1 platform admin ServiceAccounts
	// managed by `kubectl ws platform` (default "workspace-managers").
	WorkspaceManagersNamespace string
	// RateLimit is the default per-caller request budget (zero disables);
	// API keys may override it with their own rateLimit block.
	RateLimit RateLimitDefaults
	// ConsoleURL is the API server's external URL used as the STS JWT issuer.
	ConsoleURL string
	// STSSigningKey is a PKCS#8 Ed25519 private key PEM for data-plane STS JWT issuance.
	STSSigningKey []byte
	// ClusterName is the logical cluster identifier advertised by the gateway.
	ClusterName string
	// ClusterDisplayName is the human-readable cluster name shown by the console.
	ClusterDisplayName string
	// ClusterRegion is an optional region label reported by the gateway.
	ClusterRegion string
	// LocalConfig is the Kubernetes REST config of the single cluster served by this gateway.
	LocalConfig *rest.Config
	// BrandName overrides the platform brand name reported by /v1/version.
	BrandName string
	// CLIBinary overrides the CLI command name referenced in API error hints.
	CLIBinary string
	// TrustedJWKSURL enables stateless verification of upstream control-plane Bearer JWTs.
	TrustedJWKSURL string
	// TrustedJWTIssuer constrains accepted delegated JWT `iss` claims when set.
	TrustedJWTIssuer string
	// TrustedJWTAudience constrains accepted delegated JWT `aud` claims when set.
	TrustedJWTAudience string
	// TrustedJWTAllowAdmin lets delegated JWTs carry namespaces ["*"]
	// (cluster admin). Off by default; admins use static API keys.
	TrustedJWTAllowAdmin bool
	// TrustedJWTGroupsClaim names the IdP claim holding group membership
	// (default "groups") when a JWT carries no namespaces claim.
	TrustedJWTGroupsClaim string
	// TrustedJWTNamespacePrefix maps IdP groups like "kp-ns-team-a" to the
	// namespace "team-a" for delegated JWTs.
	TrustedJWTNamespacePrefix string
	// TrustedJWTAdminGroup grants cluster admin to members of this IdP group.
	TrustedJWTAdminGroup string
	// OIDCIssuer and OIDCClientID advertise stateless browser PKCE login via
	// /v1/auth/config. Empty disables the OIDC button; API keys still work.
	OIDCIssuer      string
	OIDCClientID    string
	OIDCScopes      []string
	OIDCRedirectURI string
	// EnableImpersonation forwards Impersonate-User/Group for namespace-restricted principals.
	EnableImpersonation bool
	// DisableK8sProxy disables the whitelisted native Kubernetes resource
	// passthrough at /v1/k8s/... (enabled by default).
	DisableK8sProxy bool
	// SystemNamespace holds cluster-wide platform ConfigMaps.
	SystemNamespace string
	// DefaultStorageClass overrides the default block StorageClass reported in catalogs.
	DefaultStorageClass string
	// SharedStorageClass overrides the shared ReadWriteMany StorageClass reported in catalogs.
	SharedStorageClass string
	// DefaultRegistry overrides the default OCI registry prefix reported by /v1/capabilities.
	DefaultRegistry string
	// HarborURL enables the stateless Harbor v2 image catalog, private repository
	// browser/delete, and scoped Project Robot external push/pull token endpoints.
	HarborURL string
	// HarborUsername and HarborPassword hold the dedicated non-admin platform
	// System Robot credentials injected via environment/secretKeyRef.
	HarborUsername string
	HarborPassword string
	// HarborCAFile optionally points to a PEM Root CA bundle for Harbor TLS verification.
	HarborCAFile string
	// HarborInsecure skips TLS verification when talking to Harbor (dev/private CA only).
	HarborInsecure bool
	// HarborPublicProject names the Harbor project serving platform public images (default "public").
	HarborPublicProject string
	// HarborProjectPrefix optionally prefixes per-namespace Harbor projects (default "").
	HarborProjectPrefix string
	// HarborRobotDefaultDurationDays sets the default lifetime in days for minted external tokens (default 30).
	HarborRobotDefaultDurationDays int
	// HarborRobotMaxDurationDays caps the lifetime in days for minted external tokens (default 365).
	HarborRobotMaxDurationDays int
	// EnableVolTrash overrides automatic detection of voltrash capability when non-nil.
	EnableVolTrash *bool
	// Catalog optionally pre-seeds the addressable Kubernetes kinds (defaults to CoreKinds).
	Catalog *kinds.Catalog
	// Discovery optionally overrides Kubernetes API discovery (for tests).
	Discovery discovery.DiscoveryInterface
}

// Server is the running single-cluster REST API gateway and inspector host.
type Server struct {
	cfg        Config
	log        *slog.Logger
	keys       *auth.Store
	sts        *sts.Issuer
	kinds      *kinds.Catalog
	cache      *cache.Store
	handlers   *handlers.Handler
	k8sProxy   http.HandlerFunc
	aggregated http.HandlerFunc
	guard      *guard

	localCfg       *rest.Config
	localDyn       dynamic.Interface
	localCS        kubernetes.Interface
	localTransport http.RoundTripper
	impMu          sync.Mutex
	impPool        map[string]*scoped
	localVerMu     sync.RWMutex
	localVer       string
	localVerProbed bool

	discMu       sync.Mutex
	disc         discovery.DiscoveryInterface
	discSyncedAt time.Time

	liveOpenAPIMu        sync.RWMutex
	liveSchemas          map[string]map[string]any // keyed by "<group>/<version>/<Kind>"
	liveSchemaHash       string
	liveOpenAPIJSON      []byte
	liveOpenAPIETag      string
	installedOpenAPIKey  string
	installedOpenAPIJSON []byte
	installedOpenAPIETag string
}

// New wires the stateless single-cluster API server against cfg.LocalConfig.
func New(cfg Config, log *slog.Logger) (*Server, error) { //nolint:gocritic // value copy prevents post-start mutation
	if cfg.LocalConfig == nil {
		return nil, errors.New("apiserver: LocalConfig is required")
	}
	if cfg.ClusterName == "" {
		cfg.ClusterName = defaultClusterName
	}
	if cfg.DefaultTimeout == 0 {
		cfg.DefaultTimeout = 60 * time.Second
	}
	if cfg.BrandName == "" {
		cfg.BrandName = "kubeport"
	}
	if cfg.CLIBinary == "" {
		cfg.CLIBinary = "kpctl"
	}
	if log == nil {
		log = slog.Default()
	}

	localCfg := rest.CopyConfig(cfg.LocalConfig)
	if localCfg.Timeout == 0 {
		localCfg.Timeout = cfg.DefaultTimeout
	}
	if localCfg.QPS == 0 {
		localCfg.QPS = 50
	}
	if localCfg.Burst == 0 {
		localCfg.Burst = 100
	}

	// A console OIDC login always targets the same IdP whose JWTs the gateway
	// verifies, so its issuer is the natural default for the trusted issuer.
	if cfg.OIDCIssuer != "" && cfg.TrustedJWTIssuer == "" {
		cfg.TrustedJWTIssuer = cfg.OIDCIssuer
	}

	stsIssuer, err := sts.NewIssuer(cfg.ConsoleURL, cfg.STSSigningKey)
	if err != nil {
		return nil, err
	}

	kindCat := cfg.Catalog
	if kindCat == nil {
		kindCat = kinds.NewCatalog()
	}
	if cfg.SystemNamespace == "" {
		cfg.SystemNamespace = wellknown.DefaultSystemNS
	}
	if cfg.WorkspaceAccountsNamespace == "" {
		cfg.WorkspaceAccountsNamespace = auth.DefaultWorkspaceAccountsNS
	}
	if cfg.WorkspaceManagersNamespace == "" {
		cfg.WorkspaceManagersNamespace = auth.DefaultWorkspaceManagersNS
	}

	localTransport, _ := rest.TransportFor(localCfg)
	// Informer watches and streaming :logs?follow=true calls share dynClient/csClient;
	// client-go Watch/Stream does not clear http.Client.Timeout, so keep Timeout=0
	// and rely on per-request context deadlines instead.
	streamCfg := rest.CopyConfig(localCfg)
	streamCfg.Timeout = 0
	var dynClient dynamic.Interface
	var csClient kubernetes.Interface
	if localTransport != nil {
		baseHTTP := &http.Client{Transport: localTransport}
		dynClient, _ = dynamic.NewForConfigAndClient(streamCfg, baseHTTP)
		csClient, _ = kubernetes.NewForConfigAndClient(streamCfg, baseHTTP)
	} else {
		dynClient, _ = dynamic.NewForConfig(streamCfg)
		csClient, _ = kubernetes.NewForConfig(streamCfg)
	}

	keys, err := auth.New(&auth.Options{
		KeysFile:                  cfg.KeysFile,
		AllowAnonymous:            cfg.AllowAnonymous,
		TrustedJWKSURL:            cfg.TrustedJWKSURL,
		TrustedJWTIssuer:          cfg.TrustedJWTIssuer,
		TrustedJWTAudience:        cfg.TrustedJWTAudience,
		TrustedJWTAllowAdmin:      cfg.TrustedJWTAllowAdmin,
		TrustedJWTGroupsClaim:     cfg.TrustedJWTGroupsClaim,
		TrustedJWTNamespacePrefix: cfg.TrustedJWTNamespacePrefix,
		TrustedJWTAdminGroup:      cfg.TrustedJWTAdminGroup,
		Workspace: &auth.WorkspaceAuthOptions{
			Clientset:         csClient,
			Dynamic:           dynClient,
			AccountsNamespace: cfg.WorkspaceAccountsNamespace,
			ManagersNamespace: cfg.WorkspaceManagersNamespace,
		},
	})
	if err != nil {
		return nil, err
	}

	var harborClient *harbor.Client
	if cfg.HarborURL != "" {
		var hErr error
		harborClient, hErr = harbor.NewClient(&harbor.Config{
			URL:                      cfg.HarborURL,
			Username:                 cfg.HarborUsername,
			Password:                 cfg.HarborPassword,
			CAFile:                   cfg.HarborCAFile,
			Insecure:                 cfg.HarborInsecure,
			PublicProject:            cfg.HarborPublicProject,
			ProjectPrefix:            cfg.HarborProjectPrefix,
			RobotDefaultDurationDays: cfg.HarborRobotDefaultDurationDays,
			RobotMaxDurationDays:     cfg.HarborRobotMaxDurationDays,
		})
		if hErr != nil {
			return nil, hErr
		}
		if cfg.DefaultRegistry == "" {
			cfg.DefaultRegistry = harborClient.RegistryHost()
		}
	}

	cacheStore := cache.NewStore(&cache.StoreConfig{
		ClusterName:       cfg.ClusterName,
		SystemNamespace:   cfg.SystemNamespace,
		DefaultStorageCls: cfg.DefaultStorageClass,
		SharedStorageCls:  cfg.SharedStorageClass,
		DefaultRegistry:   cfg.DefaultRegistry,
		HarborEnabled:     harborClient != nil,
		EnableVolTrash:    cfg.EnableVolTrash,
		Kinds:             kindCat,
		Dynamic:           dynClient,
		Clientset:         csClient,
		Log:               log,
	})

	s := &Server{
		cfg:            cfg,
		log:            log,
		keys:           keys,
		sts:            stsIssuer,
		kinds:          kindCat,
		cache:          cacheStore,
		localCfg:       localCfg,
		localDyn:       dynClient,
		localCS:        csClient,
		localTransport: localTransport,
		disc:           cfg.Discovery,
	}
	s.guard = newGuard(s.keys.Authenticate, cfg.RateLimit, log)
	s.handlers = handlers.New(&handlers.Deps{
		ClusterName:  cfg.ClusterName,
		CLIBinary:    cfg.CLIBinary,
		Cache:        cacheStore,
		Harbor:       harborClient,
		STS:          stsIssuer,
		Log:          log,
		Authenticate: s.authenticate,
		RequireNamespaceExists: func(ctx context.Context, cluster, ns string) error {
			return s.requireNamespaceExists(ctx, cluster, ns)
		},
		ResolveHarborProject: func(ctx context.Context, ns string) string {
			ws := s.workspaceSummary(ctx, ns)
			if ws == nil {
				return ""
			}
			return unstructuredNestedString(ws, "status", "registry", "project")
		},
		SyncDiscovery: s.syncDiscovery,
		DynamicFor: func(ctx context.Context, p *identity.Principal, cluster, ns string) (dynamic.Interface, error) {
			sc, sErr := s.scopeFor(ctx, cluster, p, ns)
			if sErr != nil {
				return nil, sErr
			}
			return sc.dyn, nil
		},
		ClientsetFor: func(ctx context.Context, p *identity.Principal, cluster, ns string) (kubernetes.Interface, error) {
			sc, sErr := s.scopeFor(ctx, cluster, p, ns)
			if sErr != nil {
				return nil, sErr
			}
			if sc.cs != nil {
				return sc.cs, nil
			}
			return clientsetFor(sc.cfg)
		},
		StreamLogs: func(w http.ResponseWriter, r *http.Request, p *identity.Principal, kind *kinds.Kind, name, ns string) {
			sc, sErr := s.scopeFor(r.Context(), cfg.ClusterName, p, ns)
			if sErr != nil {
				writeErr(w, FromAPI(sErr))
				return
			}
			s.streamLogs(w, r, sc, kind, name, ns)
		},
		ExecWorkload: func(w http.ResponseWriter, r *http.Request, p *identity.Principal, kind *kinds.Kind, name, ns string) {
			sc, sErr := s.scopeFor(r.Context(), cfg.ClusterName, p, ns)
			if sErr != nil {
				writeErr(w, FromAPI(sErr))
				return
			}
			s.execWorkload(w, r, sc, kind, name, ns)
		},
		MapError: FromAPI,
	})
	if !cfg.DisableK8sProxy {
		proxy, pErr := k8sproxy.New(&k8sproxy.Options{
			BaseConfig:             localCfg,
			Authenticate:           s.authenticate,
			RequireNamespaceExists: s.requireNamespaceExists,
			EnableImpersonation:    cfg.EnableImpersonation,
			ClusterName:            cfg.ClusterName,
			DefaultTimeout:         cfg.DefaultTimeout,
			Log:                    log,
		})
		if pErr != nil {
			return nil, pErr
		}
		s.k8sProxy = proxy.ServeHTTP
		s.aggregated = proxy.ServeAggregated
	}
	return s, nil
}

// authenticate resolves the caller, reusing the Principal the /v1 guard
// middleware already resolved for this request.
func (s *Server) authenticate(r *http.Request) (*identity.Principal, error) {
	if p, ok := principalFromContext(r.Context()); ok {
		return p, nil
	}
	return s.keys.Authenticate(r)
}

// Start launches the REST API server, blocking until ctx is cancelled.
func (s *Server) Start(ctx context.Context) error {
	gateway := server.New(s.Routes(), s.log)

	go func() {
		s.refreshLocalVersion(ctx)
		s.syncDiscovery(ctx, false)
		s.cache.Start(ctx)
	}()

	if s.cfg.KeysFile != "" && s.cfg.KeysReloadInterval >= 0 {
		go s.keys.WatchKeys(ctx, s.cfg.KeysReloadInterval, s.log)
	}

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := gateway.Shutdown(shutdownCtx); err != nil {
			s.log.Error("apiserver: shutdown", "err", err)
		}
	}()

	s.log.Info("apiserver: listening",
		"cluster", s.cfg.ClusterName,
		"addr", s.cfg.ListenAddr,
		"console", !s.cfg.DisableConsole,
		"k8sProxy", !s.cfg.DisableK8sProxy,
		"callerQPS", s.cfg.RateLimit.QPS,
		"callerMaxStreams", s.cfg.RateLimit.MaxStreams,
	)
	return gateway.Serve(s.cfg.ListenAddr)
}

// Close releases server resources.
func (s *Server) Close() error { return nil }

// STS exposes the API server's Ed25519 STS token issuer.
func (s *Server) STS() *sts.Issuer { return s.sts }

// Log exposes the structured logger.
func (s *Server) Log() *slog.Logger { return s.log }

func (s *Server) brandName() string {
	if s.cfg.BrandName != "" {
		return s.cfg.BrandName
	}
	return "kubeport"
}

func (s *Server) cliBinary() string {
	if s.cfg.CLIBinary != "" {
		return s.cfg.CLIBinary
	}
	return "kpctl"
}

func (s *Server) localClusterItem(ctx context.Context) ListItem {
	displayName := s.cfg.ClusterDisplayName
	if displayName == "" {
		displayName = s.cfg.ClusterName
	}
	return ListItem{
		Name:              s.cfg.ClusterName,
		DisplayName:       displayName,
		Region:            s.cfg.ClusterRegion,
		Phase:             "Ready",
		KubernetesVersion: s.localK8sVersion(ctx),
		Ready:             true,
	}
}

func (s *Server) localK8sVersion(ctx context.Context) string {
	s.localVerMu.RLock()
	ver := s.localVer
	probed := s.localVerProbed
	s.localVerMu.RUnlock()
	if probed {
		return ver
	}
	s.refreshLocalVersion(ctx)
	s.localVerMu.RLock()
	ver = s.localVer
	s.localVerMu.RUnlock()
	return ver
}

func (s *Server) refreshLocalVersion(ctx context.Context) {
	if s.localCfg == nil {
		return
	}
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	cfg := rest.CopyConfig(s.localCfg)
	if deadline, ok := probeCtx.Deadline(); ok {
		if d := time.Until(deadline); d > 0 && (cfg.Timeout == 0 || d < cfg.Timeout) {
			cfg.Timeout = d
		}
	}
	cs, err := discovery.NewDiscoveryClientForConfig(cfg)
	var ver string
	if err == nil {
		if info, vErr := cs.ServerVersion(); vErr == nil && info != nil {
			ver = info.GitVersion
		}
	}

	s.localVerMu.Lock()
	if ver != "" {
		s.localVer = ver
	}
	s.localVerProbed = true
	s.localVerMu.Unlock()
}
