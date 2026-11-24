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

// Package sshacl enforces per-workspace and per-route SSH client source-IP ACLs
// materialized by SSHGatewayReconciler in the acl.json ConfigMap, with support
// for PROXY protocol v1/v2 client IP extraction and lock-free hot reload.
package sshacl

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

const (
	maxProxyV1Len      = 108
	maxProxyV2AddrLen  = 4096
	proxyHeaderTimeout = 5 * time.Second
)

// Policy mirrors the client-IP allowlist/blocklist encoded in acl.json.
type Policy struct {
	DenyAll    bool     `json:"denyAll,omitempty"`
	AllowCIDRs []string `json:"allowCIDRs,omitempty"`
	DenyCIDRs  []string `json:"denyCIDRs,omitempty"`
}

// Document matches gatewaypack.SSHGatewayACLDocument serialized in acl.json.
type Document struct {
	TenancyMode   string             `json:"tenancyMode,omitempty"`
	Workspace     string             `json:"workspace,omitempty"`
	ProxyProtocol bool               `json:"proxyProtocol"`
	Workspaces    map[string]*Policy `json:"workspaces,omitempty"`
	Routes        map[string]*Policy `json:"routes,omitempty"`
}

type compiledPolicy struct {
	denyAll bool
	allow   []netip.Prefix
	deny    []netip.Prefix
}

func (c *compiledPolicy) permits(ip netip.Addr) bool {
	if c == nil {
		return true
	}
	if c.denyAll {
		return false
	}
	ip = ip.Unmap()
	for _, d := range c.deny {
		if d.Contains(ip) {
			return false
		}
	}
	if len(c.allow) == 0 {
		return true
	}
	for _, a := range c.allow {
		if a.Contains(ip) {
			return true
		}
	}
	return false
}

type snapshot struct {
	tenancyMode   string
	workspace     string
	proxyProtocol bool
	workspaces    map[string]*compiledPolicy
	routes        map[string]*compiledPolicy
}

// Enforcer evaluates SSH client source IPs against the latest loaded acl.json.
type Enforcer struct {
	cur atomic.Pointer[snapshot]
}

// NewEnforcer builds an Enforcer from parsed JSON bytes.
func NewEnforcer(raw []byte) (*Enforcer, error) {
	e := &Enforcer{}
	if err := e.Reload(raw); err != nil {
		return nil, err
	}
	return e, nil
}

// LoadFile creates an Enforcer from an acl.json file path.
func LoadFile(path string) (*Enforcer, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read ssh acl file %s: %w", path, err)
	}
	return NewEnforcer(raw)
}

// ReloadFile atomically reloads the ACL policy from disk without dropping live connections.
func (e *Enforcer) ReloadFile(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read ssh acl file %s: %w", path, err)
	}
	return e.Reload(raw)
}

// Reload atomically replaces the active ACL snapshot from JSON bytes.
func (e *Enforcer) Reload(raw []byte) error {
	var doc Document
	if err := json.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("decode ssh acl json: %w", err)
	}
	snap := &snapshot{
		tenancyMode:   doc.TenancyMode,
		workspace:     doc.Workspace,
		proxyProtocol: doc.ProxyProtocol,
		workspaces:    make(map[string]*compiledPolicy, len(doc.Workspaces)),
		routes:        make(map[string]*compiledPolicy, len(doc.Routes)),
	}
	for ws, p := range doc.Workspaces {
		cp, err := compilePolicy(p)
		if err != nil {
			return fmt.Errorf("workspace %q acl: %w", ws, err)
		}
		snap.workspaces[ws] = cp
	}
	for rt, p := range doc.Routes {
		cp, err := compilePolicy(p)
		if err != nil {
			return fmt.Errorf("route %q acl: %w", rt, err)
		}
		snap.routes[rt] = cp
	}
	e.cur.Store(snap)
	return nil
}

func compilePolicy(p *Policy) (*compiledPolicy, error) {
	if p == nil {
		return nil, nil
	}
	cp := &compiledPolicy{denyAll: p.DenyAll}
	for _, raw := range p.AllowCIDRs {
		pfx, err := parsePrefix(raw)
		if err != nil {
			return nil, fmt.Errorf("allow CIDR %q: %w", raw, err)
		}
		cp.allow = append(cp.allow, pfx)
	}
	for _, raw := range p.DenyCIDRs {
		pfx, err := parsePrefix(raw)
		if err != nil {
			return nil, fmt.Errorf("deny CIDR %q: %w", raw, err)
		}
		cp.deny = append(cp.deny, pfx)
	}
	return cp, nil
}

