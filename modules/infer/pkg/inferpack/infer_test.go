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

package inferpack

import (
	"slices"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	inferv1alpha1 "github.com/scclabs/kubeport/apis/infer/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

func testService() *inferv1alpha1.InferService {
	return &inferv1alpha1.InferService{
		ObjectMeta: metav1.ObjectMeta{Name: "qwen", Namespace: "acme", Generation: 3},
		Spec: inferv1alpha1.InferServiceSpec{
			Workspace:    "acme",
			Image:        "harbor.example.com/acme/vllm:0.7",
			Model:        "qwen-72b",
			ModelVersion: "qwen-72b/v1",
			ResourcePool: "h800",
			InstanceType: "1xh800",
			Replicas:     2,
			Args:         []string{"--max-model-len", "32768"},
		},
	}
}

func testFlavor() *workspacev1alpha1.InstanceTypeSpec {
	gpu := int32(1)
	return &workspacev1alpha1.InstanceTypeSpec{CPU: 16, Memory: "128Gi", GPU: &gpu, GPUType: "H800"}
}

func TestDefaultsComeFromSpec(t *testing.T) {
	svc := testService()
	if Port(svc) != 8000 {
		t.Fatalf("port = %d", Port(svc))
	}
	if ServePath(svc) != "/health" {
		t.Fatalf("path = %q", ServePath(svc))
	}
	svc.Spec.Port = 9000
	if ServiceURL(svc) != "http://qwen.acme.svc:9000" {
		t.Fatalf("url = %q", ServiceURL(svc))
	}
}

func TestReplicaPodMountsModelAndPublishesPorts(t *testing.T) {
	svc := testService()
	svc.Spec.Volumes = []inferv1alpha1.InferVolume{
		{Kind: "sharedVolume", Name: "weights", MountPath: "/mnt/weights"},
	}
	pool := &workspacev1alpha1.ResourcePoolSpec{
		NodeSelector: map[string]string{"pool": "h800"},
	}
	pod := PodWithOptions(svc, &PodBuildOptions{Pool: pool, InstanceType: testFlavor(), Replica: 1, Revision: "3"})
	if pod.Name != "qwen-1" || pod.Namespace != "acme" {
		t.Fatalf("pod = %s/%s", pod.Namespace, pod.Name)
	}
	if pod.Labels["kubeport.scclabs.dev/service"] != "qwen" {
		t.Fatalf("labels = %v", pod.Labels)
	}
	if pod.Labels["kubeport.scclabs.dev/revision"] != "3" {
		t.Fatalf("revision label = %q", pod.Labels["kubeport.scclabs.dev/revision"])
	}
	if pod.Labels[wellknown.LabelWorkloadKind] != "infer" {
		t.Fatalf("kind label = %q", pod.Labels[wellknown.LabelWorkloadKind])
	}
	if pod.Spec.NodeSelector["pool"] != "h800" {
		t.Fatalf("pool nodeSelector not merged: %v", pod.Spec.NodeSelector)
	}
	var foundModel, foundShared, foundShm bool
	for _, v := range pod.Spec.Volumes {
		if v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == "kp-modelversion-qwen-72b-v1" {
			foundModel = true
		}
		if v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == "kp-sharedvolume-weights" {
			foundShared = true
		}
		if v.Name == "dshm" && v.EmptyDir != nil {
			foundShm = true
		}
	}
	if !foundModel {
		t.Fatalf("model claim not mounted: %v", pod.Spec.Volumes)
	}
	if !foundShared {
		t.Fatalf("sharedVolume claim must be lowercased: %v", pod.Spec.Volumes)
	}
	if !foundShm {
		t.Fatal("infer pod must mount /dev/shm")
	}
	if pod.Spec.Containers[0].StartupProbe == nil {
		t.Fatal("serving pods must declare a startup probe for cold model loads")
	}
	if pod.Spec.Containers[0].ReadinessProbe == nil {
		t.Fatal("serving pods must gate readiness on the server")
	}
	if pod.Spec.Containers[0].Lifecycle == nil || pod.Spec.Containers[0].Lifecycle.PreStop == nil {
		t.Fatal("serving pods must configure a preStop drain hook")
	}
	if pod.Spec.Containers[0].Env[0].Name == "" {
		t.Fatal("env must be populated")
	}
}

func TestServerEnvCarriesModelAndParallelism(t *testing.T) {
	svc := testService()
	svc.Spec.Env = map[string]string{"CUDA_VISIBLE_DEVICES": "0"}
	svc.Spec.Distributed = &inferv1alpha1.DistributedInferenceSpec{
		Workers: 4, Parallelism: "tensor", TensorParallelSize: 4,
	}
	env := serverEnvWithOptions(svc, svc.Spec.ModelVersion, "", nil)
	if env["KP_MODEL"] != "qwen-72b" || env["KP_MODEL_VERSION"] != "qwen-72b/v1" {
		t.Fatalf("model env = %v", env)
	}
	if env["KP_WORKERS"] != "4" || env["KP_TENSOR_PARALLEL_SIZE"] != "4" {
		t.Fatalf("parallelism env = %v", env)
	}
	if env["CUDA_VISIBLE_DEVICES"] != "0" {
		t.Fatal("user env must survive")
	}
}

func TestServiceSelectsReplicas(t *testing.T) {
	svc := ServiceFor(testService(), false)
	if svc.Name != "qwen" || svc.Namespace != "acme" {
		t.Fatalf("service = %s/%s", svc.Namespace, svc.Name)
	}
	if svc.Spec.Selector["kubeport.scclabs.dev/service"] != "qwen" {
		t.Fatalf("selector = %v", svc.Spec.Selector)
	}
	if len(svc.Spec.Ports) != 1 || svc.Spec.Ports[0].Port != 8000 {
		t.Fatalf("ports = %v", svc.Spec.Ports)
	}
}

func TestLeaderWorkerSetNeedsDistributed(t *testing.T) {
	if LeaderWorkerSetWithOptions(testService(), &PodBuildOptions{}, false) != nil {
		t.Fatal("a single-node service must not create an LWS")
	}
	svc := testService()
	svc.Spec.Distributed = &inferv1alpha1.DistributedInferenceSpec{Workers: 3, Parallelism: "pipeline"}
	lws := LeaderWorkerSetWithOptions(svc, &PodBuildOptions{}, false)
	if lws == nil {
		t.Fatal("distributed service needs an LWS")
	}
	size, _, _ := unstructured.NestedInt64(lws.Object, "spec", "leaderWorkerTemplate", "size")
	if size != 4 {
		t.Fatalf("lws size = %d, want leader + 3 workers", size)
	}
	replicas, _, _ := unstructured.NestedInt64(lws.Object, "spec", "replicas")
	if replicas != 2 {
		t.Fatalf("lws replicas = %d", replicas)
	}
}

func TestReplicasHonoursAutoscalingFloor(t *testing.T) {
	svc := testService()
	svc.Spec.Replicas = 0
	svc.Spec.Autoscaling = &inferv1alpha1.InferAutoscalingSpec{MinReplicas: 2, MaxReplicas: 8}
	if got := Replicas(svc, false); got != 2 {
		t.Fatalf("Replicas = %d, want the autoscaling floor", got)
	}
	if got := Replicas(svc, true); got != 0 {
		t.Fatalf("scaled-down Replicas = %d", got)
	}
}

func TestPhase(t *testing.T) {
	cases := []struct {
		desired, ready, total int32
		want                  string
	}{
		{0, 0, 0, wellknown.PhaseStopped},
		{2, 0, 0, "Deploying"},
		{2, 2, 2, wellknown.PhaseRunning},
		{2, 1, 2, "Degraded"},
	}
	for _, tc := range cases {
		if got := Phase(tc.desired, tc.ready, tc.total); got != tc.want {
			t.Fatalf("Phase(%d,%d,%d) = %q, want %q", tc.desired, tc.ready, tc.total, got, tc.want)
		}
	}
}

func TestInferPodAndLWSWireKueueQueueAndPriorityOnDefaultScheduler(t *testing.T) {
	svc := testService()
	svc.Spec.Queue = "acme-shared"
	svc.Spec.Priority = "kp-infer-high"
	svc.Spec.Distributed = &inferv1alpha1.DistributedInferenceSpec{Workers: 1, Parallelism: "tensor", TensorParallelSize: 8}

	pod := PodWithOptions(svc, &PodBuildOptions{InstanceType: testFlavor(), Revision: "1"})
	if pod.Spec.SchedulerName != "" {
		t.Fatalf("SchedulerName = %q, want empty (default kube-scheduler)", pod.Spec.SchedulerName)
	}
	if pod.Labels[wellknown.LabelQueue] != "acme-shared" || pod.Labels[wellknown.LabelKueueQueueName] != "acme-shared" {
		t.Fatalf("pod queue labels = %v", pod.Labels)
	}
	if pod.Spec.PriorityClassName != "kp-infer-high" {
		t.Fatalf("pod PriorityClassName = %q, want kp-infer-high", pod.Spec.PriorityClassName)
	}

	lws := LeaderWorkerSetWithOptions(svc, &PodBuildOptions{InstanceType: testFlavor(), Revision: "1"}, false)
	if lws.GetLabels()[wellknown.LabelKueueQueueName] != "acme-shared" {
		t.Fatalf("LWS queue label = %v", lws.GetLabels())
	}
	leaderPriority, _, _ := unstructured.NestedString(lws.Object, "spec", "leaderWorkerTemplate", "leaderTemplate", "spec", "priorityClassName")
	workerPriority, _, _ := unstructured.NestedString(lws.Object, "spec", "leaderWorkerTemplate", "workerTemplate", "spec", "priorityClassName")
	if leaderPriority != "kp-infer-high" || workerPriority != "kp-infer-high" {
		t.Fatalf("LWS priorityClassName = leader:%q worker:%q", leaderPriority, workerPriority)
	}
	// Headless LWS worker pods must not carry HTTP probes or container ports.
	workerProbes, _, _ := unstructured.NestedMap(lws.Object, "spec", "leaderWorkerTemplate", "workerTemplate", "spec", "containers")
	_ = workerProbes
	containers, _, _ := unstructured.NestedSlice(lws.Object, "spec", "leaderWorkerTemplate", "workerTemplate", "spec", "containers")
	if len(containers) > 0 {
		c0, _ := containers[0].(map[string]any)
		for _, k := range []string{"livenessProbe", "readinessProbe", "startupProbe", "ports"} {
			if _, ok := c0[k]; ok {
				t.Fatalf("LWS workerTemplate must strip HTTP %s", k)
			}
		}
	}

	// Verify 5-field cron ShouldScaleDown window evaluation (explicit UTC and default Asia/Shanghai).
	sched := &inferv1alpha1.InferScheduleSpec{ScaleDownCron: "0 20 * * *", ScaleUpCron: "0 8 * * *", Timezone: "UTC"}
	if !ShouldScaleDown(sched, time.Date(2026, 6, 1, 22, 0, 0, 0, time.UTC)) {
		t.Fatal("expected ShouldScaleDown=true at 22:00 UTC inside 20:00..08:00 window")
	}
	if ShouldScaleDown(sched, time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)) {
		t.Fatal("expected ShouldScaleDown=false at 10:00 UTC outside 20:00..08:00 window")
	}
	schedDefault := &inferv1alpha1.InferScheduleSpec{ScaleDownCron: "0 20 * * *", ScaleUpCron: "0 8 * * *"}
	// 14:00 UTC = 22:00 Asia/Shanghai (inside 20:00..08:00); 02:00 UTC = 10:00 Asia/Shanghai (outside).
	if !ShouldScaleDown(schedDefault, time.Date(2026, 6, 1, 14, 0, 0, 0, time.UTC)) {
		t.Fatal("expected ShouldScaleDown=true at 22:00 Asia/Shanghai (14:00 UTC) with empty timezone")
	}
	if ShouldScaleDown(schedDefault, time.Date(2026, 6, 1, 2, 0, 0, 0, time.UTC)) {
		t.Fatal("expected ShouldScaleDown=false at 10:00 Asia/Shanghai (02:00 UTC) with empty timezone")
	}
}

