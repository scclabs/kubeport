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

// Package apiserver implements kubeport's stateless single-cluster management,
// authentication, catalog, troubleshooting, and whitelisted Kubernetes CRD
// aggregation REST gateway, Ed25519 STS token issuer, Prometheus metrics, and
// embedded Web Console.
package apiserver

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/scclabs/kubeport/apiserver/auth"
	"github.com/scclabs/kubeport/apiserver/cache"
	"github.com/scclabs/kubeport/apiserver/harbor"
	"github.com/scclabs/kubeport/apiserver/k8sproxy"
	"github.com/scclabs/kubeport/apiserver/sts"
	"github.com/scclabs/kubeport/pkg/domain"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/wellknown"
	"github.com/scclabs/kubeport/web"
)

const (
	defaultClusterName   = "local"
	maxConcurrentExecOps = 32
)

// Config configures the stateless single-cluster kp-apiserver process.
type Config struct {
	// ListenAddr is the API/console HTTP listen address.
	ListenAddr string
	// MetricsAddr optionally binds a dedicated unauthenticated Prometheus /metrics listener.
	MetricsAddr string
	// ConsoleDir serves the web console bundle from a directory instead of the
	// copy embedded at build time (front-end development only).
	ConsoleDir string
	// Console optionally overrides the fs.FS serving the SPA bundle (for unit tests).
	Console fs.FS
	// DisableConsole disables serving the web console (/ and /docs).
	DisableConsole bool
	// DefaultTimeout bounds a single unary upstream request with no deadline of its own.
	DefaultTimeout time.Duration
	// KeysFile is the API key store. Empty with AllowAnonymous=false and no
	// TrustedJWKSURL/Workspace token rejects every request.
	KeysFile string
	// AllowAnonymous admits requests without a token (private networks only).
	AllowAnonymous bool
	// KeysReloadInterval is how often KeysFile is re-read for hot key
	// rotation/revocation (default 5s; negative disables reloading).
	KeysReloadInterval time.Duration
	// WorkspaceAccountsNamespace holds Tier-2 workspace ServiceAccounts
	// managed by `kubectl ws access` (default "workspace-accounts").
	WorkspaceAccountsNamespace string
	// WorkspaceManagersNamespace holds Tier-1 platform admin ServiceAccounts
	// managed by `kubectl ws platform` (default "workspace-managers").
	WorkspaceManagersNamespace string
	// RateLimit is the default per-caller request budget (zero disables);
	// API keys may override it with their own rateLimit block.
	RateLimit RateLimitDefaults
	// ConsoleURL is the API server's external URL used as STS JWT issuer and OpenAPI server URL.
	ConsoleURL string
	// STSSigningKey is a PKCS#8 Ed25519 private key PEM (or multi-key bundle) for STS JWT issuance.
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
	// TrustedJWKSURL enables stateless verification of upstream control-plane Bearer JWTs.
	TrustedJWKSURL string
	// TrustedJWTIssuer constrains accepted delegated JWT `iss` claims when set.
	TrustedJWTIssuer string
	// TrustedJWTAudience constrains accepted delegated JWT `aud` claims when set.
	TrustedJWTAudience string
	// TrustedJWTAllowAdmin lets delegated JWTs carry namespaces ["*"] (cluster admin).
	TrustedJWTAllowAdmin bool
	// TrustedJWTGroupsClaim names the IdP claim holding group membership (default "groups").
	TrustedJWTGroupsClaim string
	// TrustedJWTNamespacePrefix maps IdP groups like "kp-ns-team-a" to namespace "team-a".
	TrustedJWTNamespacePrefix string
	// TrustedJWTAdminGroup grants cluster admin to members of this IdP group.
	TrustedJWTAdminGroup string
	// OIDCIssuer and OIDCClientID advertise stateless browser PKCE login via /v1/auth/config.
	OIDCIssuer      string
	OIDCClientID    string
	OIDCScopes      []string
	OIDCRedirectURI string
	// EnableImpersonation forwards Impersonate-User/Group for namespace-restricted principals.
	EnableImpersonation bool
	// DisableK8sProxy disables the whitelisted native Kubernetes resource passthrough at /v1/k8s/...
	DisableK8sProxy bool
	// SystemNamespace holds cluster-wide platform ConfigMaps.
	SystemNamespace string
	// DefaultStorageClass overrides the default block StorageClass reported in catalogs.
	DefaultStorageClass string
	// SharedStorageClass overrides the shared ReadWriteMany StorageClass reported in catalogs.
	SharedStorageClass string
	// DefaultRegistry overrides the default OCI registry prefix reported by /v1/capabilities.
	DefaultRegistry string
	// HarborURL enables the stateless Harbor v2 image catalog, repository browser, and Project Robot tokens.
	HarborURL string
	// HarborUsername and HarborPassword hold the dedicated non-admin platform System Robot credentials.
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
	Catalog *domain.Catalog
	// Discovery optionally overrides Kubernetes API discovery (for tests).
	Discovery discovery.DiscoveryInterface
}

