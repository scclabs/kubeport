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

// Package k8sproxy implements the zero-translation whitelisted Kubernetes API
// passthrough mounted at both the concise REST aggregation paths
// (/v1/[namespaces/{namespace}/]{resource}[/{name}[/status]]) and the raw
// Kubernetes path alias (/v1/k8s/...).
//
// Every request is authenticated by kubeport, constrained to the explicit
// GVR/verb table below, namespace-isolated via Principal.AllowsNamespace, and
// stamped with an audit annotation on creation. Business logic and field
// translation stay in the downstream operators; secrets, pods, nodes,
// namespaces, RBAC, admission and certificate APIs are never exposed.
package k8sproxy

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/identity"
)

// ErrUnknownResource is returned by ParseAggregatedPath when the plural
// resource segment does not match any whitelisted rule.
var ErrUnknownResource = errors.New("unknown kubernetes resource")

// Rule describes one resource exposed through the passthrough. Writes covers
// POST/PUT/PATCH/DELETE; reads are GET/HEAD (including watch) and are always
// allowed for a listed rule. When AdminWriteOnly is true, writes require a
// cluster-admin Principal even for namespaced resources.
type Rule struct {
	Group          string
	Version        string
	Resource       string
	Namespaced     bool
	Writes         bool
	AdminWriteOnly bool
}

// rules is the complete passthrough surface. It is derived from
// contracts/crds/manifest.yaml and enforced by test/boundary: any new subchart
// CRD fails the boundary test until explicitly classified here.
//
// Deliberate omissions: secrets, pods, nodes, serviceaccounts, namespaces,
// RBAC, admission and certificate APIs are never listed.
var rules = []Rule{
	// Core — namespace-scoped PVCs for volume lifecycle.
	{Group: "", Version: "v1", Resource: "persistentvolumeclaims", Namespaced: true, Writes: true},

	// datadock.scclabs.dev — cluster-scoped dataset catalog (admin-only).
	{Group: "datadock.scclabs.dev", Version: "v1alpha1", Resource: "clusterdatasetpools", Writes: true, AdminWriteOnly: true},
	{Group: "datadock.scclabs.dev", Version: "v1alpha1", Resource: "clusterdatasets", Writes: true, AdminWriteOnly: true},

	// devbox.scclabs.dev
	{Group: "devbox.scclabs.dev", Version: "v1alpha1", Resource: "devboxes", Namespaced: true, Writes: true},
	{Group: "devbox.scclabs.dev", Version: "v1alpha1", Resource: "devboxcommits", Namespaced: true, Writes: true},
	{Group: "devbox.scclabs.dev", Version: "v1alpha1", Resource: "imageprewarms", Writes: true, AdminWriteOnly: true},

	// fileserver.scclabs.dev
	{Group: "fileserver.scclabs.dev", Version: "v1alpha1", Resource: "fileservers", Namespaced: true, Writes: true},

	// imgbuild.scclabs.dev
	{Group: "imgbuild.scclabs.dev", Version: "v1alpha1", Resource: "imagebuilds", Namespaced: true, Writes: true},

	// infer.scclabs.dev
	{Group: "infer.scclabs.dev", Version: "v1alpha1", Resource: "inferenceservices", Namespaced: true, Writes: true},
	{Group: "infer.scclabs.dev", Version: "v1alpha1", Resource: "lorabindings", Namespaced: true, Writes: true},
	{Group: "infer.scclabs.dev", Version: "v1alpha1", Resource: "modelroutes", Namespaced: true, Writes: true},
	{Group: "infer.scclabs.dev", Version: "v1alpha1", Resource: "rolloutchannels", Namespaced: true, Writes: true},
	{Group: "infer.scclabs.dev", Version: "v1alpha1", Resource: "tokenratelimitpolicies", Namespaced: true, Writes: true},

	// metering.scclabs.dev — billing/usage records are strictly read-only.
	{Group: "metering.scclabs.dev", Version: "v1alpha1", Resource: "resourcemeters", Namespaced: true},
	{Group: "metering.scclabs.dev", Version: "v1alpha1", Resource: "resourceusages", Namespaced: true},

	// modelhub.scclabs.dev
	{Group: "modelhub.scclabs.dev", Version: "v1alpha1", Resource: "modelartifacts", Namespaced: true, Writes: true},
	{Group: "modelhub.scclabs.dev", Version: "v1alpha1", Resource: "modelcaches", Namespaced: true, Writes: true},
	{Group: "modelhub.scclabs.dev", Version: "v1alpha1", Resource: "modelexports", Namespaced: true, Writes: true},
	{Group: "modelhub.scclabs.dev", Version: "v1alpha1", Resource: "modelrepositories", Namespaced: true, Writes: true},

	// sshgw.scclabs.dev — gateway infrastructure is admin-writable; routes are namespace-writable.
	{Group: "sshgw.scclabs.dev", Version: "v1alpha1", Resource: "sshgatewayclasses", Writes: true, AdminWriteOnly: true},
	{Group: "sshgw.scclabs.dev", Version: "v1alpha1", Resource: "sshgateways", Namespaced: true, Writes: true, AdminWriteOnly: true},
	{Group: "sshgw.scclabs.dev", Version: "v1alpha1", Resource: "sshroutes", Namespaced: true, Writes: true},

	// trainjob.scclabs.dev
	{Group: "trainjob.scclabs.dev", Version: "v1alpha1", Resource: "benchmarksuites", Namespaced: true, Writes: true},
	{Group: "trainjob.scclabs.dev", Version: "v1alpha1", Resource: "traintaskgroups", Namespaced: true, Writes: true},
	{Group: "trainjob.scclabs.dev", Version: "v1alpha1", Resource: "traintasks", Namespaced: true, Writes: true},

	// workspace.scclabs.dev — cluster-scoped (admin-only).
	{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "instancetypes", Writes: true, AdminWriteOnly: true},
	{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "resourcepools", Writes: true, AdminWriteOnly: true},
	{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "workspaces", Writes: true, AdminWriteOnly: true},
}

