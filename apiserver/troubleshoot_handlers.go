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

package apiserver

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/cache"
	"github.com/scclabs/kubeport/apiserver/sts"
	"github.com/scclabs/kubeport/contracts"
	"github.com/scclabs/kubeport/pkg/domain"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

// resourceActionOps builds a policy-driven handler for :diagnose, :logs, and
// :exec on any whitelisted namespaced resource declaring policy.Actions.
func (s *Server) resourceActionOps(p *contracts.ResourcePolicy) http.HandlerFunc {
	policy := *p
	fallbackGVR := schema.GroupVersionResource{
		Group:    policy.Group,
		Version:  policy.Version,
		Resource: policy.Resource,
	}
	return func(w http.ResponseWriter, r *http.Request) {
		p, ok := s.caller(w, r)
		if !ok {
			return
		}
		ns, ok := s.requireNamespace(w, r, p)
		if !ok {
			return
		}
		if policy.Feature != "" && !s.requireFeature(w, r, policy.Feature) {
			return
		}

		name, action := parseNameAndAction(r)
		if name == "" || action == "" || !slices.Contains(policy.Actions, action) {
			writeErr(w, api.NotFound("no such action on "+policy.Kind+": "+r.URL.Path,
				"supported actions on "+policy.Kind+": "+strings.Join(policy.Actions, ", ")))
			return
		}
		if !validResourceName(name) {
			writeErr(w, api.BadRequest("invalid resource name "+name, ""))
			return
		}

		if policy.Group == "" && policy.Resource == "persistentvolumeclaims" && action == "diagnose" {
			if r.Method != http.MethodGet {
				writeErr(w, api.MethodNotAllowed(r.Method))
				return
			}
			s.diagnosePVC(w, r, ns, name)
			return
		}

		gvr := s.cache.ResolveGVR(policy.Group, policy.Resource, fallbackGVR)
		k := s.kindFor(r.Context(), policy.Kind, gvr)

		sc, scErr := s.scopeFor(r.Context(), s.cfg.ClusterName, p, ns)
		if scErr != nil {
			writeErr(w, scErr)
			return
		}

		switch action {
		case "logs":
			if r.Method != http.MethodGet {
				writeErr(w, api.MethodNotAllowed(r.Method))
				return
			}
			s.streamLogs(w, r, sc, k, gvr, name, ns)
		case "exec":
			if r.Method != http.MethodPost {
				writeErr(w, api.MethodNotAllowed(r.Method))
				return
			}
			if !p.CanWriteNamespace(ns) {
				writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" has read-only access in namespace "+ns+" and cannot exec into workloads", "workspace-member or admin role is required"))
				return
			}
			s.execWorkload(w, r, sc, k, gvr, name, ns)
		case "diagnose":
			if r.Method != http.MethodGet {
				writeErr(w, api.MethodNotAllowed(r.Method))
				return
			}
			s.handleDiagnose(w, r, p, sc, ns, policy.Kind, gvr, name)
		default:
			writeErr(w, api.NotFound("no such action :"+action, ""))
		}
	}
}

func (s *Server) kindFor(ctx context.Context, kindName string, fallback schema.GroupVersionResource) *domain.Kind {
	if s.cache != nil && s.cache.Kinds() != nil {
		if k, ok := s.cache.Kinds().Lookup(kindName); ok {
			return &k
		}
	}
	s.syncDiscovery(ctx, false)
	return &domain.Kind{
		Name:       strings.ToLower(kindName),
		Kind:       kindName,
		Group:      fallback.Group,
		Version:    fallback.Version,
		Plural:     fallback.Resource,
		Namespaced: true,
	}
}

func parseNameAndAction(r *http.Request) (name, action string) {
	tail := strings.Trim(chi.URLParam(r, "*"), "/")
	if tail == "" {
		tail = strings.Trim(chi.URLParam(r, "name"), "/")
	}
	if n, act, ok := strings.Cut(tail, "/"); ok && (act == "logs" || act == "exec" || act == "diagnose") {
		return n, act
	}
	if i := strings.LastIndex(tail, ":"); i >= 0 {
		return tail[:i], tail[i+1:]
	}
	return tail, ""
}