// Server is the running single-cluster REST API gateway and console host.
type Server struct {
	cfg        Config
	log        *slog.Logger
	keys       *auth.Store
	sts        *sts.Issuer
	kinds      *domain.Catalog
	cache      *cache.Store
	harbor     *harbor.Client
	k8sProxy   http.HandlerFunc
	aggregated http.HandlerFunc
	guard      *guard
	metrics    gatewayMetrics
	execSem    chan struct{}

	mountOnce  sync.Once
	httpRouter http.Handler
	httpSrv    *http.Server
	metricsSrv *http.Server

	started         atomic.Bool
	shuttingDown    atomic.Bool
	initialDiscDone atomic.Bool

	localCfg       *rest.Config
	localDyn       dynamic.Interface
	localCS        kubernetes.Interface
	streamDyn      dynamic.Interface
	streamCS       kubernetes.Interface
	localTransport http.RoundTripper

	impMu   sync.Mutex
	impPool map[string]*scoped

	localVerMu     sync.RWMutex
	localVer       string
	localVerProbed bool

	discMu       sync.Mutex
	disc         discovery.DiscoveryInterface
	discSyncedAt time.Time
	discRunning  bool
	discWaitCh   chan struct{}

	liveOpenAPISnap  atomic.Pointer[openAPISnapshot]
	instOpenAPIMu    sync.RWMutex
	instOpenAPICache installedOpenAPISnapshot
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
	if log == nil {
		log = slog.Default()
	}

	localCfg := rest.CopyConfig(cfg.LocalConfig)
	if localCfg.Timeout == 0 {
		localCfg.Timeout = cfg.DefaultTimeout
	}
	if localCfg.QPS == 0 {
		localCfg.QPS = 200
	}
	if localCfg.Burst == 0 {
		localCfg.Burst = 400
	}

	if cfg.OIDCIssuer != "" && cfg.TrustedJWTIssuer == "" {
		cfg.TrustedJWTIssuer = cfg.OIDCIssuer
	}

	stsIssuer, err := sts.NewIssuer(cfg.ConsoleURL, cfg.STSSigningKey)
	if err != nil {
		return nil, err
	}
	if stsIssuer.IsEphemeral() {
		log.Warn("apiserver: --sts-signing-key not configured; generated an ephemeral Ed25519 key (STS tokens will not validate across restarts or replicas)")
	}

	kindCat := cfg.Catalog
	if kindCat == nil {
		kindCat = domain.NewCatalog()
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

	localTransport, err := rest.TransportFor(localCfg)
	if err != nil {
		return nil, fmt.Errorf("apiserver: build kubernetes transport: %w", err)
	}

	// Unary client-go handles enforce DefaultTimeout; informer watches, :logs,
	// and :exec use streamCfg (Timeout=0) governed by per-request contexts.
	unaryCfg := rest.CopyConfig(localCfg)
	unaryCfg.Timeout = 0 // Timeout enforced via http.Client.Timeout below
	unaryHTTP := &http.Client{Transport: localTransport, Timeout: localCfg.Timeout}
	unaryDyn, err := dynamic.NewForConfigAndClient(unaryCfg, unaryHTTP)
	if err != nil {
		return nil, fmt.Errorf("apiserver: build dynamic client: %w", err)
	}
	unaryCS, err := kubernetes.NewForConfigAndClient(unaryCfg, unaryHTTP)
	if err != nil {
		return nil, fmt.Errorf("apiserver: build typed clientset: %w", err)
	}

	streamCfg := rest.CopyConfig(localCfg)
	streamCfg.Timeout = 0
	streamHTTP := &http.Client{Transport: localTransport}
	streamDyn, err := dynamic.NewForConfigAndClient(streamCfg, streamHTTP)
	if err != nil {
		return nil, fmt.Errorf("apiserver: build stream dynamic client: %w", err)
	}
	streamCS, err := kubernetes.NewForConfigAndClient(streamCfg, streamHTTP)
	if err != nil {
		return nil, fmt.Errorf("apiserver: build stream clientset: %w", err)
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
		AccountsNamespace: cfg.WorkspaceAccountsNamespace,
		ManagersNamespace: cfg.WorkspaceManagersNamespace,
		DefaultStorageCls: cfg.DefaultStorageClass,
		SharedStorageCls:  cfg.SharedStorageClass,
		DefaultRegistry:   cfg.DefaultRegistry,
		HarborEnabled:     harborClient != nil,
		EnableVolTrash:    cfg.EnableVolTrash,
		Kinds:             kindCat,
		Dynamic:           streamDyn,
		Clientset:         unaryCS,
		Log:               log,
	})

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
			Clientset:            unaryCS,
			Dynamic:              unaryDyn,
			AccountsNamespace:    cfg.WorkspaceAccountsNamespace,
			ManagersNamespace:    cfg.WorkspaceManagersNamespace,
			LookupServiceAccount: cacheStore.LookupServiceAccount,
			LookupWorkspaceByName: func(wsName string) (auth.WorkspaceState, bool, bool) {
				gov, found, synced := cacheStore.WorkspaceGovernanceByName(wsName)
				return auth.WorkspaceState{
					Namespace:    gov.Namespace,
					Suspended:    gov.Suspended,
					HoldAndDrain: gov.HoldAndDrain,
					Deleting:     gov.Deleting,
				}, found, synced
			},
			LookupWorkspaceByNamespace: func(ns string) (auth.WorkspaceState, bool, bool) {
				gov, found, synced := cacheStore.WorkspaceGovernanceByNamespace(ns)
				return auth.WorkspaceState{
					Namespace:    gov.Namespace,
					Suspended:    gov.Suspended,
					HoldAndDrain: gov.HoldAndDrain,
					Deleting:     gov.Deleting,
				}, found, synced
			},
		},
	})
	if err != nil {
		return nil, err
	}

	s := &Server{
		cfg:            cfg,
		log:            log,
		keys:           keys,
		sts:            stsIssuer,
		kinds:          kindCat,
		cache:          cacheStore,
		harbor:         harborClient,
		execSem:        make(chan struct{}, maxConcurrentExecOps),
		localCfg:       localCfg,
		localDyn:       unaryDyn,
		localCS:        unaryCS,
		streamDyn:      streamDyn,
		streamCS:       streamCS,
		localTransport: localTransport,
		disc:           cfg.Discovery,
	}
	s.guard = newGuardWithMetrics(s.keys.Authenticate, cfg.RateLimit, log, &s.metrics)

	if !cfg.DisableK8sProxy {
		proxy, pErr := k8sproxy.New(&k8sproxy.Options{
			BaseConfig:             localCfg,
			Authenticate:           s.authenticate,
			RequireNamespaceExists: s.requireNamespaceExists,
			LookupExisting: func(_ context.Context, info *k8sproxy.PathInfo) (k8sproxy.ExistingObjectInfo, bool) {
				if info == nil || info.Name == "" {
					return k8sproxy.ExistingObjectInfo{}, false
				}
				gvr := schema.GroupVersionResource{Group: info.Group, Version: info.Version, Resource: info.Resource}
				creator, exists, authoritative := cacheStore.LookupExistingMeta(gvr, info.Namespace, info.Name)
				if !authoritative {
					return k8sproxy.ExistingObjectInfo{}, false
				}
				return k8sproxy.ExistingObjectInfo{Exists: exists, CreatedBy: creator}, true
			},
			EnableImpersonation: cfg.EnableImpersonation,
			ClusterName:         cfg.ClusterName,
			DefaultTimeout:      cfg.DefaultTimeout,
			Log:                 log,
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

func (s *Server) consoleFS() fs.FS {
	if s.cfg.Console != nil {
		return s.cfg.Console
	}
	if s.cfg.ConsoleDir != "" {
		return os.DirFS(s.cfg.ConsoleDir)
	}
	return web.Dist()
}

func (s *Server) isReady() bool {
	if s.shuttingDown.Load() {
		return false
	}
	if !s.started.Load() {
		return true
	}
	return s.initialDiscDone.Load() && (s.cache == nil || s.cache.HasSynced())
}

// Start launches the REST API server (and optional Prometheus metrics server),
// blocking until ctx is cancelled.
func (s *Server) Start(ctx context.Context) error {
	s.started.Store(true)
	handler := s.Handler()

	s.httpSrv = &http.Server{
		Addr:              s.cfg.ListenAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	if s.cfg.MetricsAddr != "" {
		mMux := http.NewServeMux()
		mMux.Handle("/metrics", s.MetricsHandler())
		s.metricsSrv = &http.Server{
			Addr:              s.cfg.MetricsAddr,
			Handler:           mMux,
			ReadHeaderTimeout: 5 * time.Second,
			IdleTimeout:       60 * time.Second,
			MaxHeaderBytes:    1 << 16,
		}
		go func() {
			s.log.Info("apiserver: prometheus metrics listening", "addr", s.cfg.MetricsAddr)
			if err := s.metricsSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				s.log.Error("apiserver: metrics server failed", "err", err)
			}
		}()
	}

	go func() {
		s.refreshLocalVersion(ctx)
		s.syncDiscovery(ctx, true)
		s.initialDiscDone.Store(true)
		s.cache.Start(ctx)

		ticker := time.NewTicker(discoveryTTL)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.syncDiscovery(ctx, false)
			}
		}
	}()

	if s.cfg.KeysFile != "" && s.cfg.KeysReloadInterval >= 0 {
		go s.keys.WatchKeys(ctx, s.cfg.KeysReloadInterval, s.log)
	}

	go func() {
		<-ctx.Done()
		s.shuttingDown.Store(true)
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := s.Shutdown(shutdownCtx); err != nil {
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
	if err := s.httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// Shutdown drains active connections on the main and metrics HTTP servers.
func (s *Server) Shutdown(ctx context.Context) error {
	s.shuttingDown.Store(true)
	var firstErr error
	if s.httpSrv != nil {
		if err := s.httpSrv.Shutdown(ctx); err != nil {
			firstErr = err
		}
	}
	if s.metricsSrv != nil {
		if err := s.metricsSrv.Shutdown(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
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

func (s *Server) refreshLocalVersion(_ context.Context) {
	disc, err := s.discoveryClient()
	if err != nil || disc == nil {
		return
	}
	info, vErr := disc.ServerVersion()
	if vErr != nil || info == nil || info.GitVersion == "" {
		return
	}
	s.localVerMu.Lock()
	s.localVer = info.GitVersion
	s.localVerProbed = true
	s.localVerMu.Unlock()
}
