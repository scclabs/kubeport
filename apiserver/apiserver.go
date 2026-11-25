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
// gateway, Ed25519 STS token issuer, in-memory capacity cache, and embedded
// web console host.
//
// Two rules shape the design:
//
//   - External callers talk exclusively to kp-apiserver over REST (never
//     directly to the Kubernetes API server or operators). Writes execute
//     directly against the local cluster under per-caller RBAC impersonation.
//   - The API server never holds a workload module's business logic. It
//     translates REST requests into declarative CRDs; the cluster reconcilers
//     decide what happens. That is why `apiserver/` imports `apis/`, `pkg/`
//     and nothing else.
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

	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/auth"
	"github.com/scclabs/kubeport/apiserver/inventory"
	"github.com/scclabs/kubeport/apiserver/server"
	"github.com/scclabs/kubeport/apiserver/sts"
	"github.com/scclabs/kubeport/pkg/identity"
)

const defaultClusterName = "local"

// Config configures the stateless single-cluster kp-apiserver process.
type Config struct {
	// ListenAddr is the API/console listen address.
	ListenAddr string
	// ConsoleDir points at the built web/ assets; empty uses the embedded bundle.
	ConsoleDir string
	// DisableConsole disables serving the web console (including the embedded
	// bundle), exposing only the REST API.
	DisableConsole bool
	// DefaultTimeout bounds a single upstream request with no deadline of
	// its own.
	DefaultTimeout time.Duration
	// KeysFile is the API key store. Empty with AllowAnonymous=false rejects
	// every request, which is the safe default for a public endpoint.
	KeysFile string
	// AccountsFile holds password logins ("user@org"). Empty disables
	// /api/v1/auth/login while leaving API keys working.
	AccountsFile string
	// AllowAnonymous admits requests without a token. Appropriate only on a
	// private network or behind an authenticating ingress.
	AllowAnonymous bool
	// OIDC configures console single sign-on. Nil disables it; API keys and
	// password logins keep working.
	OIDC *auth.OIDCOptions
	// ConsoleURL is where a finished SSO login lands, normally the API server's
	// external URL.
	ConsoleURL string
	// STSSigningKey is a PKCS#8 Ed25519 private key PEM for data-plane STS
	// JWT issuance and stateless session signing. Empty generates an ephemeral
	// key pair at start-up.
	STSSigningKey []byte
	// ClusterName is the logical cluster identifier advertised by the gateway.
	// Empty defaults to "local".
	ClusterName string
	// ClusterDisplayName is the human-readable cluster name shown by the console.
	// Empty falls back to ClusterName.
	ClusterDisplayName string
	// ClusterRegion is an optional region label reported by the gateway.
	ClusterRegion string
	// LocalConfig is the Kubernetes REST config of the single cluster served
	// by this gateway. Required.
	LocalConfig *rest.Config
	// StateNamespace is the Kubernetes namespace where kp-apiserver persists
	// cluster-backed state Secrets (such as managed users). Defaults to
	// "kubeport-system".
	StateNamespace string
	// BrandName overrides the platform brand name reported by /v1/version.
	// Empty defaults to "kubeport".
	BrandName string
	// CLIBinary overrides the CLI command name referenced in API error hints.
	// Empty defaults to "kpctl".
	CLIBinary string
	// PricingFeedURL optionally points at an internal/enterprise JSON feed used by
	// POST /v1/pricing?action=sync ahead of public cloud market channels.
	PricingFeedURL string
}

// Server is the running single-cluster REST API gateway and web-console host.
type Server struct {
	cfg      Config
	log      *slog.Logger
	keys     *auth.Store
	sts      *sts.Issuer
	idem     *idempotencyCache
	loginLim *loginRateLimiter
	users    *userStore
	prices   *specPriceStore
	market   *marketPricingClient

	// localCfg is the cloned base REST config; every user request layers
	// Impersonate-User/Group on top of a copy.
	localCfg *rest.Config
	// localDyn overrides the dynamic client built from localCfg. Tests use it
	// to point the non-impersonated control-plane reads and writes at a fake.
	localDyn       dynamic.Interface
	transportMu    sync.Mutex
	localTR        http.RoundTripper
	localVerMu     sync.RWMutex
	localVer       string
	localVerProbed bool

	// inv is the in-memory inventory cache for ResourcePools and InstanceTypes.
	invMu  sync.Mutex
	inv    *inventory.Cache
	invGen map[string]uint64
}

