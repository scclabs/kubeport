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

// Package apiserver implements KubePort's stateless single-cluster REST API
// gateway, dynamic CRD/OpenAPI discovery, Ed25519 STS token issuer, and embedded
// Cluster & OpenAPI 3.1 Inspector.
package apiserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/auth"
	"github.com/scclabs/kubeport/apiserver/cache"
	"github.com/scclabs/kubeport/apiserver/deprecation"
	"github.com/scclabs/kubeport/apiserver/handlers"
	"github.com/scclabs/kubeport/apiserver/k8sproxy"
	"github.com/scclabs/kubeport/apiserver/reconciler"
	"github.com/scclabs/kubeport/apiserver/server"
	"github.com/scclabs/kubeport/apiserver/ssa"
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
	// ConsoleDir points at the built web/ assets; empty uses the embedded bundle.
	ConsoleDir string
	// InspectorFile points at an inspector.html file on disk for dev live-reload.
	InspectorFile string
	// DisableConsole disables serving the web console (including the embedded bundle).
	DisableConsole bool
	// DefaultTimeout bounds a single upstream request with no deadline of its own.
	DefaultTimeout time.Duration
	// KeysFile is the API key store. Empty with AllowAnonymous=false and no
	// TrustedJWKSURL rejects every request.
	KeysFile string
	// AllowAnonymous admits requests without a token (private networks only).
	AllowAnonymous bool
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
	// EnableImpersonation forwards Impersonate-User/Group for namespace-restricted principals.
	EnableImpersonation bool
	// EnableK8sProxy exposes the whitelisted native Kubernetes resource
	// passthrough at /v1/k8s/... (decision D1=B). Off by default.
	EnableK8sProxy bool
	// SystemNamespace holds cluster-wide platform ConfigMaps and leader-election Leases.
	SystemNamespace string
	// LeaderElect enables Lease leader election for background projection self-healing.
	LeaderElect bool
	// DeprecationSunset is advertised in the Sunset header on the domain write
	// endpoints being retired (plan D4). Zero omits the header, which is the
	// right setting until the zero-write window has been observed.
	DeprecationSunset time.Time
	// DefaultStorageClass overrides the default block StorageClass for DevBoxes/Volumes.
	DefaultStorageClass string
	// SharedStorageClass overrides the shared ReadWriteMany StorageClass.
	SharedStorageClass string
	// DefaultRegistry overrides the default OCI registry prefix for ImageBuilds/DevBoxCommits.
	DefaultRegistry string
	// DevBoxSSHGateway publishes DevBoxes on "<namespace>/<name>" (empty
	// auto-detects the first installed SSHGateway).
	DevBoxSSHGateway string
	// DevBoxHTTPEnabled projects Gateway API HTTPRoute/GRPCRoute companions for
	// DevBox custom ports (nil means enabled).
	DevBoxHTTPEnabled *bool
	// DevBoxHTTPParentRef is the Gateway API parent gateway "<namespace>/<name>".
	DevBoxHTTPParentRef string
	// DevBoxHTTPSectionName restricts the parent Gateway listener.
	DevBoxHTTPSectionName string
	// DevBoxDomain is the public DNS suffix for DevBox HTTP endpoints (empty
	// uses the platform gateway or ingress domain).
	DevBoxDomain string
	// DevBoxScheme is the URL scheme used in synthesized DevBox endpoints
	// (http or https; empty means https).
	DevBoxScheme string
	// DevBoxPublicHTTPSPort is the external port used in synthesized URLs
	// (0 uses the platform gateway port, then the ingress port, then 443/80).
	DevBoxPublicHTTPSPort int
	// DevBoxRootDiskStorageClass is the default StorageClass for DevBox root
	// disks (empty falls back to the cluster default StorageClass).
	DevBoxRootDiskStorageClass string
	// DevBoxDefaultRootDiskSize is the default root disk size when the request
	// omits it and the InstanceType has no system disk (empty uses 50Gi).
	DevBoxDefaultRootDiskSize string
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
	reconciler *reconciler.Reconciler
	handlers   *handlers.Handler
	condemned  *deprecation.Registry
	k8sProxy   http.HandlerFunc

	localCfg       *rest.Config
	localDyn       dynamic.Interface
	localVerMu     sync.RWMutex
	localVer       string
	localVerProbed bool

	discMu       sync.Mutex
	disc         discovery.DiscoveryInterface
	discSyncedAt time.Time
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

	keys, err := auth.New(&auth.Options{
		KeysFile:         cfg.KeysFile,
		AllowAnonymous:   cfg.AllowAnonymous,
		TrustedJWKSURL:   cfg.TrustedJWKSURL,
		TrustedJWTIssuer: cfg.TrustedJWTIssuer,
	})
	if err != nil {
		return nil, err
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
	switch strings.ToLower(strings.TrimSpace(cfg.DevBoxScheme)) {
	case "", "https", "http":
	default:
		return nil, fmt.Errorf("apiserver: DevBoxScheme must be http or https, got %q", cfg.DevBoxScheme)
	}
	if size := strings.TrimSpace(cfg.DevBoxDefaultRootDiskSize); size != "" {
		if _, err := resource.ParseQuantity(size); err != nil {
			return nil, fmt.Errorf("apiserver: DevBoxDefaultRootDiskSize %q is not a valid quantity: %w", size, err)
		}
	}
	for _, ref := range []struct {
		flag  string
		value string
	}{
		{"--devbox-ssh-gateway", cfg.DevBoxSSHGateway},
		{"--devbox-http-parent-ref", cfg.DevBoxHTTPParentRef},
	} {
		if strings.TrimSpace(ref.value) != "" && !validNamespacedRef(ref.value) {
			return nil, fmt.Errorf("apiserver: %s must be <namespace>/<name>, got %q", ref.flag, ref.value)
		}
	}
	if cfg.DevBoxPublicHTTPSPort < 0 || cfg.DevBoxPublicHTTPSPort > 65535 {
		return nil, fmt.Errorf("apiserver: DevBoxPublicHTTPSPort %d is out of range", cfg.DevBoxPublicHTTPSPort)
	}

	dynClient, _ := dynamic.NewForConfig(localCfg)
	csClient, _ := kubernetes.NewForConfig(localCfg)

	cacheStore := cache.NewStore(&cache.StoreConfig{
		ClusterName:                cfg.ClusterName,
		SystemNamespace:            cfg.SystemNamespace,
		DefaultStorageCls:          cfg.DefaultStorageClass,
		SharedStorageCls:           cfg.SharedStorageClass,
		DefaultRegistry:            cfg.DefaultRegistry,
		DevBoxSSHGateway:           cfg.DevBoxSSHGateway,
		DevBoxHTTPEnabled:          cfg.DevBoxHTTPEnabled,
		DevBoxHTTPParentRef:        cfg.DevBoxHTTPParentRef,
		DevBoxHTTPSectionName:      cfg.DevBoxHTTPSectionName,
		DevBoxDomain:               cfg.DevBoxDomain,
		DevBoxScheme:               cfg.DevBoxScheme,
		DevBoxPublicHTTPSPort:      cfg.DevBoxPublicHTTPSPort,
		DevBoxRootDiskStorageClass: cfg.DevBoxRootDiskStorageClass,
		DevBoxDefaultRootDiskSize:  cfg.DevBoxDefaultRootDiskSize,
		EnableVolTrash:             cfg.EnableVolTrash,
		Kinds:                      kindCat,
		Dynamic:                    dynClient,
		Clientset:                  csClient,
		Log:                        log,
	})

	rec := reconciler.New(&reconciler.Config{
		Cache:           cacheStore,
		SSA:             ssa.NewExecutor(dynClient),
		Clientset:       csClient,
		SystemNamespace: cfg.SystemNamespace,
		LeaderElect:     cfg.LeaderElect,
		Log:             log,
	})

	s := &Server{
		cfg: cfg,
		log: log,
		condemned: deprecation.New(deprecation.Options{
			Sunset: cfg.DeprecationSunset,
			Logger: log,
		}),
		keys:       keys,
		sts:        stsIssuer,
		kinds:      kindCat,
		cache:      cacheStore,
		reconciler: rec,
		localCfg:   localCfg,
		localDyn:   dynClient,
		disc:       cfg.Discovery,
	}
	s.handlers = handlers.New(&handlers.Deps{
		ClusterName:  cfg.ClusterName,
		CLIBinary:    cfg.CLIBinary,
		Cache:        cacheStore,
		STS:          stsIssuer,
		Reconciler:   rec,
		Log:          log,
		Authenticate: s.authenticate,
		RequireNamespaceExists: func(ctx context.Context, cluster, ns string) error {
			return s.requireNamespaceExists(ctx, cluster, ns)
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
	rec.RegisterHook(s.handlers.ReconcileExtras)
	if cfg.EnableK8sProxy {
		proxy, pErr := k8sproxy.New(&k8sproxy.Options{
			BaseConfig:          localCfg,
			Authenticate:        s.authenticate,
			EnableImpersonation: cfg.EnableImpersonation,
			ClusterName:         cfg.ClusterName,
			DefaultTimeout:      cfg.DefaultTimeout,
			Log:                 log,
		})
		if pErr != nil {
			return nil, pErr
		}
		s.k8sProxy = proxy.ServeHTTP
	}
	return s, nil
}

func (s *Server) authenticate(r *http.Request) (*identity.Principal, error) {
	return s.keys.Authenticate(r)
}

// Start launches the REST API server, blocking until ctx is cancelled.
func (s *Server) Start(ctx context.Context) error {
	gateway := server.New(s.Routes(), s.log)

	go func() {
		s.refreshLocalVersion(ctx)
		s.syncDiscovery(ctx, false)
		s.cache.Start(ctx)
		if s.reconciler != nil {
			s.reconciler.Run(ctx)
		}
	}()

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := gateway.Shutdown(shutdownCtx); err != nil {
			s.log.Error("apiserver: shutdown", "err", err)
		}
	}()

	s.log.Info("apiserver: listening", "cluster", s.cfg.ClusterName, "addr", s.cfg.ListenAddr, "console", !s.cfg.DisableConsole)
	return gateway.Serve(s.cfg.ListenAddr)
}

// Close releases server resources.
func (s *Server) Close() error { return nil }

// STS exposes the API server's Ed25519 STS token issuer.
func (s *Server) STS() *sts.Issuer { return s.sts }

// Log exposes the structured logger.
func (s *Server) Log() *slog.Logger { return s.log }

// ReconcileNamespaceOnce runs one synchronous background projection pass for ns.
func (s *Server) ReconcileNamespaceOnce(ctx context.Context, ns string) error {
	if s.reconciler == nil {
		return nil
	}
	return s.reconciler.ReconcileNamespace(ctx, ns)
}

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

type remote struct {
	cluster string
	config  *rest.Config
}

func (s *Server) dial(_ context.Context, cluster string) (*remote, error) {
	return s.localRemote(cluster)
}

func (s *Server) localRemote(cluster string) (*remote, error) {
	if cluster != "" && cluster != s.cfg.ClusterName {
		return nil, api.NotFound(
			fmt.Sprintf("cluster %q not found", cluster),
			fmt.Sprintf("this gateway serves cluster %q", s.cfg.ClusterName),
		)
	}
	return &remote{cluster: s.cfg.ClusterName, config: s.localCfg}, nil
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

func validNamespacedRef(ref string) bool {
	ns, name, ok := strings.Cut(strings.TrimSpace(ref), "/")
	return ok && strings.TrimSpace(ns) != "" && strings.TrimSpace(name) != ""
}
