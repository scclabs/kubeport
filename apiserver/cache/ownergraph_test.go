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

package cache

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/scclabs/kubeport/pkg/kinds"
)

func TestResolveTargetPod4HopTrainTaskAnd3HopLWS(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/namespaces/team-a/pods":
			_, _ = w.Write([]byte(`{
				"apiVersion":"v1","kind":"PodList",
				"items":[
					{
						"metadata":{
							"name":"run-1-worker-0-abc",
							"namespace":"team-a",
							"labels":{"batch.kubernetes.io/job-completion-index":"0","jobset.sigs.k8s.io/replicatedjob-name":"worker"},
							"ownerReferences":[{"apiVersion":"batch/v1","kind":"Job","name":"run-1-worker-0"}]
						},
						"spec":{"containers":[{"name":"trainer"}]},
						"status":{"phase":"Running"}
					},
					{
						"metadata":{
							"name":"run-1-worker-1-xyz",
							"namespace":"team-a",
							"labels":{"batch.kubernetes.io/job-completion-index":"1","jobset.sigs.k8s.io/replicatedjob-name":"worker"},
							"ownerReferences":[{"apiVersion":"batch/v1","kind":"Job","name":"run-1-worker-0"}]
						},
						"spec":{"containers":[{"name":"trainer"}]},
						"status":{"phase":"Running"}
					},
					{
						"metadata":{
							"name":"llm-1-0-1",
							"namespace":"team-a",
							"labels":{"leaderworkerset.sigs.k8s.io/worker-index":"1","leaderworkerset.sigs.k8s.io/group-index":"0"},
							"ownerReferences":[{"apiVersion":"apps/v1","kind":"StatefulSet","name":"llm-1-0"}]
						},
						"spec":{"containers":[{"name":"vllm"}]},
						"status":{"phase":"Running"}
					}
				]
			}`))
		case "/apis/batch/v1/namespaces/team-a/jobs":
			_, _ = w.Write([]byte(`{
				"apiVersion":"batch/v1","kind":"JobList",
				"items":[{
					"metadata":{
						"name":"run-1-worker-0","namespace":"team-a",
						"ownerReferences":[{"apiVersion":"jobset.x-k8s.io/v1alpha2","kind":"JobSet","name":"run-1-js"}]
					}
				}]
			}`))
		case "/apis/jobset.x-k8s.io/v1alpha2/namespaces/team-a/jobsets":
			_, _ = w.Write([]byte(`{
				"apiVersion":"jobset.x-k8s.io/v1alpha2","kind":"JobSetList",
				"items":[{
					"metadata":{
						"name":"run-1-js","namespace":"team-a",
						"ownerReferences":[{"apiVersion":"trainer.kubeflow.org/v1alpha1","kind":"TrainJob","name":"run-1-tj"}]
					}
				}]
			}`))
		case "/apis/trainer.kubeflow.org/v1alpha1/namespaces/team-a/trainjobs":
			_, _ = w.Write([]byte(`{
				"apiVersion":"trainer.kubeflow.org/v1alpha1","kind":"TrainJobList",
				"items":[{
					"metadata":{
						"name":"run-1-tj","namespace":"team-a",
						"ownerReferences":[{"apiVersion":"training.scclabs.dev/v1alpha1","kind":"TrainTask","name":"run-1"}]
					}
				}]
			}`))
		case "/apis/apps/v1/namespaces/team-a/statefulsets":
			_, _ = w.Write([]byte(`{
				"apiVersion":"apps/v1","kind":"StatefulSetList",
				"items":[{
					"metadata":{
						"name":"llm-1-0","namespace":"team-a",
						"ownerReferences":[{"apiVersion":"leaderworkerset.x-k8s.io/v1","kind":"LeaderWorkerSet","name":"llm-1-lws"}]
					}
				}]
			}`))
		case "/apis/leaderworkerset.x-k8s.io/v1/namespaces/team-a/leaderworkersets":
			_, _ = w.Write([]byte(`{
				"apiVersion":"leaderworkerset.x-k8s.io/v1","kind":"LeaderWorkerSetList",
				"items":[{
					"metadata":{
						"name":"llm-1-lws","namespace":"team-a",
						"ownerReferences":[{"apiVersion":"inference.scclabs.dev/v1alpha1","kind":"InferenceDeployment","name":"llm-1"}]
					}
				}]
			}`))
		default:
			_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"List","items":[]}`))
		}
	}))
	defer srv.Close()

	cfg := &rest.Config{Host: srv.URL}
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cat := kinds.NewCatalog(
		kinds.Kind{Name: "traintask", Kind: "TrainTask", Group: "training.scclabs.dev", Version: "v1alpha1", Plural: "traintasks", Namespaced: true},
		kinds.Kind{Name: "inferencedeployment", Kind: "InferenceDeployment", Group: "inference.scclabs.dev", Version: "v1alpha1", Plural: "inferencedeployments", Namespaced: true},
		kinds.Kind{Name: "jobset", Kind: "JobSet", Group: "jobset.x-k8s.io", Version: "v1alpha2", Plural: "jobsets", Namespaced: true},
		kinds.Kind{Name: "trainjob", Kind: "TrainJob", Group: "trainer.kubeflow.org", Version: "v1alpha1", Plural: "trainjobs", Namespaced: true},
		kinds.Kind{Name: "leaderworkerset", Kind: "LeaderWorkerSet", Group: "leaderworkerset.x-k8s.io", Version: "v1", Plural: "leaderworkersets", Namespaced: true},
	)
	st := NewStore(&StoreConfig{Kinds: cat, Dynamic: dyn, Clientset: cs})

	// 4-hop TrainTask -> TrainJob -> JobSet -> Job -> Pod with rank=1 and role=worker
	ttKind, _ := cat.Lookup("TrainTask")
	rank1 := int32(1)
	podTrain, err := st.ResolveTargetPod(t.Context(), cs, &ttKind, "run-1", "team-a", "", "worker", &rank1, nil, true)
	if err != nil || podTrain.Name != "run-1-worker-1-xyz" {
		t.Fatalf("4-hop TrainTask pod = (%v, %v), want run-1-worker-1-xyz", podTrain, err)
	}

	// 3-hop InferenceDeployment -> LeaderWorkerSet -> StatefulSet -> Pod with replica=0 rank=1
	infKind, _ := cat.Lookup("InferenceDeployment")
	rep0 := int32(0)
	podInf, err := st.ResolveTargetPod(t.Context(), cs, &infKind, "llm-1", "team-a", "", "", &rank1, &rep0, true)
	if err != nil || podInf.Name != "llm-1-0-1" {
		t.Fatalf("3-hop InferenceDeployment pod = (%v, %v), want llm-1-0-1", podInf, err)
	}
}