// New wires the stateless single-cluster API server against cfg.LocalConfig.
//
// Config is passed by value so callers build it in one literal and cannot
// mutate a running server's configuration afterwards; the size is irrelevant at
// process start.
func New(cfg Config, log *slog.Logger) (*Server, error) { //nolint:gocritic // see above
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

	var users *userStore
	if k8sClient, err := kubernetes.NewForConfig(localCfg); err == nil {
		users = newUserStoreWithK8s(k8sClient, cfg.StateNamespace, log)
	} else {
		users = newUserStore()
	}
	prices := newSpecPriceStore()

	// Fail closed: apiserver/auth refuses to build without a key store unless
	// the operator said --allow-anonymous out loud.
	keys, err := auth.New(&auth.Options{
		KeysFile:           cfg.KeysFile,
		AccountsFile:       cfg.AccountsFile,
		SessionSigningKey:  string(cfg.STSSigningKey),
		AllowAnonymous:     cfg.AllowAnonymous,
		OIDC:               cfg.OIDC,
		AccountLookup:      users.lookupAccount,
		HasDynamicAccounts: users.hasAny,
	})
	if err != nil {
		return nil, err
	}

	stsIssuer, err := sts.NewIssuer(cfg.ConsoleURL, cfg.STSSigningKey)
	if err != nil {
		return nil, err
	}

	return &Server{
		cfg:      cfg,
		log:      log,
		keys:     keys,
		sts:      stsIssuer,
		idem:     newIdempotencyCache(),
		loginLim: newLoginRateLimiter(defaultLoginRateLimit, defaultLoginRateWindow),
		users:    users,
		prices:   prices,
		market:   newMarketPricingClient(cfg.PricingFeedURL),
		localCfg: localCfg,
		inv:      inventory.New(),
		invGen:   map[string]uint64{},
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

// authenticate resolves the caller's principal from the Authorization header,
// enforcing live managed-user disabled/role state and workspace membership.
func (s *Server) authenticate(r *http.Request) (*identity.Principal, error) {
	if cached, ok := authPrincipalFromContext(r.Context()); ok {
		return cached, nil
	}
	p, err := s.keys.Authenticate(r)
	if err != nil {
		return nil, err
	}
	if s.users != nil && p != nil {
		var rec *UserRecord
		if u, ok := s.users.get(p.QualifiedUser()); ok && u != nil {
			rec = u
		} else if p.KeyID == "" && !strings.Contains(p.User, "@") {
			if u, ok := s.users.get(p.User); ok && u != nil {
				rec = u
			}
		}
		if rec != nil {
			if rec.Disabled {
				return nil, auth.ErrAccountDisabled
			}
			cp := *p
			cp.Groups = deriveUserGroups(rec.Role, rec.Groups)
			// Managed user workspace access is governed solely by live Workspace.spec.members.
			cp.Workspaces = nil
			p = &cp
		}
	}
	return s.enrichPrincipalWorkspaces(r.Context(), p), nil
}

// Start launches the REST API server and inventory cache, blocking until ctx is cancelled.
func (s *Server) Start(ctx context.Context) error {
	gateway := server.New(s.Routes(), s.log)

	s.watchCluster(s.cfg.ClusterName, s.localCfg)
	go s.refreshLocalVersion(ctx)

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

// Close stops the inventory cache.
func (s *Server) Close() error {
	if s.inv != nil {
		s.inv.Close()
	}
	return nil
}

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

// remote is the decided route to the local cluster.
type remote struct {
	cluster string
	config  *rest.Config
}

// dial resolves the route to the local cluster, returning 404 if a different
// cluster name was requested.
func (s *Server) dial(_ context.Context, cluster string) (*remote, error) {
	return s.localRemote(cluster)
}

// localRemote returns the route to the single local cluster, or 404 if the
// caller explicitly addressed another cluster name.
func (s *Server) localRemote(cluster string) (*remote, error) {
	if cluster != "" && cluster != s.cfg.ClusterName {
		return nil, api.NotFound(
			fmt.Sprintf("cluster %q not found", cluster),
			fmt.Sprintf("this gateway serves cluster %q", s.cfg.ClusterName),
		)
	}
	return &remote{cluster: s.cfg.ClusterName, config: s.localCfg}, nil
}

// localClusterItem synthesizes the single ListItem describing this cluster.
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
	var version string
	if err == nil {
		if info, vErr := cs.ServerVersion(); vErr == nil && info != nil {
			version = info.GitVersion
		}
	}

	s.localVerMu.Lock()
	if version != "" {
		s.localVer = version
	}
	s.localVerProbed = true
	s.localVerMu.Unlock()
}
