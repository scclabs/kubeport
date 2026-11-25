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

package sshacl

import (
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"strings"
	"testing"
)

func TestEnforcerSharedAndDedicated(t *testing.T) {
	sharedJSON := []byte(`{
		"tenancyMode": "Shared",
		"proxyProtocol": false,
		"workspaces": {
			"team-a": {
				"allowCIDRs": ["203.0.113.0/24"],
				"denyCIDRs": ["203.0.113.99/32"]
			}
		},
		"routes": {
			"team-a/dev-1": {
				"allowCIDRs": ["203.0.113.10/32"],
				"denyCIDRs": ["203.0.113.99/32"]
			}
		}
	}`)
	enf, err := NewEnforcer(sharedJSON)
	if err != nil {
		t.Fatalf("NewEnforcer: %v", err)
	}

	// Shared gateway allows TCP handshake, then gates per workspace/route.
	if !enf.AllowConnection(netip.MustParseAddr("198.51.100.1")) {
		t.Fatalf("shared gateway should defer TCP gating to target resolution")
	}
	if !enf.AllowTarget(netip.MustParseAddr("203.0.113.10"), "team-a", "team-a/dev-1") {
		t.Fatalf("expected allowed route client IP to pass")
	}
	if enf.AllowTarget(netip.MustParseAddr("203.0.113.11"), "team-a", "team-a/dev-1") {
		t.Fatalf("expected non-matching route client IP to be rejected")
	}
	if !enf.AllowTarget(netip.MustParseAddr("203.0.113.11"), "team-a", "team-a/dev-other") {
		t.Fatalf("expected fallback to workspace allowlist for route without override")
	}
	if enf.AllowTarget(netip.MustParseAddr("203.0.113.99"), "team-a", "team-a/dev-other") {
		t.Fatalf("expected deny CIDR to override workspace allowlist")
	}

	// Hot reload into Dedicated mode enforces immediately at AllowConnection.
	dedicatedJSON := []byte(`{
		"tenancyMode": "Dedicated",
		"workspace": "team-a",
		"proxyProtocol": true,
		"workspaces": {
			"team-a": {
				"allowCIDRs": ["10.10.0.0/16"]
			}
		}
	}`)
	if err := enf.Reload(dedicatedJSON); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if !enf.ProxyProtocol() {
		t.Fatalf("expected proxyProtocol=true after reload")
	}
	if !enf.AllowConnection(netip.MustParseAddr("10.10.1.5")) {
		t.Fatalf("expected allowed IP on dedicated gateway")
	}
	if enf.AllowConnection(netip.MustParseAddr("203.0.113.10")) {
		t.Fatalf("expected non-allowed IP to be blocked at TCP connect on dedicated gateway")
	}
	if enf.AllowTarget(netip.MustParseAddr("10.10.1.5"), "team-b", "team-b/box") {
		t.Fatalf("dedicated gateway must reject routes belonging to another workspace")
	}
}

func TestExtractClientConnProxyV1AndV2(t *testing.T) {
	t.Run("proxy-v1", func(t *testing.T) {
		server, client := net.Pipe()
		defer func() { _ = server.Close() }()
		defer func() { _ = client.Close() }()

		go func() {
			_, _ = client.Write([]byte("PROXY TCP4 203.0.113.42 10.0.0.1 54321 22\r\nSSH-2.0-OpenSSH"))
		}()
		cc, err := ExtractClientConn(server, true)
		if err != nil {
			t.Fatalf("ExtractClientConn v1: %v", err)
		}
		if cc.ClientIP() != netip.MustParseAddr("203.0.113.42") {
			t.Fatalf("clientIP = %s, want 203.0.113.42", cc.ClientIP())
		}
		buf := make([]byte, 15)
		if _, err := io.ReadFull(cc, buf); err != nil {
			t.Fatalf("read ssh banner: %v", err)
		}
		if string(buf) != "SSH-2.0-OpenSSH" {
			t.Fatalf("banner = %q, want SSH-2.0-OpenSSH", string(buf))
		}
	})

	t.Run("proxy-v2", func(t *testing.T) {
		server, client := net.Pipe()
		defer func() { _ = server.Close() }()
		defer func() { _ = client.Close() }()

		go func() {
			var pkt []byte
			pkt = append(pkt, proxyV2Sig...)
			pkt = append(pkt, 0x21, 0x11) // v2 PROXY, AF_INET STREAM
			var ln [2]byte
			binary.BigEndian.PutUint16(ln[:], 12)
			pkt = append(pkt, ln[:]...)
			pkt = append(pkt,
				198, 51, 100, 7, // src IP
				10, 0, 0, 1, // dst IP
				0x12, 0x34, 0x00, 0x16,
			)
			pkt = append(pkt, []byte("SSH-2.0-Test")...)
			_, _ = client.Write(pkt)
		}()
		cc, err := ExtractClientConn(server, true)
		if err != nil {
			t.Fatalf("ExtractClientConn v2: %v", err)
		}
		if cc.ClientIP() != netip.MustParseAddr("198.51.100.7") {
			t.Fatalf("clientIP = %s, want 198.51.100.7", cc.ClientIP())
		}
		buf := make([]byte, 12)
		if _, err := io.ReadFull(cc, buf); err != nil {
			t.Fatalf("read ssh banner: %v", err)
		}
		if string(buf) != "SSH-2.0-Test" {
			t.Fatalf("banner = %q, want SSH-2.0-Test", string(buf))
		}
	})
}

