// Copyright 2026 the Scclabs Authors.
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

// kp-fileagent serves `kpctl storage ls` and `kpctl storage cp` for the
// volumes of one tenant.
//
// It exists because kp-apiserver has no filesystem and should not gain one: shared
// parallel storage is mounted inside the tenant's namespace by the cluster's
// CSI driver, and a process that can see it must run there. kp-apiserver reaches
// this pod through the Kubernetes service proxy, which means the caller still
// arrives impersonated and Kubernetes RBAC decides whether it may reach this
// service at all — the agent itself authenticates nobody.
//
// Each SharedVolume is mounted at its spec.mountPath and registered by name
// from the Kubernetes API, so a volume added to the cluster becomes listable
// without restarting the agent.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"

	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/pkg/volumeio"
)

func main() {
	var (
		listen   = flag.String("listen-addr", envOr("KP_FILEAGENT_LISTEN", ":8080"), "HTTP listen address")
		root     = flag.String("root", envOr("KP_FILEAGENT_ROOT", "/volumes"), "directory holding one mount per volume")
		volumes  = flag.String("volumes", envOr("KP_FILEAGENT_VOLUMES", ""), "comma-separated volume names; empty discovers them from the API")
		discover = flag.Bool("discover", envOr("KP_FILEAGENT_DISCOVER", "1") == "1", "discover SharedVolumes from the API")
		debug    = flag.Bool("debug", false, "enable debug logging")
	)
	flag.Parse()

	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	a := &agent{root: *root, log: log, staticVolumes: map[string]string{}, volumes: map[string]string{}}
	for _, v := range strings.Split(*volumes, ",") {
		if v = strings.TrimSpace(v); v != "" {
			a.staticVolumes[v] = v
			a.volumes[v] = v
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-signals()
		cancel()
	}()

	if *discover {
		go a.discoverLoop(ctx, 30*time.Second)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "volumes": a.names()})
	})
	mux.HandleFunc("GET /volumes", a.handleVolumes)
	mux.HandleFunc("GET /volumes/{volume}/ls", a.handleList)
	mux.HandleFunc("GET /volumes/{volume}/cat", a.handleCat)
	mux.HandleFunc("POST /volumes/{volume}/put", a.handlePut)
	mux.HandleFunc("PUT /volumes/{volume}/put", a.handlePut)

	srv := &http.Server{
		Addr:              *listen,
		Handler:           mux,
		ReadHeaderTimeout: 15 * time.Second,
		// No WriteTimeout: a multi-terabyte download is one response, and a
		// deadline here would cut it at the same moment every time. The
		// caller's own connection is the backstop.
		ErrorLog: nil,
	}
	go func() {
		<-ctx.Done()
		shutdown, c := context.WithTimeout(context.Background(), 10*time.Second)
		defer c()
		_ = srv.Shutdown(shutdown)
	}()
	log.Info("file agent listening", "addr", *listen, "root", *root)
	// ListenAndServe returns only on a fatal error or a shutdown; both deferred
	// cancels must run before the process ends, so the exit happens after the
	// handler returns rather than from inside it.
	serveErr := srv.ListenAndServe()
	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		log.Error("serve", "err", serveErr)
		os.Exit(1) //nolint:gocritic // the cancels are no-ops on a failed listen
	}
}

// agent resolves a volume name to its mount point.
type agent struct {
	root string
	log  *slog.Logger

	mu            sync.RWMutex
	staticVolumes map[string]string // explicitly configured via --volumes
	volumes       map[string]string // volume name -> relative mount path inside root
}

// sharedVolumeGVR is read with the pod's own service account, which the
// gateway chart grants get/list on SharedVolumes and nothing else.
var sharedVolumeGVR = schema.GroupVersionResource{
	Group: "storage.scclabs.dev", Version: "v1alpha1", Resource: "sharedvolumes",
}

