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
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/scclabs/kubeport/apis/wellknown"
)

// The hub reads a kubeconfig out of a Secret for every Direct-mode cluster, so
// a management scheme without corev1 makes every proxied call fail with "no
// kind is registered for the type v1.Secret". That is exactly what the fleet
// tier caught, and no tier that runs the hub inside the cluster it manages can
// catch it — so it is asserted here, on a client built the way the binary
// builds it.
func TestManagerSchemeHoldsASecret(t *testing.T) {
	scheme, err := ManagerScheme()
	if err != nil {
		t.Fatalf("ManagerScheme: %v", err)
	}
	sec := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: wellknown.HubNamespace, Name: "az1-kubeconfig"},
		Data:       map[string][]byte{"kubeconfig": []byte("apiVersion: v1\nkind: Config\n")},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(sec).Build()

	var got corev1.Secret
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: wellknown.HubNamespace, Name: "az1-kubeconfig"}, &got); err != nil {
		t.Fatalf("read a Secret through the hub's scheme: %v", err)
	}
	if len(got.Data["kubeconfig"]) == 0 {
		t.Fatal("secret round-trip lost its data")
	}
}
