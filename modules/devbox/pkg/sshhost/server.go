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

package sshhost

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"

	"github.com/creack/pty"
	"golang.org/x/crypto/ssh"
)

// ptyEOF is the terminal driver's end-of-file character (Ctrl-D). Writing it is
// how a client that has nothing more to send says so without hanging up.
const ptyEOF = 0x04

// Config describes the built-in server. It exists because a devbox image may
// carry no sshd at all (for example NVIDIA PyTorch or scratch/busybox images),
// and the user must still be able to open an interactive session.
type Config struct {
	// Addr is the listen address, e.g. ":22".
	Addr string
	// HostKey signs the server side of the handshake.
	HostKey ssh.Signer
	// AuthorizedKeys are the only identities that may log in.
	AuthorizedKeys []ssh.PublicKey
	// AuthorizedKeysPath, when set, is re-read on every authentication attempt.
	// That lets the controller or Secret projection update keys without
	// restarting a running pod.
	AuthorizedKeysPath string
	// Shell is the interactive login shell (/bin/bash if present, else /bin/sh).
	Shell string
	// Env is the environment handed to sessions. Callers pass the init
	// process's own environment so the image's PATH is inherited.
	Env []string
	// Logf receives lifecycle messages.
	Logf func(msg string, kv ...any)
	// Ready, when set, receives the bound address once the listener is up.
	Ready func(addr string)
}

// Load fills the key material from disk. privateKeyPath must exist and parse
// cleanly; authorizedKeysPath is always recorded for per-login hot-reload and
// may initially be empty or absent (e.g. when a Secret has no keys yet).
func (c *Config) Load(privateKeyPath, authorizedKeysPath string) error {
	private, err := os.ReadFile(privateKeyPath)
	if err != nil {
		return fmt.Errorf("read host key %s: %w", privateKeyPath, err)
	}
	signer, err := ParseHostKey(private)
	if err != nil {
		return err
	}
	c.HostKey = signer
	c.AuthorizedKeysPath = authorizedKeysPath
	if authorizedKeysPath == "" {
		return nil
	}

	raw, err := os.ReadFile(authorizedKeysPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			c.AuthorizedKeys = nil
			return nil
		}
		return fmt.Errorf("read authorized keys %s: %w", authorizedKeysPath, err)
	}
	keys, err := AuthorizedKeys(strings.Split(string(raw), "\n"))
	if err != nil {
		return err
	}
	c.AuthorizedKeys = keys
	return nil
}

// allowedKeys returns the keys a connection may authenticate with. A path wins
// over the in-memory list so a rotated key file takes effect at the next login
// rather than at the next pod restart.
func (c *Config) allowedKeys() ([]ssh.PublicKey, error) {
	if c.AuthorizedKeysPath == "" {
		return c.AuthorizedKeys, nil
	}
	raw, err := os.ReadFile(c.AuthorizedKeysPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && len(c.AuthorizedKeys) == 0 {
			return nil, nil
		}
		if len(c.AuthorizedKeys) > 0 {
			return c.AuthorizedKeys, nil
		}
		return nil, fmt.Errorf("read authorized keys: %w", err)
	}
	keys, err := AuthorizedKeys(strings.Split(string(raw), "\n"))
	if err != nil {
		if len(c.AuthorizedKeys) > 0 {
			return c.AuthorizedKeys, nil
		}
		return nil, err
	}
	return keys, nil
}