// Rules returns a copy of the passthrough table for tests and documentation.
func Rules() []Rule {
	out := make([]Rule, len(rules))
	copy(out, rules)
	return out
}

// Lookup returns the rule for an exact group/version/resource triple.
func Lookup(group, version, resource string) (Rule, bool) {
	for _, r := range rules {
		if r.Group == group && r.Version == version && r.Resource == resource {
			return r, true
		}
	}
	return Rule{}, false
}

// LookupByResource resolves a plural resource name (unique across the
// passthrough table) to its Rule.
func LookupByResource(resource string) (Rule, bool) {
	for _, r := range rules {
		if r.Resource == resource {
			return r, true
		}
	}
	return Rule{}, false
}

// PathInfo is a parsed Kubernetes resource path.
type PathInfo struct {
	Group       string
	Version     string
	Resource    string
	Namespace   string
	Name        string
	Subresource string
}

// UpstreamPath constructs the canonical Kubernetes API server path for info.
func (info *PathInfo) UpstreamPath() string {
	var b strings.Builder
	if info.Group == "" {
		b.WriteString("/api/")
		b.WriteString(info.Version)
	} else {
		b.WriteString("/apis/")
		b.WriteString(info.Group)
		b.WriteByte('/')
		b.WriteString(info.Version)
	}
	if info.Namespace != "" {
		b.WriteString("/namespaces/")
		b.WriteString(info.Namespace)
	}
	b.WriteByte('/')
	b.WriteString(info.Resource)
	if info.Name != "" {
		b.WriteByte('/')
		b.WriteString(info.Name)
	}
	if info.Subresource != "" {
		b.WriteByte('/')
		b.WriteString(info.Subresource)
	}
	return b.String()
}

// ParsePath parses the Kubernetes path that follows the gateway prefix, for
// example "/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes/box1".
// Only resource paths are accepted; discovery, /openapi and proxy targets are
// rejected.
func ParsePath(raw string) (PathInfo, error) {
	trimmed := strings.Trim(raw, "/")
	if trimmed == "" {
		return PathInfo{}, fmt.Errorf("empty kubernetes path")
	}
	segs := strings.Split(trimmed, "/")
	for _, s := range segs {
		if s == "" || s == "." || s == ".." {
			return PathInfo{}, fmt.Errorf("invalid path segment %q", s)
		}
	}

	var info PathInfo
	switch {
	case len(segs) >= 2 && segs[0] == "api" && segs[1] == "v1":
		info.Version = "v1"
		segs = segs[2:]
	case len(segs) >= 3 && segs[0] == "apis":
		info.Group, info.Version = segs[1], segs[2]
		segs = segs[3:]
	default:
		return PathInfo{}, fmt.Errorf("only /api/v1 and /apis/{group}/{version} resource paths are exposed")
	}

	if len(segs) >= 2 && segs[0] == "namespaces" {
		info.Namespace = segs[1]
		segs = segs[2:]
	}
	if len(segs) < 1 || len(segs) > 3 {
		return PathInfo{}, fmt.Errorf("expected {resource}[/{name}[/{subresource}]] after the API prefix")
	}
	info.Resource = segs[0]
	if len(segs) >= 2 {
		info.Name = segs[1]
	}
	if len(segs) == 3 {
		info.Subresource = segs[2]
	}
	return info, nil
}

