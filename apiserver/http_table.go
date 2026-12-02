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
	"net/http"

	"github.com/scclabs/kubeport/apiserver/server"
)

// Routes returns the API server's endpoint table as data.
func (s *Server) Routes() server.Routes {
	return server.Routes{
		Health:       s.health,
		Ready:        s.ready,
		JWKS:         s.jwks,
		STSToken:     s.stsToken,
		Version:      s.version,
		Capabilities: s.capabilities,
		OpenAPI:      http.HandlerFunc(s.serveOpenAPI),
		Whoami:       s.whoami,
		AuthVerify:   s.authVerify,

		Overview:          s.overview,
		NamespaceOverview: s.namespaceOverview,

		InstanceTypes:     s.handlers.InstanceTypes,
		StorageClasses:    s.handlers.StorageClasses,
		Usage:             s.handlers.Usage,
		PublicImages:      s.handlers.PublicImages,
		ImageRepositories: s.handlers.ImageRepositories,
		ImageQuota:        s.handlers.ImageQuota,
		Volumes:           s.handlers.VolumeOps,

		DevBoxes:          s.handlers.WorkloadOps("devboxes"),
		ImageBuilds:       s.handlers.WorkloadOps("imagebuilds"),
		TrainTasks:        s.handlers.WorkloadOps("traintasks"),
		TrainTaskGroups:   s.handlers.WorkloadOps("traintaskgroups"),
		Benchmarks:        s.handlers.WorkloadOps("benchmarks"),
		InferenceServices: s.handlers.WorkloadOps("inferenceservices"),

		// Whitelisted zero-translation Kubernetes aggregation (/v1/{resource},
		// /v1/namespaces/{ns}/{resource}) and raw path alias (/v1/k8s/...).
		K8sProxy:   s.k8sProxy,
		Aggregated: s.aggregated,

		ConsoleDir:     s.cfg.ConsoleDir,
		InspectorFile:  s.cfg.InspectorFile,
		DisableConsole: s.cfg.DisableConsole,
		MapError:       FromAPI,
		Middlewares:    []func(http.Handler) http.Handler{s.guard.Middleware},
	}
}