func parsePrefix(raw string) (netip.Prefix, error) {
	s := strings.TrimSpace(raw)
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return netip.Prefix{}, err
		}
		if p.Addr().Is4In6() && p.Bits() >= 96 {
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
		}
		return p.Masked(), nil
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, err
	}
	addr = addr.Unmap()
	return netip.PrefixFrom(addr, addr.BitLen()).Masked(), nil
}

// ProxyProtocol reports whether the active gateway expects PROXY protocol headers.
func (e *Enforcer) ProxyProtocol() bool {
	if s := e.cur.Load(); s != nil {
		return s.proxyProtocol
	}
	return false
}

// AllowConnection evaluates gateway-level (Dedicated) connection admission before SSH handshake.
// On Shared gateways, per-workspace rules cannot be evaluated until the SSH username identifies
// the target workspace/route, so AllowConnection permits the TCP handshake and defers to AllowTarget.
func (e *Enforcer) AllowConnection(clientIP netip.Addr) bool {
	s := e.cur.Load()
	if s == nil || !clientIP.IsValid() {
		return false
	}
	if s.tenancyMode == "Dedicated" && s.workspace != "" {
		return s.workspaces[s.workspace].permits(clientIP)
	}
	return true
}

// AllowTarget evaluates whether clientIP may access a specific workspace and optional route
// ("namespace/name") after the SSH username identifies the target.
func (e *Enforcer) AllowTarget(clientIP netip.Addr, workspace, routeKey string) bool {
	s := e.cur.Load()
	if s == nil || !clientIP.IsValid() {
		return false
	}
	if s.tenancyMode == "Dedicated" && s.workspace != "" && workspace != "" && workspace != s.workspace {
		return false
	}
	if routeKey != "" {
		if rp, ok := s.routes[routeKey]; ok {
			return rp.permits(clientIP)
		}
	}
	if workspace != "" {
		if wp, ok := s.workspaces[workspace]; ok {
			return wp.permits(clientIP)
		}
	}
	return true
}

var proxyV2Sig = []byte{0x0D, 0x0A, 0x0D, 0x0A, 0x00, 0x0D, 0x0A, 0x51, 0x55, 0x49, 0x54, 0x0A}

// ClientConn wraps a net.Conn with a buffered reader and the extracted real client IP.
type ClientConn struct {
	net.Conn
	br            *bufio.Reader
	clientIP      netip.Addr
	isHealthCheck bool
}

// Read reads from the buffered stream so any bytes peeked after a PROXY header are preserved.
func (c *ClientConn) Read(p []byte) (int, error) {
	return c.br.Read(p)
}

// ClientIP returns the verified real client IP extracted from PROXY protocol or RemoteAddr.
func (c *ClientConn) ClientIP() netip.Addr {
	return c.clientIP
}

// IsHealthCheck reports whether this connection carried a PROXY v2 LOCAL health-check probe.
func (c *ClientConn) IsHealthCheck() bool {
	return c != nil && c.isHealthCheck
}

// ExtractClientConn reads an optional PROXY protocol v1 or v2 header (when expectProxyProtocol
// is true) and returns a ClientConn carrying the resolved client IP.
func ExtractClientConn(conn net.Conn, expectProxyProtocol bool) (*ClientConn, error) {
	br := bufio.NewReader(conn)
	if !expectProxyProtocol {
		ip, err := remoteAddrIP(conn.RemoteAddr())
		if err != nil {
			return nil, err
		}
		return &ClientConn{Conn: conn, br: br, clientIP: ip}, nil
	}

	_ = conn.SetReadDeadline(time.Now().Add(proxyHeaderTimeout))
	defer func() { _ = conn.SetReadDeadline(time.Time{}) }()

	hdr, err := br.Peek(len(proxyV2Sig))
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("peek proxy header: %w", err)
	}
	if len(hdr) >= len(proxyV2Sig) && bytes.Equal(hdr[:len(proxyV2Sig)], proxyV2Sig) {
		ip, health, err := readProxyV2(br)
		if err != nil {
			return nil, err
		}
		return &ClientConn{Conn: conn, br: br, clientIP: ip, isHealthCheck: health}, nil
	}
	if len(hdr) >= 6 && string(hdr[:6]) == "PROXY " {
		ip, err := readProxyV1(br)
		if err != nil {
			return nil, err
		}
		return &ClientConn{Conn: conn, br: br, clientIP: ip}, nil
	}
	return nil, fmt.Errorf("missing required PROXY protocol v1/v2 header")
}