// Serve accepts connections until ctx is cancelled. Every session gets its own
// PTY-backed shell, so line editing, job control and curses programs work the
// way they do over a normal SSH connection.
func Serve(ctx context.Context, cfg *Config) error {
	if cfg == nil || cfg.HostKey == nil {
		return errors.New("no host key")
	}
	if len(cfg.AuthorizedKeys) == 0 && cfg.AuthorizedKeysPath == "" {
		return errors.New("no authorized keys; set authorizedKeys or authorizedKeysPath")
	}
	resolved := *cfg
	if resolved.Shell == "" {
		resolved.Shell = defaultShell()
	}
	logf := logger(&resolved)

	server := &ssh.ServerConfig{
		PublicKeyCallback: func(conn ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			allowed, err := resolved.allowedKeys()
			if err != nil {
				logf("Could not read authorized keys", "err", err.Error())
				return nil, err
			}
			for _, candidate := range allowed {
				if keysEqual(candidate, key) {
					logf("Accepted SSH key", "user", conn.User(), "fingerprint", ssh.FingerprintSHA256(key))
					return nil, nil
				}
			}
			return nil, fmt.Errorf("key %s is not authorized", ssh.FingerprintSHA256(key))
		},
	}
	server.AddHostKey(resolved.HostKey)

	var lc net.ListenConfig
	listener, err := lc.Listen(ctx, "tcp", resolved.Addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", resolved.Addr, err)
	}
	defer func() { _ = listener.Close() }()
	logf("Serving SSH", "addr", listener.Addr().String())
	if resolved.Ready != nil {
		resolved.Ready(listener.Addr().String())
	}

	stop := make(chan struct{})
	defer close(stop)
	go func() {
		select {
		case <-ctx.Done():
			_ = listener.Close()
		case <-stop:
		}
	}()

	var wg sync.WaitGroup
	for {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			if ctx.Err() != nil || errors.Is(acceptErr, net.ErrClosed) {
				wg.Wait()
				return nil
			}
			return fmt.Errorf("accept: %w", acceptErr)
		}
		wg.Go(func() {
			handle(ctx, conn, server, &resolved)
		})
	}
}

func defaultShell() string {
	if info, err := os.Stat("/bin/bash"); err == nil && !info.IsDir() {
		return "/bin/bash"
	}
	return "/bin/sh"
}

func handle(ctx context.Context, conn net.Conn, server *ssh.ServerConfig, cfg *Config) {
	logf := logger(cfg)
	defer func() { _ = conn.Close() }()

	sshConn, chans, reqs, err := ssh.NewServerConn(conn, server)
	if err != nil {
		logf("SSH handshake failed", "remote", conn.RemoteAddr().String(), "err", err.Error())
		return
	}
	defer func() { _ = sshConn.Close() }()
	go ssh.DiscardRequests(reqs)

	for newChannel := range chans {
		if newChannel.ChannelType() != "session" {
			_ = newChannel.Reject(ssh.UnknownChannelType, "only interactive sessions are supported")
			continue
		}
		channel, requests, acceptErr := newChannel.Accept()
		if acceptErr != nil {
			logf("Could not accept SSH channel", "err", acceptErr.Error())
			continue
		}
		go session(ctx, channel, requests, sshConn.User(), cfg)
	}
}

func session(ctx context.Context, channel ssh.Channel, requests <-chan *ssh.Request, user string, cfg *Config) {
	logf := logger(cfg)
	defer func() { _ = channel.Close() }()

	var (
		term     string
		dims     *pty.Winsize
		ptyReq   bool
		spec     sessionSpec
		started  bool
		finished = make(chan struct{})
		termFile = &terminal{}
	)
	for {
		select {
		case <-ctx.Done():
			return
		case <-finished:
			return
		case req, ok := <-requests:
			if !ok {
				return
			}
			switch req.Type {
			case "pty-req":
				term, dims = parsePTYRequest(req.Payload)
				ptyReq = true
				_ = req.Reply(true, nil)
			case "env":
				_ = req.Reply(true, nil)
			case "window-change":
				if newDims := parseWindowChange(req.Payload); newDims != nil {
					termFile.resize(newDims)
				}
				_ = req.Reply(true, nil)
			case "shell", "exec":
				if started {
					_ = req.Reply(false, nil)
					continue
				}
				started = true
				_ = req.Reply(true, nil)
				spec = sessionSpec{term: term, dims: dims, user: user, pty: ptyReq}
				if req.Type == "exec" {
					spec.command = parseString(req.Payload)
				}
				go func() {
					defer close(finished)
					code := runShell(ctx, channel, termFile, spec, cfg, logf)
					_ = sendExitStatus(channel, uint32(code))
				}()
			default:
				_ = req.Reply(false, nil)
			}
		}
	}
}

type sessionSpec struct {
	command string
	term    string
	dims    *pty.Winsize
	user    string
	pty     bool
}

