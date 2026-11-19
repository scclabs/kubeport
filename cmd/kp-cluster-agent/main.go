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

// kp-cluster-agent runs inside every compute cluster and holds the outbound
// mTLS reverse tunnel to kp-hub, so the spoke needs no inbound port.
//
// The agent is intentionally dull: it authenticates to kp-hub, then answers
// each tunneled request by forwarding it to the local APIServer. It decides
// nothing. Every authorization question belongs to the spoke's APIServer,
// which evaluates the impersonated identity the hub supplies against RBAC.
package main

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"time"

	"k8s.io/client-go/rest"

	"github.com/scclabs/kubeport/pkg/tunnel"
	"github.com/scclabs/kubeport/pkg/version"
)

func main() {
	var (
		hubURL      = flag.String("hub-url", envOr("KP_HUB_URL", ""), "kp-hub base URL (https://hub.example.com)")
		clusterName = flag.String("cluster-name", envOr("KP_CLUSTER_NAME", ""), "ManagedCluster name this agent joins as")
		certFile    = flag.String("tls-cert", envOr("KP_TLS_CERT_FILE", "/etc/kubeport/tls/tls.crt"), "client certificate")
		keyFile     = flag.String("tls-key", envOr("KP_TLS_KEY_FILE", "/etc/kubeport/tls/tls.key"), "client key")
		caFile      = flag.String("tls-ca", envOr("KP_TLS_CA_FILE", "/etc/kubeport/tls/ca.crt"), "hub CA bundle")
		apiServer   = flag.String("apiserver", envOr("KP_APISERVER_URL", ""), "spoke API server URL (default: in-cluster config)")
		token       = flag.String("bootstrap-token", envOr("KP_BOOTSTRAP_TOKEN", ""), "one-time token from `kpctl cluster join`; exchanges for this cluster's certificate")
		debug       = flag.Bool("debug", false, "enable debug logging")
	)
	flag.Parse()

	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	if *hubURL == "" || *clusterName == "" {
		log.Error("both --hub-url and --cluster-name are required")
		os.Exit(2)
	}

	tlsCfg, err := agentTLS(*hubURL, *clusterName, *token, *certFile, *keyFile, *caFile)
	if err != nil {
		log.Error("unable to obtain TLS material", "err", err)
		os.Exit(1)
	}

	spoke, err := spokeClient(*apiServer)
	if err != nil {
		log.Error("unable to build the spoke API client", "err", err)
		os.Exit(1)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-signals()
		cancel()
	}()

	backoff := time.Second
	for ctx.Err() == nil {
		t, err := tunnel.Dial(ctx, *hubURL, tunnel.Config{ClusterName: *clusterName, TLS: tlsCfg})
		if err != nil {
			log.Warn("tunnel dial failed, retrying", "err", err, "backoff", backoff.String())
			if !sleep(ctx, backoff) {
				return
			}
			backoff = nextBackoff(backoff)
			continue
		}
		backoff = time.Second
		log.Info("tunnel established", "hub", *hubURL, "cluster", *clusterName, "version", version.Version)

		handler := func(ctx context.Context, conn net.Conn) {
			tunnel.ServeConn(ctx, conn, spoke.forward)
		}
		t.Serve(ctx, handler)

		log.Warn("tunnel lost, reconnecting")
		_ = t.Close()
	}
}

// agentTLS resolves the agent's mutual-TLS configuration.
//
// A bootstrap token is the normal path: the chart hands the agent a one-time
// token, this process generates its own key, and the hub signs the CSR. The
// static file path is kept for operators who provision certificates
// themselves, and it is also the fallback when a token has already been used —
// a restarted pod must not need a new token, so an enrollment failure with
// files present is logged rather than fatal.
func agentTLS(hubURL, cluster, token, certFile, keyFile, caFile string) (*tls.Config, error) {
	if token != "" {
		cert, caPEM, err := tunnel.Enroll(hubURL, token, cluster)
		if err == nil {
			return tunnel.TLSConfigFromEnrollment(&cert, caPEM, cluster)
		}
		if _, statErr := os.Stat(certFile); statErr != nil {
			return nil, err
		}
		slog.Warn("bootstrap token could not be redeemed; falling back to the installed certificate",
			"err", err)
	}
	return tunnel.TLSConfigFromFiles(certFile, keyFile, caFile, cluster)
}

// spoke is the transport toward the local APIServer plus its resolved address.
type spoke struct {
	client *http.Client
	host   string
	scheme string
}

// forward relays one tunnelled request to the local API server.
//
// The Host is rewritten because the hub only knows a placeholder: the agent,
// not the hub, knows where its own APIServer lives. Authorization is left
// untouched — the impersonation headers are the whole point.
func (s *spoke) forward(req *http.Request) (*http.Response, error) {
	out := req.Clone(req.Context())
	out.RequestURI = ""
	out.URL.Host = s.host
	out.URL.Scheme = s.scheme
	out.Host = s.host
	if out.URL.Path == "" {
		out.URL.Path = "/"
	}
	out.Close = true
	return s.client.Do(out)
}

// spokeClient builds the transport the agent uses toward its APIServer.
func spokeClient(apiServer string) (*spoke, error) {
	cfg, err := rest.InClusterConfig()
	if err != nil {
		// An out-of-cluster agent still works as long as it names its server;
		// this is how the agent is exercised against a dev cluster.
		if apiServer == "" {
			return nil, err
		}
		cfg = &rest.Config{Host: apiServer}
	}
	if apiServer != "" {
		cfg.Host = apiServer
	}
	if err := rest.LoadTLSFiles(cfg); err != nil {
		return nil, err
	}
	cfg.QPS = 100
	cfg.Burst = 200

	u, err := url.Parse(cfg.Host)
	if err != nil {
		return nil, fmt.Errorf("agent: parse apiserver %q: %w", cfg.Host, err)
	}
	tr, err := rest.TransportFor(cfg)
	if err != nil {
		return nil, err
	}
	return &spoke{
		client: &http.Client{Transport: tr}, // no client timeout: watches are long
		host:   u.Host,
		scheme: u.Scheme,
	}, nil
}

func nextBackoff(d time.Duration) time.Duration {
	if d >= 30*time.Second {
		return 30 * time.Second
	}
	return d * 2
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

func envOr(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}