func TestExtractClientConnAndACLHardening(t *testing.T) {
	t.Run("reject-proxy-v1-unknown", func(t *testing.T) {
		server, client := net.Pipe()
		defer func() { _ = server.Close() }()
		defer func() { _ = client.Close() }()

		go func() {
			_, _ = client.Write([]byte("PROXY UNKNOWN\r\nSSH-2.0-Test"))
		}()
		if _, err := ExtractClientConn(server, true); err == nil {
			t.Fatal("expected PROXY UNKNOWN to be rejected")
		}
	})

	t.Run("reject-oversized-proxy-v1", func(t *testing.T) {
		server, client := net.Pipe()
		defer func() { _ = server.Close() }()
		defer func() { _ = client.Close() }()

		go func() {
			_, _ = client.Write([]byte("PROXY TCP4 " + strings.Repeat("1", 120) + "\r\n"))
		}()
		if _, err := ExtractClientConn(server, true); err == nil {
			t.Fatal("expected oversized proxy v1 header to be rejected")
		}
	})

	t.Run("proxy-v2-local-healthcheck-and-af-unspec", func(t *testing.T) {
		server, client := net.Pipe()
		defer func() { _ = server.Close() }()
		defer func() { _ = client.Close() }()

		go func() {
			var pkt []byte
			pkt = append(pkt, proxyV2Sig...)
			pkt = append(pkt, 0x20, 0x00, 0x00, 0x00) // v2 LOCAL health check
			_, _ = client.Write(pkt)
		}()
		cc, err := ExtractClientConn(server, true)
		if err != nil {
			t.Fatalf("ExtractClientConn LOCAL: %v", err)
		}
		if !cc.IsHealthCheck() || cc.ClientIP().IsValid() {
			t.Fatalf("expected IsHealthCheck=true and invalid ClientIP, got health=%v ip=%v", cc.IsHealthCheck(), cc.ClientIP())
		}

		server2, client2 := net.Pipe()
		defer func() { _ = server2.Close() }()
		defer func() { _ = client2.Close() }()
		go func() {
			var pkt []byte
			pkt = append(pkt, proxyV2Sig...)
			pkt = append(pkt, 0x21, 0x00, 0x00, 0x00) // v2 PROXY AF_UNSPEC
			_, _ = client2.Write(pkt)
		}()
		if _, err := ExtractClientConn(server2, true); err == nil {
			t.Fatal("expected v2 PROXY AF_UNSPEC to be rejected")
		}
	})

	t.Run("denyAll-and-ipv4-mapped-ipv6", func(t *testing.T) {
		enf, err := NewEnforcer([]byte(`{
			"tenancyMode": "Shared",
			"workspaces": {
				"ded-ws": {"denyAll": true},
				"v6-mapped": {"allowCIDRs": ["::ffff:10.0.0.0/104"]}
			}
		}`))
		if err != nil {
			t.Fatalf("NewEnforcer: %v", err)
		}
		if enf.AllowTarget(netip.MustParseAddr("127.0.0.1"), "ded-ws", "ded-ws/box") {
			t.Fatal("expected denyAll workspace to reject every IP")
		}
		if !enf.AllowTarget(netip.MustParseAddr("10.1.2.3"), "v6-mapped", "") {
			t.Fatal("expected IPv4 client to match ::ffff:10.0.0.0/104")
		}
		if !enf.AllowTarget(netip.MustParseAddr("::ffff:10.1.2.3"), "v6-mapped", "") {
			t.Fatal("expected IPv4-mapped IPv6 client to match ::ffff:10.0.0.0/104")
		}
		if enf.AllowTarget(netip.MustParseAddr("192.168.1.1"), "v6-mapped", "") {
			t.Fatal("expected non-matching IP to be rejected")
		}
	})
}