func TestContainerParityPortsProbesPreemptibleAndRevisionStability(t *testing.T) {
	svc := testService()
	svc.Spec.Command = []string{"python3", "-m", "vllm.entrypoints.openai.api_server"}
	svc.Spec.Ports = []inferv1alpha1.InferPort{
		{Name: "metrics", Port: 9090, Protocol: "TCP", Metrics: true, MetricsPath: "/metrics"},
	}
	svc.Spec.Probes = &inferv1alpha1.InferProbesSpec{
		Readiness: &inferv1alpha1.InferProbeSpec{Path: "/ready", PeriodSeconds: 5},
		Liveness:  &inferv1alpha1.InferProbeSpec{Disabled: true},
	}
	svc.Spec.AllowPreemptible = true

	pool := &workspacev1alpha1.ResourcePoolSpec{Provisioning: wellknown.ProvisioningIaaSSpot}
	h1 := PodRevisionHashWithQueue(svc, "", pool, testFlavor(), nil, nil, "")

	pod := PodWithOptions(svc, &PodBuildOptions{Pool: pool, InstanceType: testFlavor(), Revision: h1})
	if !slices.Equal(pod.Spec.Containers[0].Command, svc.Spec.Command) {
		t.Fatalf("command = %v", pod.Spec.Containers[0].Command)
	}
	if len(pod.Spec.Containers[0].Ports) != 2 || pod.Spec.Containers[0].Ports[1].ContainerPort != 9090 {
		t.Fatalf("ports = %+v", pod.Spec.Containers[0].Ports)
	}
	if pod.Annotations["prometheus.io/scrape"] != "true" || pod.Annotations["prometheus.io/port"] != "9090" {
		t.Fatalf("prometheus annotations = %v", pod.Annotations)
	}
	if pod.Spec.Containers[0].ReadinessProbe.HTTPGet.Path != "/ready" || pod.Spec.Containers[0].LivenessProbe != nil {
		t.Fatalf("probes = ready:%+v live:%+v", pod.Spec.Containers[0].ReadinessProbe, pod.Spec.Containers[0].LivenessProbe)
	}
	if pod.Labels[wellknown.LabelBillingMode] != wellknown.BillingSpot || pod.Spec.PriorityClassName != wellknown.PrioritySpotOpportunistic {
		t.Fatalf("allowPreemptible QoS = %v / %q", pod.Labels, pod.Spec.PriorityClassName)
	}

	// Non-pod fields (isolatedPods, llmRouting, schedule, rollout, paused) must not change PodRevisionHash.
	svc2 := svc.DeepCopy()
	svc2.Spec.Replicas = 9
	svc2.Spec.Paused = true
	svc2.Spec.IsolatedPods = []string{"qwen-0"}
	svc2.Spec.LLMRouting = &inferv1alpha1.InferLLMRoutingSpec{Enabled: true}
	svc2.Spec.Autoscaling = &inferv1alpha1.InferAutoscalingSpec{MinReplicas: 1, MaxReplicas: 5}
	h2 := PodRevisionHashWithQueue(svc2, "", pool, testFlavor(), nil, nil, "")
	if h1 != h2 {
		t.Fatalf("non-pod spec changes mutated revision hash: %q != %q", h1, h2)
	}

	// Dual canary services carry track + serving selectors.
	stableSvc := StableServiceFor(svc, false)
	canarySvc := CanaryServiceFor(svc, false)
	if stableSvc.Spec.Selector[wellknown.LabelInferTrack] != "stable" ||
		canarySvc.Spec.Selector[wellknown.LabelInferTrack] != "canary" ||
		canarySvc.Spec.Selector[wellknown.LabelInferServing] != "true" {
		t.Fatalf("canary service selectors invalid: stable=%v canary=%v", stableSvc.Spec.Selector, canarySvc.Spec.Selector)
	}
}