// ParseAggregatedPath parses a concise kubeport REST path under /v1:
//   - /v1/namespaces/{namespace}/{resource}[/{name}[/{subresource}]]
//   - /v1/{resource}[/{name}[/{subresource}]]
//
// It resolves the plural resource against the passthrough rule table to populate
// Group and Version.
func ParseAggregatedPath(raw string) (PathInfo, error) {
	trimmed := strings.Trim(raw, "/")
	if trimmed == "" {
		return PathInfo{}, fmt.Errorf("empty path")
	}
	segs := strings.Split(trimmed, "/")
	for _, s := range segs {
		if s == "" || s == "." || s == ".." {
			return PathInfo{}, fmt.Errorf("invalid path segment %q", s)
		}
	}
	if segs[0] == "v1" {
		segs = segs[1:]
	}
	if len(segs) == 0 {
		return PathInfo{}, fmt.Errorf("missing resource segment")
	}

	var info PathInfo
	if segs[0] == "namespaces" {
		if len(segs) < 3 {
			return PathInfo{}, fmt.Errorf("expected /v1/namespaces/{namespace}/{resource}[/{name}[/{subresource}]]")
		}
		info.Namespace = segs[1]
		segs = segs[2:]
	}
	if len(segs) < 1 || len(segs) > 3 {
		return PathInfo{}, fmt.Errorf("expected {resource}[/{name}[/{subresource}]]")
	}
	rule, ok := LookupByResource(segs[0])
	if !ok {
		return PathInfo{}, fmt.Errorf("%w: %s", ErrUnknownResource, segs[0])
	}
	info.Group = rule.Group
	info.Version = rule.Version
	info.Resource = rule.Resource
	if len(segs) >= 2 {
		info.Name = segs[1]
	}
	if len(segs) == 3 {
		info.Subresource = segs[2]
	}
	return info, nil
}

// Validate checks the parsed path and HTTP method against the table and the
// caller's namespace scope. A nil return means the request may proceed.
func Validate(info *PathInfo, method string, p *identity.Principal) *api.Error {
	rule, ok := Lookup(info.Group, info.Version, info.Resource)
	if !ok {
		return api.Forbidden(
			fmt.Sprintf("%s/%s %q is not exposed by the Kubernetes passthrough", info.Group, info.Version, info.Resource),
			"check GET /v1/openapi.json for supported resources",
		)
	}

	if info.Subresource != "" && info.Subresource != "status" {
		return api.Forbidden("subresource "+info.Subresource+" is not exposed", "only the status subresource is readable")
	}
	if info.Subresource == "status" && method != http.MethodGet && method != http.MethodHead {
		return api.Forbidden("the status subresource is read-only", "write the resource's spec instead")
	}

	if rule.Namespaced {
		if info.Namespace == "" {
			if info.Name == "" && info.Subresource == "" && (method == http.MethodGet || method == http.MethodHead) {
				if !p.IsClusterAdmin() {
					return api.Forbidden(
						"caller "+p.QualifiedUser()+" cannot list "+info.Resource+" across all namespaces",
						"specify a namespace: /v1/namespaces/{namespace}/"+info.Resource,
					)
				}
			} else {
				return api.BadRequest(
					"namespace is required for "+info.Resource,
					"use /v1/namespaces/{namespace}/"+info.Resource+"...",
				)
			}
		} else if !p.AllowsNamespace(info.Namespace) {
			return api.Forbidden("caller "+p.QualifiedUser()+" is not allowed in namespace "+info.Namespace, "")
		}
	} else {
		if info.Namespace != "" {
			return api.BadRequest(info.Resource+" is cluster-scoped; remove the namespaces path segment", "")
		}
		if !p.IsClusterAdmin() {
			return api.Forbidden("caller "+p.QualifiedUser()+" cannot access cluster-scoped "+info.Resource, "cluster-admin scope is required")
		}
	}

	if err := checkMethod(info, rule, method, p); err != nil {
		return err
	}
	return nil
}

func checkMethod(info *PathInfo, rule Rule, method string, p *identity.Principal) *api.Error {
	switch method {
	case http.MethodGet, http.MethodHead:
		return nil
	}
	if !rule.Writes {
		return api.Forbidden(info.Resource+" is read-only through the Kubernetes passthrough", "")
	}
	if rule.AdminWriteOnly && !p.IsClusterAdmin() {
		return api.Forbidden("caller "+p.QualifiedUser()+" cannot modify "+info.Resource, "cluster-admin scope is required")
	}
	if info.Subresource != "" {
		return api.Forbidden("writes to subresources are not exposed", "write the resource's spec instead")
	}
	switch method {
	case http.MethodPost:
		if info.Name != "" {
			return api.BadRequest("POST targets a collection; remove the resource name", "")
		}
	case http.MethodPut, http.MethodPatch, http.MethodDelete:
		if info.Name == "" {
			return api.BadRequest(method+" requires a resource name", "")
		}
	default:
		return &api.Error{
			Status:  http.StatusMethodNotAllowed,
			Code:    api.CodeMethodNotAllowed,
			Message: "method " + method + " is not exposed by the Kubernetes passthrough",
		}
	}
	return nil
}