// volumeFileSession handles POST /v1/namespaces/{namespace}/volumes:file-session.
func (s *Server) volumeFileSession(w http.ResponseWriter, r *http.Request) {
	p, ok := s.caller(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeErr(w, api.MethodNotAllowed(r.Method))
		return
	}
	ns, ok := s.requireNamespace(w, r, p)
	if !ok {
		return
	}
	if !s.requireFeature(w, r, "fileSession") {
		return
	}

	var req domain.FileSessionRequest
	rawBody, err := api.ReadBodyOptional(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if strings.TrimSpace(string(rawBody)) != "" {
		if err := api.UnmarshalBodyStrict(rawBody, &req); err != nil {
			writeErr(w, api.BadRequest("invalid JSON body: "+err.Error(), ""))
			return
		}
	}
	if req.TTLSeconds < 0 {
		writeErr(w, api.BadRequest("ttlSeconds must be non-negative", ""))
		return
	}

	req.Scope = strings.TrimSpace(req.Scope)
	switch req.Scope {
	case "":
		if p.CanWriteNamespace(ns) {
			req.Scope = "files:rw"
		} else {
			req.Scope = "files:ro"
		}
	case "files:ro", "files:read":
	case "files:rw":
		if !p.CanWriteNamespace(ns) {
			writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" has read-only access in namespace "+ns+" and cannot mint write file sessions", "request scope files:ro"))
			return
		}
	default:
		writeErr(w, api.BadRequest("unsupported file-session scope "+req.Scope, "use files:rw or files:ro"))
		return
	}

	// Honor caller RBAC impersonation and never perform a mutating PATCH for
	// read-only workspace-viewer callers (S-08).
	sc, scErr := s.scopeFor(r.Context(), s.cfg.ClusterName, p, ns)
	if scErr != nil {
		writeErr(w, scErr)
		return
	}
	if sc.dyn == nil {
		writeErr(w, api.NotFound("FileServer/"+wellknown.ManagedFileServerName+" not found in namespace "+ns, ""))
		return
	}

	fsGVR := s.cache.ResolveGVR("fileserver.scclabs.dev", "fileservers", cache.GVRFileServers)
	var fsObj *unstructured.Unstructured
	if p.CanWriteNamespace(ns) && req.Scope == "files:rw" {
		patchBody, mErr := json.Marshal(map[string]any{
			"metadata": map[string]any{
				"annotations": map[string]any{
					wellknown.AnnotationFileServerLastAct: time.Now().UTC().Format(time.RFC3339),
				},
			},
		})
		if mErr != nil {
			writeErr(w, mErr)
			return
		}
		fsObj, err = sc.dyn.Resource(fsGVR).Namespace(ns).Patch(
			r.Context(),
			wellknown.ManagedFileServerName,
			types.MergePatchType,
			patchBody,
			metav1.PatchOptions{},
		)
		// Under RBAC impersonation, workspace-member callers have read-only access
		// to admin-managed FileServer CRs while fileserver 0.8+ wakes on first
		// data-plane request. Fall back to read-only GET on 403 instead of failing.
		if apierrors.IsForbidden(err) {
			fsObj, err = sc.dyn.Resource(fsGVR).Namespace(ns).Get(
				r.Context(),
				wellknown.ManagedFileServerName,
				metav1.GetOptions{},
			)
		}
	} else {
		fsObj, err = sc.dyn.Resource(fsGVR).Namespace(ns).Get(
			r.Context(),
			wellknown.ManagedFileServerName,
			metav1.GetOptions{},
		)
	}
	if err != nil {
		if apierrors.IsNotFound(err) {
			writeErr(w, api.NotFound("FileServer/"+wellknown.ManagedFileServerName+" not found in namespace "+ns,
				"ensure FileServer/default is provisioned in namespace "+ns))
			return
		}
		writeErr(w, err)
		return
	}

	ttl := sts.ClampTTLSeconds(req.TTLSeconds)
	tokResp, err := s.sts.Issue(&sts.TokenRequest{
		Subject:   p.QualifiedUser(),
		Audience:  "fileserver",
		Namespace: ns,
		Workspace: ns,
		Cluster:   s.cfg.ClusterName,
		Scope:     req.Scope,
		TTL:       ttl,
	})
	if err != nil {
		writeErr(w, api.BadRequest(err.Error(), ""))
		return
	}

	fsURL, _, _ := unstructured.NestedString(fsObj.Object, "status", "url")
	authMode, _, _ := unstructured.NestedString(fsObj.Object, "spec", "authMode")
	phase, _, _ := unstructured.NestedString(fsObj.Object, "status", "phase")

	var mounts []domain.FileSessionMount
	rawMounts, ok, _ := unstructured.NestedSlice(fsObj.Object, "spec", "mounts")
	if !ok || len(rawMounts) == 0 {
		rawMounts, ok, _ = unstructured.NestedSlice(fsObj.Object, "spec", "volumeMounts")
	}
	if ok {
		for _, rm := range rawMounts {
			mm, ok := rm.(map[string]any)
			if !ok {
				continue
			}
			claimName, _ := mm["claimName"].(string)
			mName, _ := mm["name"].(string)
			if mName == "" {
				mName = claimName
			}
			ro, _ := mm["readOnly"].(bool)
			mounts = append(mounts, domain.FileSessionMount{
				Name:     mName,
				Claim:    claimName,
				Path:     "/" + mName,
				ReadOnly: ro,
			})
		}
	}
	if len(mounts) == 0 {
		if statusVols, ok, _ := unstructured.NestedStringSlice(fsObj.Object, "status", "volumes"); ok {
			for _, v := range statusVols {
				if v == "" {
					continue
				}
				mounts = append(mounts, domain.FileSessionMount{
					Name:  v,
					Claim: v,
					Path:  "/" + v,
				})
			}
		}
	}

	writeJSON(w, http.StatusOK, domain.FileSessionResponse{
		Namespace:       ns,
		URL:             fsURL,
		AuthMode:        authMode,
		FileServerPhase: phase,
		AccessToken:     tokResp.AccessToken,
		TokenType:       tokResp.TokenType,
		ExpiresAt:       tokResp.ExpiresAt.UTC().Format(time.RFC3339),
		Mounts:          mounts,
	})
}