func TestInferPodLogicalQueuePlacementAndPriority(t *testing.T) {
	// 1. OnDemand logical queue gets PriorityInferHigh + normalized hardware nodeSelector without provisioning label.
	svcOD := testService()
	svcOD.Spec.ResourcePool = ""
	svcOD.Spec.Queue = wellknown.QueueOnDemand
	fl := testFlavor()
	fl.RDMA = true
	podOD := PodWithOptions(svcOD, &PodBuildOptions{InstanceType: fl, Revision: "rev1"})
	if podOD.Spec.PriorityClassName != wellknown.PriorityInferHigh {
		t.Fatalf("ondemand infer priority = %q, want %s", podOD.Spec.PriorityClassName, wellknown.PriorityInferHigh)
	}
	if podOD.Labels[wellknown.LabelQueueClass] != wellknown.QueueClassOnDemand ||
		podOD.Labels[wellknown.LabelKueueQueueName] != wellknown.QueueOnDemand {
		t.Fatalf("unexpected ondemand infer labels: %+v", podOD.Labels)
	}
	if podOD.Spec.NodeSelector[wellknown.LabelGPUModel] != "h800" || podOD.Spec.NodeSelector[wellknown.LabelNetworkRDMA] != "true" {
		t.Fatalf("unexpected logical hardware nodeSelector: %+v", podOD.Spec.NodeSelector)
	}
	if _, hasProv := podOD.Spec.NodeSelector[wellknown.LabelCapacityProvisioning]; hasProv {
		t.Fatalf("InferService logical queue pod must omit provisioning label: %+v", podOD.Spec.NodeSelector)
	}

	// 2. Spot queue with allowPreemptible=true clamps priority to kp-spot-opportunistic.
	svcSpot := testService()
	svcSpot.Spec.ResourcePool = ""
	svcSpot.Spec.Queue = wellknown.QueueSpot
	svcSpot.Spec.AllowPreemptible = true
	svcSpot.Spec.Priority = wellknown.PriorityInferHigh
	podSpot := PodWithOptions(svcSpot, &PodBuildOptions{InstanceType: fl, Revision: "rev2"})
	if podSpot.Spec.PriorityClassName != wellknown.PrioritySpotOpportunistic {
		t.Fatalf("spot infer priority = %q, want clamped %s", podSpot.Spec.PriorityClassName, wellknown.PrioritySpotOpportunistic)
	}
	if podSpot.Labels[wellknown.LabelQueueClass] != wellknown.QueueClassSpot || podSpot.Labels[wellknown.LabelBillingMode] != wellknown.BillingSpot {
		t.Fatalf("unexpected spot infer labels: %+v", podSpot.Labels)
	}
}

