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

// Package controller holds the image reconcilers.
package controller

import (
	"fmt"
	"os"
	"strings"

	"k8s.io/client-go/kubernetes"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/scclabs/kubeport/modules/image/pkg/imagebuild"
)

// Kinds reconciled by this module, in registration order.
var Kinds = []string{"ClusterImage", "ImageRegistry", "ImageRepository", "ImageBuild"}

// Register installs the image controllers on mgr.
//
// It is deliberately the module's only entry point: cmd/ calls it, and
// nothing else may, so a binary composes modules without knowing their
// internals.
func Register(mgr ctrl.Manager) error {
	// Pin the helper before any build is admitted. Left at its default the
	// helper is `:latest`, so a control plane at v1.4.0 would run a helper from
	// whatever main last published and read a status shape it may no longer
	// understand. The value arrives from the chart's image tag, which is why it
	// is read here rather than compiled in.
	imagebuild.SetHelperImage(os.Getenv("KP_IMAGE_HELPER"))
	// Same shape for the HTTP exception: the deployment names the hosts, and
	// the default (unset) means every registry is spoken to over TLS.
	if hosts := os.Getenv("KP_PLAINTEXT_REGISTRIES"); hosts != "" {
		imagebuild.SetPlaintextRegistries(strings.Split(hosts, ","))
	}

	harborClient := NewHarborClient()
	// Record the build configuration once, in the process that will act on it.
	// Both values are read from the environment and forwarded into every build
	// pod, so "the helper says it has no plaintext registry" is answered here:
	// either this process never saw the setting, or it saw it and the pod did.
	ctrl.Log.WithName("image").WithValues(
		"helperImage", imagebuild.HelperImage,
		"plaintextRegistries", imagebuild.PlaintextRegistries,
	).Info("image module configured")
	if err := (&ClusterImageReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("clusterimage controller: %w", err)
	}
	if err := (&ImageRegistryReconciler{Client: mgr.GetClient(), Prober: harborClient}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("imageregistry controller: %w", err)
	}
	if err := (&ImageRepositoryReconciler{Client: mgr.GetClient(), Harbor: harborClient}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("imagerepository controller: %w", err)
	}
	// The build's failure reason IS its log tail, so the reconciler needs a
	// reader. Left nil — which is how it shipped — every failed build reported
	// `BuildFailed` with an empty message, and the only way to learn what the
	// helper said was to catch the pod before the reconciler deleted it.
	clientset, err := kubernetes.NewForConfig(mgr.GetConfig())
	if err != nil {
		return fmt.Errorf("build log reader: %w", err)
	}
	if err := (&ImageBuildReconciler{Client: mgr.GetClient(), Logs: podLogTail(clientset)}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("imagebuild controller: %w", err)
	}
	return nil
}

// KindList describes the module for kpctl schema and the console.
func KindList() []string {
	out := make([]string, 0, len(Kinds))
	for _, k := range Kinds {
		out = append(out, fmt.Sprintf("image.scclabs.dev/v1alpha1/%s", k))
	}
	return out
}