func (s *Server) diagnosePVC(w http.ResponseWriter, r *http.Request, ns, name string) {
	ctx := r.Context()
	pvc, err := s.cache.GetFresh(ctx, cache.GVRPVCs, ns, name)
	if err != nil {
		writeErr(w, err)
		return
	}
	phase, _, _ := unstructured.NestedString(pvc.Object, "status", "phase")
	scName, _, _ := unstructured.NestedString(pvc.Object, "spec", "storageClassName")
	conditions := domain.ProjectConditions(pvc)
	hints := make([]string, 0, 4)

	if domain.IsTrashedPVC(pvc) {
		hints = append(hints, "volume is in the recycle bin; restore it before mounting or expanding")
	}
	if phase == "Pending" {
		class, ok := domain.FindStorageClass(s.cache.StorageClasses(ctx), scName)
		switch {
		case scName == "":
			hints = append(hints, "PVC requests the cluster default StorageClass; set storageClassName explicitly if no default exists")
		case !ok:
			hints = append(hints, "StorageClass "+scName+" no longer exists; recreate the volume with an available class")
		case class.VolumeBindingMode == "WaitForFirstConsumer":
			hints = append(hints, "PVC uses WaitForFirstConsumer and stays Pending until a pod is scheduled")
		}
	}
	for _, c := range conditions {
		if c.Type == "FileSystemResizePending" || c.Reason == "FileSystemResizePending" {
			hints = append(hints, "file system resize is pending; restart the pods mounting this volume")
		}
	}

	var pods []*unstructured.Unstructured
	_ = s.cache.ForEach(ctx, cache.GVRPods, ns, func(u *unstructured.Unstructured) bool {
		pods = append(pods, u)
		return true
	})
	if consumers := domain.FindVolumeConsumers(name, pods, nil); len(consumers) > 1 && !domain.IsReadWriteManyPVC(pvc) {
		hints = append(hints, "ReadWriteOnce volume is mounted by multiple workloads: "+strings.Join(consumers, ", "))
	}

	writeJSON(w, http.StatusOK, domain.DiagnoseResponse{
		Kind:       "PersistentVolumeClaim",
		Name:       name,
		Namespace:  ns,
		Phase:      phase,
		Conditions: conditions,
		Events:     s.pvcWarningEvents(ctx, ns, name),
		Hints:      hints,
	})
}

