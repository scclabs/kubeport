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
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/scclabs/kubeport/pkg/tunnel"
	"github.com/scclabs/kubeport/pkg/version"
)

func main() {
	var (
		hubURL      = flag.String("hub-url", envOr("KP_HUB_URL", ""), "kp-hub base URL (https://hub.example.com)")
		tunnelAddr  = flag.String("tunnel-addr", envOr("KP_TUNNEL_ADDR", ""), "optional explicit hub tunnel host:port (defaults to --hub-url host on port 9443)")
		serverName  = flag.String("tls-server-name", envOr("KP_TLS_SERVER_NAME", ""), "TLS ServerName for verifying kp-hub's serving certificate (defaults to --hub-url hostname)")
		clusterName = flag.String("cluster-name", envOr("KP_CLUSTER_NAME", ""), "ManagedCluster name this agent joins as")
		certFile    = flag.String("tls-cert", envOr("KP_TLS_CERT_FILE", "/etc/kubeport/tls/tls.crt"), "client certificate")
		keyFile     = flag.String("tls-key", envOr("KP_TLS_KEY_FILE", "/etc/kubeport/tls/tls.key"), "client key")
		caFile      = flag.String("tls-ca", envOr("KP_TLS_CA_FILE", "/etc/kubeport/tls/ca.crt"), "hub CA bundle")
		kubeconfig  = flag.String("kubeconfig", envOr("KP_SPOKE_KUBECONFIG", ""), "spoke kubeconfig (default: the in-cluster service account)")
		token       = flag.String("bootstrap-token", envOr("KP_BOOTSTRAP_TOKEN", ""), "one-time token from `kpctl cluster join`; exchanges for this cluster's certificate")
		transport   = flag.String("transport", envOr("KP_TRANSPORT", "auto"),
			"tunnel framing: auto (ALPN picks http/2 when the hub offers it), h2 or yamux")
		heartbeatInterval = flag.Duration("heartbeat-interval", 20*time.Second,
			"how often to push a liveness heartbeat over the tunnel (0 disables it)")
		debug = flag.Bool("debug", false, "enable debug logging")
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

	dialTarget := *hubURL
	if *tunnelAddr != "" {
		dialTarget = *tunnelAddr
	}
	tlsServerName := resolveServerName(*hubURL, *serverName)

	tlsCfg, err := agentTLS(*hubURL, *clusterName, tlsServerName, *token, *certFile, *keyFile, *caFile)
	if err != nil {
		log.Error("unable to obtain TLS material", "err", err)
		os.Exit(1)
	}

	spoke, err := spokeClient(*kubeconfig)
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

	// One tunnel carries one HTTP exchange per hub call, whichever framing
	// ALPN negotiated; the handler is the same either way, so a yamux agent
	// and an h2 agent cannot drift into two behaviours.
	backoff := time.Second
	for ctx.Err() == nil {
		t, err := tunnel.DialAndServe(ctx, dialTarget, tunnel.Config{
			ClusterName: *clusterName,
			TLS:         tlsCfg,
			Transport:   *transport,
			// The heartbeat is what lets the hub separate "connected" from
			// "connected and still working"; a yamux fallback simply carries
			// none, and the hub treats that framing's connection as liveness.
			HeartbeatInterval: *heartbeatInterval,
			AgentVersion:      version.Version,
			AgentCommit:       version.Commit,
			Logger:            log,
		}, spoke.forward)
		if err != nil {
			log.Warn("tunnel dial failed, retrying", "err", err, "backoff", backoff.String())
			if !sleep(ctx, backoff) {
				return
			}
			backoff = nextBackoff(backoff)
			continue
		}
		backoff = time.Second
		log.Info("tunnel established", "hub", dialTarget, "cluster", *clusterName,
			"version", version.Version)

		// Block until the connection ends: Done closes on a dropped tunnel,
		// ctx on a signal. Either way the loop redials above.
		select {
		case <-t.Done():
		case <-ctx.Done():
		}
		log.Warn("tunnel lost, reconnecting")
		_ = t.Close()
	}
}

// resolveServerName returns the TLS ServerName used to verify kp-hub's serving
// certificate: an explicit override if set, otherwise the hub URL's hostname.
func resolveServerName(hubURL, override string) string {
	if override != "" {
		return override
	}
	if u, err := url.Parse(hubURL); err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	return ""
}

// agentTLS resolves the agent's mutual-TLS configuration.
//
// A bootstrap token is the normal path: the chart hands the agent a one-time
// token, this process generates its own key, and the hub signs the CSR. The
// static file path is kept for operators who provision certificates
// themselves, and it is also the fallback when a token has already been used —
// a restarted pod must not need a new token, so an enrollment failure with
// files present is logged rather than fatal.
func agentTLS(hubURL, cluster, serverName, token, certFile, keyFile, caFile string) (*tls.Config, error) {
	if token != "" {
		cert, caPEM, err := tunnel.Enroll(hubURL, token, cluster)
		if err == nil {
			return tunnel.TLSConfigFromEnrollment(&cert, caPEM, serverName)
		}
		if _, statErr := os.Stat(certFile); statErr != nil {
			return nil, err
		}
		slog.Warn("bootstrap token could not be redeemed; falling back to the installed certificate",
			"err", err)
	}
	return tunnel.TLSConfigFromFiles(certFile, keyFile, caFile, serverName)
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
	resp, err := s.client.Do(out)
	if err != nil {
		// Report the failure as a Kubernetes Status, not the hub's own error
		// shape: the caller that receives it is a client-go client, which
		// decodes only a Status. Anything else reaches the operator as the
		// literal string "unknown" — the transport error is lost at exactly
		// the moment it is the only thing worth knowing.
		status := metav1.Status{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"},
			Status:   metav1.StatusFailure,
			Code:     http.StatusBadGateway,
			Reason:   metav1.StatusReasonInternalError,
			Message:  "spoke " + s.host + " unreachable from the cluster agent: " + err.Error(),
		}
		body, merr := json.Marshal(status)
		if merr != nil {
			return nil, err
		}
		// A synthetic response must be framed on its own. The tunnel writes it
		// with Response.Write, which emits HTTP/0.0 and no length when Proto is
		// unset and the body's length is unknown — a message that only parses
		// because the stream is closed immediately after. Setting the version
		// and the length makes the response self-terminating, so a reader that
		// waits for a terminator, or a stream kept open for the next exchange,
		// still sees one whole response.
		return &http.Response{
			Status:        "502 Bad Gateway",
			StatusCode:    http.StatusBadGateway,
			Proto:         "HTTP/1.1",
			ProtoMajor:    1,
			ProtoMinor:    1,
			Header:        http.Header{"Content-Type": []string{"application/json"}},
			Body:          io.NopCloser(bytes.NewReader(body)),
			ContentLength: int64(len(body)),
			Request:       out,
		}, nil
	}
	return resp, nil
}

// spokeClient builds the transport the agent uses toward its APIServer.
//
// A kubeconfig, not a bare URL, because the transport needs three things and a
// URL supplies one: the server address, the CA that signed its certificate,
// and the credential that authorizes the forwarded request. An agent started
// with only a URL forwards every request as system:anonymous, and the spoke
// rejects the impersonation header before the caller's own RBAC is reached.
func spokeClient(kubeconfig string) (*spoke, error) {
	// Explicit kubeconfig first: when one is given it is the answer, and
	// asking for the in-cluster config first would log a failure that is not
	// one for the ordinary case of running the agent outside the cluster.
	build := func() (*rest.Config, error) {
		if kubeconfig != "" {
			return clientcmd.BuildConfigFromFlags("", kubeconfig)
		}
		return rest.InClusterConfig()
	}
	cfg, err := build()
	if err != nil {
		return nil, err
	}
	// A kubeconfig supplies an address, the CA and the credential — but only
	// the first is mandatory to parse, so a server-only kubeconfig yields a
	// working transport that authenticates as nobody. The agent would start,
	// report its tunnel established, and then fail every forwarded request at
	// the spoke with an error about impersonation, sending the operator to look
	// at RBAC when the credential was never there. Refuse at startup instead,
	// where the message can name the real cause.
	if err := rest.LoadTLSFiles(cfg); err != nil {
		return nil, err
	}
	if !hasCredential(cfg) {
		return nil, fmt.Errorf("agent: the config for %s carries no client credential "+
			"(no token, certificate or basic auth); forwarded requests would reach the spoke "+
			"as system:anonymous", cfg.Host)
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

// hasCredential reports whether cfg would authenticate to the spoke at all.
//
// rest.TransportFor installs a bearer round-tripper only when the config has a
// token or basic auth, and the TLS client certificate (if any) comes from
// CertFile/CertData. A config with none of these is not an error to client-go;
// it simply produces an anonymous client.
func hasCredential(cfg *rest.Config) bool {
	return cfg.BearerToken != "" ||
		cfg.BearerTokenFile != "" ||
		cfg.CertFile != "" ||
		len(cfg.CertData) > 0 ||
		(cfg.Username != "" && cfg.Password != "") ||
		cfg.ExecProvider != nil ||
		cfg.AuthProvider != nil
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