// discoverLoop keeps the mounted-volume table in step with the cluster.
//
// Only volumes that are actually mounted are registered: a SharedVolume exists
// cluster-wide, but this pod sees the ones the gateway chart mounted into it.
func (a *agent) discoverLoop(ctx context.Context, every time.Duration) {
	cfg, err := rest.InClusterConfig()
	if err != nil {
		a.log.Warn("volume discovery disabled: not in a cluster", "err", err)
		return
	}
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		a.log.Warn("volume discovery disabled", "err", err)
		return
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		list, err := dyn.Resource(sharedVolumeGVR).List(ctx, metav1.ListOptions{})
		switch {
		case err != nil:
			a.log.Debug("list shared volumes", "err", err)
		default:
			next := map[string]string{}
			for _, item := range list.Items {
				name := item.GetName()
				mount := strings.TrimSpace(item.GetAnnotations()[wellknown.AnnotationFileMount])
				if mount == "" {
					mount = name
				}
				if !isSafeRelativeMount(mount) {
					a.log.Warn("ignoring unsafe volume mount annotation", "volume", name, "mount", mount)
					continue
				}
				resolved, rErr := volumeio.Resolve(a.root, mount)
				if rErr != nil {
					continue
				}
				info, sErr := os.Stat(resolved)
				if sErr != nil || !info.IsDir() {
					continue
				}
				next[name] = mount
			}
			a.replaceDiscovered(next)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (a *agent) replaceDiscovered(discovered map[string]string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	merged := make(map[string]string, len(a.staticVolumes)+len(discovered))
	for k, v := range discovered {
		merged[k] = v
	}
	for k, v := range a.staticVolumes {
		merged[k] = v
	}
	a.volumes = merged
}

// isSafeRelativeMount requires mounts to be relative paths under agent.root
// with no traversal segments or leading slash.
func isSafeRelativeMount(mount string) bool {
	if mount == "" || strings.HasPrefix(mount, "/") || strings.HasPrefix(mount, `\`) || strings.ContainsRune(mount, 0) {
		return false
	}
	for _, seg := range strings.Split(strings.ReplaceAll(mount, `\`, "/"), "/") {
		if seg == ".." || seg == "." || seg == "" {
			return false
		}
	}
	return true
}

func (a *agent) names() []string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]string, 0, len(a.volumes))
	for k := range a.volumes {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// mountOf resolves a volume name to the filesystem root the caller may address.
func (a *agent) mountOf(name string) (string, error) {
	a.mu.RLock()
	mount, ok := a.volumes[name]
	a.mu.RUnlock()
	if !ok {
		// The volume is not mounted here. Answering "empty" would be worse than
		// an error: a caller would believe an empty dataset rather than a volume
		// this agent cannot see.
		return "", fmt.Errorf("volume %q is not mounted on this cluster", name)
	}
	if !isSafeRelativeMount(mount) {
		return "", fmt.Errorf("volume %q has unsafe mount path", name)
	}
	resolved, err := volumeio.Resolve(a.root, mount)
	if err != nil {
		return "", fmt.Errorf("volume %q: %w", name, err)
	}
	if err := volumeio.CheckWithinRoot(a.root, resolved); err != nil {
		return "", fmt.Errorf("volume %q: %w", name, err)
	}
	return resolved, nil
}

func (a *agent) handleVolumes(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"items": a.names()})
}

func (a *agent) handleList(w http.ResponseWriter, r *http.Request) {
	mount, err := a.mountOf(r.PathValue("volume"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "VOLUME_NOT_MOUNTED", err.Error())
		return
	}
	entries, err := volumeio.List(mount, r.URL.Query().Get("path"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", err.Error())
		return
	}
	a.log.Debug("ls", "volume", r.PathValue("volume"), "path", r.URL.Query().Get("path"), "entries", len(entries))
	writeJSON(w, http.StatusOK, map[string]any{
		"volume":  r.PathValue("volume"),
		"path":    cleanPath(r.URL.Query().Get("path")),
		"entries": entries,
		"total":   len(entries),
	})
}

// handleCat streams one file or a directory as tar.
func (a *agent) handleCat(w http.ResponseWriter, r *http.Request) {
	mount, err := a.mountOf(r.PathValue("volume"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "VOLUME_NOT_MOUNTED", err.Error())
		return
	}
	p := r.URL.Query().Get("path")
	full, err := volumeio.Resolve(mount, p)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_PATH", err.Error())
		return
	}
	if err := volumeio.CheckWithinRoot(mount, filepath.Dir(full)); err != nil {
		writeErr(w, http.StatusForbidden, "PATH_ESCAPES_VOLUME", err.Error())
		return
	}
	info, err := os.Lstat(full)
	if err != nil {
		if os.IsNotExist(err) {
			writeErr(w, http.StatusNotFound, "NOT_FOUND", err.Error())
			return
		}
		writeErr(w, http.StatusInternalServerError, "STAT_FAILED", err.Error())
		return
	}
	if info.Mode()&os.ModeSymlink == 0 {
		if err := volumeio.CheckWithinRoot(mount, full); err != nil {
			writeErr(w, http.StatusForbidden, "PATH_ESCAPES_VOLUME", err.Error())
			return
		}
	}
	w.Header().Set("Content-Type", "application/x-tar")
	if cd := mime.FormatMediaType("attachment", map[string]string{"filename": tarName(p)}); cd != "" {
		w.Header().Set("Content-Disposition", cd)
	}
	if err := volumeio.WriteTar(w, mount, p); err != nil {
		// Headers are already out; the client detects the truncation from the
		// short tar stream rather than from a status line.
		a.log.Warn("cat failed mid-stream", "volume", r.PathValue("volume"), "path", p, "err", err)
		return
	}
}

// handlePut extracts a tar body into the target directory.
func (a *agent) handlePut(w http.ResponseWriter, r *http.Request) {
	mount, err := a.mountOf(r.PathValue("volume"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "VOLUME_NOT_MOUNTED", err.Error())
		return
	}
	overwrite := r.URL.Query().Get("overwrite") == "true"
	n, err := volumeio.ExtractTar(r.Body, mount, r.URL.Query().Get("path"), overwrite)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "EXTRACT_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": n, "path": cleanPath(r.URL.Query().Get("path"))})
}

func tarName(p string) string {
	p = strings.Trim(p, "/")
	if p == "" {
		return "volume.tar"
	}
	base := p[strings.LastIndex(p, "/")+1:]
	base = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '"' || r == '\\' || r == ';' {
			return '_'
		}
		return r
	}, base)
	if base == "" || base == "." || base == ".." {
		return "volume.tar"
	}
	return base + ".tar"
}

func cleanPath(p string) string {
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		return "/" + p
	}
	return p
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{"code": code, "message": msg})
}

func envOr(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}

func signals() <-chan os.Signal {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM)
	return ch
}