func (s *Server) pvcWarningEvents(ctx context.Context, ns, name string) []domain.EventDiagnosis {
	var out []domain.EventDiagnosis
	_ = s.cache.ForEach(ctx, cache.GVREvents, ns, func(ev *unstructured.Unstructured) bool {
		kind, _, _ := unstructured.NestedString(ev.Object, "involvedObject", "kind")
		evName, _, _ := unstructured.NestedString(ev.Object, "involvedObject", "name")
		if evName != name || kind != "PersistentVolumeClaim" {
			return true
		}
		evType, _, _ := unstructured.NestedString(ev.Object, "type")
		if evType == "Normal" {
			return true
		}
		reason, _, _ := unstructured.NestedString(ev.Object, "reason")
		message, _, _ := unstructured.NestedString(ev.Object, "message")
		count, _, _ := unstructured.NestedInt64(ev.Object, "count")
		lastSeen, _, _ := unstructured.NestedString(ev.Object, "lastTimestamp")
		if lastSeen == "" {
			lastSeen, _, _ = unstructured.NestedString(ev.Object, "eventTime")
		}
		if lastSeen == "" {
			if ts := ev.GetCreationTimestamp(); !ts.IsZero() {
				lastSeen = ts.UTC().Format(time.RFC3339)
			}
		}
		out = append(out, domain.EventDiagnosis{
			InvolvedKind: kind,
			InvolvedName: evName,
			Reason:       reason,
			Message:      message,
			Count:        int32(count),
			LastSeen:     lastSeen,
		})
		return true
	})
	return out
}

func (s *Server) handleDiagnose(
	w http.ResponseWriter,
	r *http.Request,
	p *identity.Principal,
	sc *scoped,
	ns, kindName string,
	gvr schema.GroupVersionResource,
	name string,
) {
	ctx := r.Context()
	obj, err := sc.dyn.Resource(gvr).Namespace(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		writeErr(w, err)
		return
	}

	var kueueWorkloads []unstructured.Unstructured
	if s.cache.HasKind("kueue.x-k8s.io", "workloads") {
		kwGVR := s.cache.ResolveGVR("kueue.x-k8s.io", "workloads", schema.GroupVersionResource{
			Group:    "kueue.x-k8s.io",
			Version:  "v1beta2",
			Resource: "workloads",
		})
		kueueWorkloads, _ = s.cache.List(ctx, kwGVR, ns)
	}

	k := s.kindFor(ctx, kindName, gvr)
	pods, _ := s.cache.ResolveWorkloadPodsWithUID(ctx, sc.cs, k, name, ns, obj.GetUID())
	prevLogs := fetchPreviousCrashLogs(ctx, sc.cs, ns, pods)

	events := s.cachedCoreEvents(ctx, sc.cs, ns)
	// Only disclose physical node names to cluster-admin principals (S-27).
	diag := domain.BuildDiagnosis(kindName, name, ns, obj, kueueWorkloads, pods, prevLogs, events, p.IsClusterAdmin())
	writeJSON(w, http.StatusOK, diag)
}