func runShell(
	ctx context.Context, channel ssh.Channel, termFile *terminal,
	spec sessionSpec, cfg *Config, logf func(string, ...any),
) int {
	shell, args := cfg.Shell, []string(nil)
	if spec.command != "" {
		shell, args = "/bin/sh", []string{"-c", spec.command}
	}

	cmd := exec.CommandContext(ctx, shell, args...)
	cmd.Env = sessionEnv(spec, cfg.Env)
	cmd.Dir = workDir(cmd.Env)

	if !spec.pty && spec.command != "" {
		cmd.Stdin, cmd.Stdout, cmd.Stderr = channel, channel, channel.Stderr()
		return exitCode(cmd.Run(), logf, spec)
	}

	ptmx, err := pty.Start(cmd)
	if err != nil {
		logf("Could not start a PTY", "user", spec.user, "err", err.Error())
		return 1
	}
	dims := spec.dims
	if dims == nil {
		dims = &pty.Winsize{Cols: 80, Rows: 24}
	}
	termFile.attach(ptmx, dims)
	defer func() {
		termFile.attach(nil, nil)
		_ = ptmx.Close()
	}()

	go func() {
		_, _ = io.Copy(ptmx, channel)
		_, _ = ptmx.Write([]byte{ptyEOF})
	}()
	_, _ = io.Copy(channel, ptmx)

	return exitCode(cmd.Wait(), logf, spec)
}

func sessionEnv(spec sessionSpec, base []string) []string {
	hasHome := false
	hasTerm := false
	for _, entry := range base {
		if strings.HasPrefix(entry, "HOME=") {
			hasHome = true
		}
		if strings.HasPrefix(entry, "TERM=") {
			hasTerm = true
		}
	}
	env := make([]string, 0, len(base)+4)
	if !hasTerm {
		env = append(env, "TERM="+termOrDefault(spec.term))
	}
	env = append(env, "USER="+spec.user, "LOGNAME="+spec.user)
	if !hasHome {
		env = append(env, "HOME=/root")
	}
	env = append(env, base...)
	return env
}

type terminal struct {
	mu   sync.Mutex
	ptmx *os.File
}

func (t *terminal) attach(ptmx *os.File, dims *pty.Winsize) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ptmx = ptmx
	if ptmx != nil && dims != nil {
		_ = pty.Setsize(ptmx, dims)
	}
}

func (t *terminal) resize(dims *pty.Winsize) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ptmx != nil {
		_ = pty.Setsize(t.ptmx, dims)
	}
}

func keysEqual(a, b ssh.PublicKey) bool {
	if a == nil || b == nil {
		return false
	}
	return bytes.Equal(a.Marshal(), b.Marshal())
}

func workDir(env []string) string {
	for _, entry := range env {
		value, found := strings.CutPrefix(entry, "HOME=")
		if !found || value == "" {
			continue
		}
		if info, err := os.Stat(value); err == nil && info.IsDir() {
			return value
		}
		return ""
	}
	return ""
}

func logger(cfg *Config) func(string, ...any) {
	if cfg.Logf != nil {
		return cfg.Logf
	}
	return func(string, ...any) {}
}

func exitCode(err error, logf func(string, ...any), spec sessionSpec) int {
	if err == nil {
		return 0
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		if code := exitErr.ExitCode(); code > 0 {
			return code
		}
		return 1
	}
	logf("SSH session failed", "user", spec.user, "command", spec.command, "err", err.Error())
	return 1
}

func sendExitStatus(channel ssh.Channel, code uint32) error {
	_, err := channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{code}))
	return err
}

func termOrDefault(term string) string {
	if term == "" {
		return "xterm-256color"
	}
	return term
}

func parsePTYRequest(payload []byte) (string, *pty.Winsize) {
	term, rest := parseStringWithRest(payload)
	return strings.TrimSpace(term), parseDims(rest)
}

func parseWindowChange(payload []byte) *pty.Winsize {
	return parseDims(payload)
}

func parseDims(b []byte) *pty.Winsize {
	if len(b) < 16 {
		return nil
	}
	read := func(i int) uint16 {
		return uint16(b[i])<<8 | uint16(b[i+1])
	}
	dims := &pty.Winsize{Cols: read(0), Rows: read(2), X: read(4), Y: read(6)}
	if dims.Cols == 0 || dims.Rows == 0 {
		return nil
	}
	return dims
}

func parseString(payload []byte) string {
	s, _ := parseStringWithRest(payload)
	return strings.TrimSpace(s)
}

func parseStringWithRest(payload []byte) (value string, rest []byte) {
	if len(payload) < 4 {
		return "", nil
	}
	length := int(payload[0])<<24 | int(payload[1])<<16 | int(payload[2])<<8 | int(payload[3])
	if length < 0 || 4+length > len(payload) {
		return "", nil
	}
	return string(payload[4 : 4+length]), payload[4+length:]
}