func TestDisaggregatedDecodePortsEnvAndPrefillService(t *testing.T) {
	svc := testService()
	svc.Spec.Distributed = &inferv1alpha1.DistributedInferenceSpec{
		Mode:    "disaggregated",
		Prefill: &inferv1alpha1.InferDisaggRoleSpec{Replicas: 1},
		Decode:  &inferv1alpha1.InferDisaggRoleSpec{Replicas: 1},
	}
	if got := DecodeEnginePort(svc); got != DefaultDecodeEnginePort {
		t.Fatalf("DecodeEnginePort default = %d, want %d", got, DefaultDecodeEnginePort)
	}
	pod := PodWithOptions(svc, &PodBuildOptions{InstanceType: testFlavor(), Role: "decode", RoleSpec: svc.Spec.Distributed.Decode})
	if len(pod.Spec.Containers[0].Ports) == 0 || pod.Spec.Containers[0].Ports[0].ContainerPort != DefaultDecodeEnginePort {
		t.Fatalf("decode main container port = %+v, want %d", pod.Spec.Containers[0].Ports, DefaultDecodeEnginePort)
	}
	if pod.Spec.Containers[0].ReadinessProbe.HTTPGet.Port.IntVal != DefaultDecodeEnginePort {
		t.Fatalf("decode probe port = %d, want %d", pod.Spec.Containers[0].ReadinessProbe.HTTPGet.Port.IntVal, DefaultDecodeEnginePort)
	}
	envMap := map[string]string{}
	for _, e := range pod.Spec.Containers[0].Env {
		envMap[e.Name] = e.Value
	}
	if envMap["KP_PORT"] != "8200" || envMap["KP_PREFILL_SERVICE"] != "qwen-prefill" {
		t.Fatalf("unexpected decode env: KP_PORT=%q KP_PREFILL_SERVICE=%q", envMap["KP_PORT"], envMap["KP_PREFILL_SERVICE"])
	}
	if len(pod.Spec.InitContainers) != 1 || pod.Spec.InitContainers[0].Name != "routing-sidecar" {
		t.Fatalf("expected routing-sidecar init container, got %+v", pod.Spec.InitContainers)
	}
	sidecar := pod.Spec.InitContainers[0]
	if len(sidecar.Ports) != 1 || sidecar.Ports[0].ContainerPort != DefaultPort {
		t.Fatalf("sidecar ports = %+v, want %d", sidecar.Ports, DefaultPort)
	}
	if sidecar.ReadinessProbe == nil || sidecar.ReadinessProbe.TCPSocket == nil || sidecar.ReadinessProbe.TCPSocket.Port.IntVal != DefaultPort {
		t.Fatalf("sidecar readinessProbe = %+v, want TCP:%d", sidecar.ReadinessProbe, DefaultPort)
	}

	svc.Spec.Distributed.KVTransfer = &inferv1alpha1.InferKVTransferSpec{EnginePort: 8300}
	if got := DecodeEnginePort(svc); got != 8300 {
		t.Fatalf("DecodeEnginePort override = %d, want 8300", got)
	}

	pSvc := PrefillServiceFor(svc, true)
	if pSvc.Name != "qwen-prefill" || pSvc.Spec.ClusterIP != "None" {
		t.Fatalf("prefill service = %s ClusterIP=%s", pSvc.Name, pSvc.Spec.ClusterIP)
	}
	if pSvc.Spec.Selector[wellknown.LabelInferRole] != "prefill" || pSvc.Spec.Selector[LabelLWSWorkerIndex] != "0" {
		t.Fatalf("unexpected prefill selector: %+v", pSvc.Spec.Selector)
	}
}
