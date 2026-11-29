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
	"sync"
	"time"

	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/auth"
	"github.com/scclabs/kubeport/apiserver/server"
	"github.com/scclabs/kubeport/apiserver/sts"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
	"github.com/scclabs/kubeport/pkg/schema"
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
	// AllowRawPods permits POST/PATCH/DELETE on core/v1 Pods (default false).
	// Reads, :logs, and :exec on Pods are always enabled.
	AllowRawPods bool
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
	// Catalog optionally pre-seeds the addressable Kubernetes kinds (defaults to CoreKinds).
	Catalog *kinds.Catalog
	// Schemas optionally pre-seeds OpenAPI/kpctl schemas (defaults to CoreSchemas).
	Schemas *schema.Catalog
	// Discovery optionally overrides Kubernetes API discovery (for tests).
	Discovery discovery.DiscoveryInterface
}

// Server is the running single-cluster REST API gateway and inspector host.
type Server struct {
	cfg     Config
	log     *slog.Logger
	keys    *auth.Store
	sts     *sts.Issuer
	idem    *idempotencyCache
	kinds   *kinds.Catalog
	schemas *schema.Catalog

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
	schemaCat := cfg.Schemas
	if schemaCat == nil {
		schemaCat = schema.NewCatalog()
	}

	return &Server{
		cfg:      cfg,
		log:      log,
		keys:     keys,
		sts:      stsIssuer,
		idem:     newIdempotencyCache(),
		kinds:    kindCat,
		schemas:  schemaCat,
		localCfg: localCfg,
		disc:     cfg.Discovery,
	}, nil
}

type authCtxKey struct{}

func withAuthPrincipal(ctx context.Context, p *identity.Principal) context.Context {
	return context.WithValue(ctx, authCtxKey{}, p)
}

func authPrincipalFromContext(ctx context.Context) (*identity.Principal, bool) {
	p, ok := ctx.Value(authCtxKey{}).(*identity.Principal)
	return p, ok && p != nil
}

func (s *Server) authenticate(r *http.Request) (*identity.Principal, error) {
	if cached, ok := authPrincipalFromContext(r.Context()); ok {
		return cached, nil
	}
	return s.keys.Authenticate(r)
}

// Start launches the REST API server, blocking until ctx is cancelled.
func (s *Server) Start(ctx context.Context) error {
	gateway := server.New(s.Routes(), s.log)

	go func() {
		s.refreshLocalVersion(ctx)
		s.syncDiscovery(ctx, false)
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