func readProxyV1(br *bufio.Reader) (netip.Addr, error) {
	var buf []byte
	for len(buf) < maxProxyV1Len {
		b, err := br.ReadByte()
		if err != nil {
			return netip.Addr{}, fmt.Errorf("read proxy v1 header: %w", err)
		}
		buf = append(buf, b)
		if b != '\n' {
			continue
		}
		fields := strings.Fields(strings.TrimRight(string(buf), "\r\n"))
		if len(fields) < 2 || fields[0] != "PROXY" {
			return netip.Addr{}, fmt.Errorf("malformed proxy v1 header")
		}
		switch fields[1] {
		case "TCP4", "TCP6":
		default:
			return netip.Addr{}, fmt.Errorf("unsupported proxy v1 protocol %q", fields[1])
		}
		if len(fields) != 6 {
			return netip.Addr{}, fmt.Errorf("malformed proxy v1 header field count %d", len(fields))
		}
		ip, err := netip.ParseAddr(fields[2])
		if err != nil {
			return netip.Addr{}, fmt.Errorf("proxy v1 source ip %q: %w", fields[2], err)
		}
		ip = ip.Unmap()
		if (fields[1] == "TCP4" && !ip.Is4()) || (fields[1] == "TCP6" && !ip.Is6()) || ip.Zone() != "" {
			return netip.Addr{}, fmt.Errorf("proxy v1 address %q mismatches protocol %s", fields[2], fields[1])
		}
		return ip, nil
	}
	return netip.Addr{}, fmt.Errorf("proxy v1 header exceeds %d bytes", maxProxyV1Len)
}

func readProxyV2(br *bufio.Reader) (netip.Addr, bool, error) {
	var fixed [16]byte
	if _, err := io.ReadFull(br, fixed[:]); err != nil {
		return netip.Addr{}, false, fmt.Errorf("read proxy v2 fixed header: %w", err)
	}
	verCmd := fixed[12]
	if verCmd>>4 != 0x2 {
		return netip.Addr{}, false, fmt.Errorf("unsupported proxy v2 version %d", verCmd>>4)
	}
	cmd := verCmd & 0x0F
	famProto := fixed[13]
	addrLen := int(binary.BigEndian.Uint16(fixed[14:16]))
	if addrLen > maxProxyV2AddrLen {
		return netip.Addr{}, false, fmt.Errorf("proxy v2 payload length %d exceeds max %d", addrLen, maxProxyV2AddrLen)
	}
	payload := make([]byte, addrLen)
	if _, err := io.ReadFull(br, payload); err != nil {
		return netip.Addr{}, false, fmt.Errorf("read proxy v2 payload: %w", err)
	}
	if cmd == 0x0 {
		// LOCAL health check command: return zero invalid ClientIP so AllowConnection/AllowTarget
		// remain fail-closed if a health-check probe ever attempts session setup.
		return netip.Addr{}, true, nil
	}
	if cmd != 0x1 {
		return netip.Addr{}, false, fmt.Errorf("unsupported proxy v2 command 0x%x", cmd)
	}
	switch famProto >> 4 {
	case 0x1: // AF_INET
		if len(payload) < 12 {
			return netip.Addr{}, false, fmt.Errorf("truncated proxy v2 ipv4 payload")
		}
		var b [4]byte
		copy(b[:], payload[0:4])
		return netip.AddrFrom4(b), false, nil
	case 0x2: // AF_INET6
		if len(payload) < 36 {
			return netip.Addr{}, false, fmt.Errorf("truncated proxy v2 ipv6 payload")
		}
		var b [16]byte
		copy(b[:], payload[0:16])
		return netip.AddrFrom16(b).Unmap(), false, nil
	default:
		return netip.Addr{}, false, fmt.Errorf("unsupported proxy v2 address family 0x%x", famProto>>4)
	}
}

func remoteAddrIP(addr net.Addr) (netip.Addr, error) {
	if addr == nil {
		return netip.Addr{}, fmt.Errorf("nil remote addr")
	}
	host, _, err := net.SplitHostPort(addr.String())
	if err != nil {
		host = addr.String()
	}
	ip, err := netip.ParseAddr(strings.TrimSpace(host))
	if err != nil {
		return netip.Addr{}, fmt.Errorf("parse remote ip %q: %w", host, err)
	}
	return ip.Unmap(), nil
}
