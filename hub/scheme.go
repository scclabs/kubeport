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

package hub

import (
	"fmt"

	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"

	apis "github.com/scclabs/kubeport/apis/scheme"
)

// ManagerScheme is the scheme the hub's management client is built with.
//
// apis.Scheme() carries kubeport's own groups and nothing else, because the
// apis module may not depend on client-go. The hub additionally reads one
// built-in object per Direct-mode cluster — the Secret holding that cluster's
// kubeconfig — so the built-in groups have to be there too. Without them every
// proxied call fails with "no kind is registered for the type v1.Secret",
// which reads like a Kubernetes problem and is a wiring one.
//
// It lives here rather than in cmd/kp-hub so it can be tested: the failure is
// invisible to every tier that starts the hub inside the cluster it manages,
// and the only test that can see it is one holding a Secret through a client
// built exactly this way.
func ManagerScheme() (*runtime.Scheme, error) {
	s := apis.Scheme()
	if err := clientgoscheme.AddToScheme(s); err != nil {
		return nil, fmt.Errorf("hub: register built-in kinds: %w", err)
	}
	return s, nil
}