func (s *Server) cachedCoreEvents(ctx context.Context, cs kubernetes.Interface, ns string) []corev1.Event {
	var out []corev1.Event
	err := s.cache.ForEach(ctx, cache.GVREvents, ns, func(ev *unstructured.Unstructured) bool {
		evType, _, _ := unstructured.NestedString(ev.Object, "type")
		if evType == "Normal" {
			return true
		}
		invKind, _, _ := unstructured.NestedString(ev.Object, "involvedObject", "kind")
		invName, _, _ := unstructured.NestedString(ev.Object, "involvedObject", "name")
		reason, _, _ := unstructured.NestedString(ev.Object, "reason")
		message, _, _ := unstructured.NestedString(ev.Object, "message")
		count, _, _ := unstructured.NestedInt64(ev.Object, "count")
		item := corev1.Event{
			Type:           evType,
			Reason:         reason,
			Message:        message,
			Count:          int32(count),
			InvolvedObject: corev1.ObjectReference{Kind: invKind, Name: invName, Namespace: ns},
		}
		if tsStr, _, _ := unstructured.NestedString(ev.Object, "lastTimestamp"); tsStr != "" {
			if parsed, pErr := time.Parse(time.RFC3339, tsStr); pErr == nil {
				item.LastTimestamp = metav1.NewTime(parsed)
			}
		} else if ts := ev.GetCreationTimestamp(); !ts.IsZero() {
			item.CreationTimestamp = ts
		}
		out = append(out, item)
		return true
	})
	if err == nil && len(out) > 0 {
		return out
	}
	if cs != nil {
		if evList, evErr := cs.CoreV1().Events(ns).List(ctx, metav1.ListOptions{FieldSelector: "type!=Normal", Limit: 200}); evErr == nil && evList != nil {
			return evList.Items
		}
	}
	return out
}

const (
	maxDiagnoseLogPods        = 16
	maxDiagnoseLogContainers  = 32
	diagnoseLogConcurrency    = 8
	diagnoseLogPerCallTimeout = 2 * time.Second
)

func fetchPreviousCrashLogs(ctx context.Context, cs kubernetes.Interface, ns string, pods []corev1.Pod) map[string][]string {
	prevLogs := map[string][]string{}
	if cs == nil || len(pods) == 0 {
		return prevLogs
	}
	type logTarget struct {
		pod       string
		container string
	}
	var targets []logTarget
	podLimit := min(len(pods), maxDiagnoseLogPods)
	for i := range podLimit {
		pod := &pods[i]
		for j := range pod.Status.ContainerStatuses {
			cst := &pod.Status.ContainerStatuses[j]
			if cst.RestartCount == 0 && cst.LastTerminationState.Terminated == nil {
				continue
			}
			targets = append(targets, logTarget{pod: pod.Name, container: cst.Name})
			if len(targets) >= maxDiagnoseLogContainers {
				break
			}
		}
		if len(targets) >= maxDiagnoseLogContainers {
			break
		}
	}
	if len(targets) == 0 {
		return prevLogs
	}

	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		sem = make(chan struct{}, diagnoseLogConcurrency)
	)
	tail := int64(50)
	for _, tgt := range targets {
		wg.Add(1)
		go func(t logTarget) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			callCtx, cancel := context.WithTimeout(ctx, diagnoseLogPerCallTimeout)
			defer cancel()
			rawLog, logErr := cs.CoreV1().Pods(ns).GetLogs(t.pod, &corev1.PodLogOptions{
				Container: t.container,
				Previous:  true,
				TailLines: &tail,
			}).DoRaw(callCtx)
			if logErr == nil && len(rawLog) > 0 {
				lines := strings.Split(strings.TrimRight(string(rawLog), "\n"), "\n")
				mu.Lock()
				prevLogs[t.pod+"/"+t.container] = lines
				mu.Unlock()
			}
		}(tgt)
	}
	wg.Wait()
	return prevLogs
}
