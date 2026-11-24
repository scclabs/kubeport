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

	"k8s.io/client-go/rest"
)

// Version is the API server build, injected with -ldflags at release time.
var Version = "dev"

// clusterTransport picks and caches the RoundTripper for a cluster.
//
// A tunnel config already carries its own transport; a direct config builds
// one the first time it is used, which is also where the bearer token from the
// kubeconfig is applied.
func (s *Server) clusterTransport(rm *remote) http.RoundTripper {
	if rm.config.Transport != nil {
		return rm.config.Transport
	}
	s.transportMu.Lock()
	defer s.transportMu.Unlock()
	if s.localTR != nil {
		return s.localTR
	}
	tr, err := rest.TransportFor(rm.config)
	if err != nil {
		return &failingTransport{err: err}
	}
	s.localTR = tr
	return tr
}

type failingTransport struct{ err error }

func (f *failingTransport) RoundTrip(*http.Request) (*http.Response, error) { return nil, f.err }
