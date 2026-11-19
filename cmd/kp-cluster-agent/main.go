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
// mTLS reverse tunnel to kp-hub so the spoke needs no inbound port.
package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"time"

	"github.com/scclabs/kubeport/pkg/tunnel"
)

func main() {
	var (
		hubURL      = flag.String("hub-url", envOr("KP_HUB_URL", ""), "kp-hub base URL (https://hub.example.com)")
		clusterName = flag.String("cluster-name", envOr("KP_CLUSTER_NAME", ""), "ManagedCluster name this agent joins as")
		certFile    = flag.String("tls-cert", envOr("KP_TLS_CERT_FILE", "/etc/kubeport/tls/tls.crt"), "client certificate")
		keyFile     = flag.String("tls-key", envOr("KP_TLS_KEY_FILE", "/etc/kubeport/tls/tls.key"), "client key")
		caFile      = flag.String("tls-ca", envOr("KP_TLS_CA_FILE", "/etc/kubeport/tls/ca.crt"), "hub CA bundle")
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

	tlsCfg, err := tunnel.TLSConfigFromFiles(*certFile, *keyFile, *caFile, *clusterName)
	if err != nil {
		log.Error("unable to load TLS material", "err", err)
		os.Exit(1)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-signalContext().Done()
		cancel()
	}()

	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		t, err := tunnel.Dial(ctx, *hubURL, tunnel.Config{ClusterName: *clusterName, TLS: tlsCfg})
		if err != nil {
			log.Warn("tunnel dial failed, retrying", "err", err, "backoff", backoff)
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < 30*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = time.Second
		log.Info("tunnel established", "hub", *hubURL, "cluster", *clusterName)
		<-t.Done()
		log.Warn("tunnel lost, reconnecting")
	}
}

func signalContext() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-signals()
		cancel()
	}()
	return ctx
}

func envOr(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}
