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

package schema

// The rest of the catalog: every kind the chart ships that is not among the
// dozen an agent reaches for first. It was those dozen and nothing else, which
// meant `kpctl schema storage` answered "unknown kind" for a CRD the operator
// reconciles — and an agent that cannot introspect a kind invents its fields.
//
// The split from schema.go is only for reading: both maps are merged into the
// same catalog, so every consumer (kpctl, kp-apiserver's OpenAPI document) sees one
// flat set. SchemaCatalogCoversTheChart keeps the two halves honest against the
// CRDs in charts/kp-cluster/crds.
var moreCatalog = map[string]SchemaEntry{
	"model": {
		Kind: "Model", APIVersion: "catalog.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"displayName":    {Type: "string", Required: true},
			"workspace":      {Type: "string", Note: "required when visibility is workspace"},
			"visibility":     {Type: "string", Enum: []string{"public", "workspace"}, Note: "defaults to workspace"},
			"family":         {Type: "string", Note: `groups related weights, e.g. "Qwen2.5"`},
			"modalities":     {Type: "[]string", Enum: []string{"text", "image", "audio", "video"}},
			"parameterCount": {Type: "string", Note: `advertised size, e.g. "72B"`},
			"description":    {Type: "string", Note: "markdown summary"},
			"license":        {Type: "string"},
			"tags":           {Type: "[]string"},
		},
	},
	"modelversion": {
		Kind: "ModelVersion", APIVersion: "catalog.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"model":        {Type: "string", Required: true, Note: "owning Model name"},
			"version":      {Type: "string", Required: true, Note: `human label, e.g. "v1" or "Q4_K_M"`},
			"sourceType":   {Type: "string", Required: true, Enum: []string{"HF", "S3", "SharedVolume", "OCI"}},
			"source":       {Type: "string", Required: true, Note: "repo id, s3 URI or OCI reference"},
			"revision":     {Type: "string", Note: "upstream commit or tag to pin"},
			"mountPath":    {Type: "string", Note: "defaults to /mnt/models"},
			"sharedVolume": {Type: "string", Note: "place the content on this SharedVolume"},
			"sizeGiB":      {Type: "integer"},
			"format":       {Type: "string", Enum: []string{"safetensors", "gguf", "onnx", "huggingface"}},
			"pullPolicy":   {Type: "string", Enum: []string{"Always", "IfNotPresent"}},
		},
	},
	"dataset": {
		Kind: "Dataset", APIVersion: "catalog.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"displayName": {Type: "string", Required: true},
			"workspace":   {Type: "string", Note: "required when visibility is workspace"},
			"visibility":  {Type: "string", Enum: []string{"public", "workspace"}, Note: "defaults to workspace"},
			"kind":        {Type: "string", Enum: []string{"pretrain", "sft", "rl-trajectory", "eval", "raw"}, Note: "defaults to sft"},
			"task":        {Type: "string", Note: `task family, e.g. "code" or "math"`},
			"description": {Type: "string"},
			"tags":        {Type: "[]string"},
		},
	},
	"datasetversion": {
		Kind: "DatasetVersion", APIVersion: "catalog.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"dataset":      {Type: "string", Required: true, Note: "owning Dataset name"},
			"version":      {Type: "string", Required: true},
			"sourceType":   {Type: "string", Required: true, Enum: []string{"HF", "S3", "SharedVolume", "OCI"}},
			"source":       {Type: "string", Required: true},
			"revision":     {Type: "string"},
			"mountPath":    {Type: "string", Note: "defaults to /mnt/datasets"},
			"sharedVolume": {Type: "string"},
			"format":       {Type: "string", Enum: []string{"parquet", "jsonl", "webdataset", "arrow"}},
			"sizeGiB":      {Type: "integer"},
			"checksum":     {Type: "string", Note: "sha256 of the manifest, enabling dedup across regions"},
		},
	},
	"sshroute": {
		Kind: "SSHRoute", APIVersion: "gateway.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"workspace":       {Type: "string", Required: true},
			"gatewayRef":      {Type: "string", Note: "optional SSHGateway name; prefers workspace Dedicated gateway when omitted"},
			"targetKind":      {Type: "string", Required: true, Enum: []string{"devbox", "infer", "train", "pod", "service"}},
			"targetName":      {Type: "string", Required: true},
			"targetNamespace": {Type: "string", Note: "defaults to the workspace"},
			"targetPort":      {Type: "integer", Note: "defaults to 22"},
			"protocol":        {Type: "string", Enum: []string{"tcp", "http", "https"}, Note: "defaults to tcp"},
			"hostname":        {Type: "string", Note: "HTTP routes only"},
			"publicPort":      {Type: "integer", Note: "allocated by the gateway"},
			"authMode":        {Type: "string", Enum: []string{"public-key", "token", "none"}, Note: "defaults to public-key"},
			"allowedCIDRs":    {Type: "[]string", Note: "client-IP allowlist intersected with Workspace.spec.network & NetworkAccessPolicy"},
			"deniedCIDRs":     {Type: "[]string", Note: "client-IP blocklist merged with Workspace.spec.network & NetworkAccessPolicy"},
		},
	},
	"sshgateway": {
		Kind: "SSHGateway", APIVersion: "gateway.scclabs.dev/v1alpha1", Scope: "Cluster",
		Spec: map[string]FieldDoc{
			"tenancyMode":              {Type: "string", Enum: []string{"Shared", "Dedicated"}, Note: "defaults to Shared; Dedicated binds to one billable workspace"},
			"workspace":                {Type: "string", Note: "required when tenancyMode is Dedicated"},
			"tier":                     {Type: "string", Note: "gateway capacity/pricing tier reported to metering for Dedicated gateways"},
			"billingMode":              {Type: "string", Enum: []string{"subscription", "elastic", "free"}, Note: "defaults to subscription"},
			"host":                     {Type: "string", Required: true, Note: "externally advertised gateway host"},
			"namespace":                {Type: "string", Note: "defaults to workspace namespace for Dedicated, or kubeport-system for Shared"},
			"podSelector":              {Type: "map[string]string", Note: "SSH gateway pod labels for workspace NetworkPolicy baseline"},
			"serviceType":              {Type: "string", Enum: []string{"LoadBalancer", "NodePort", "ClusterIP"}, Note: "defaults to LoadBalancer"},
			"externalTrafficPolicy":    {Type: "string", Enum: []string{"Local", "Cluster"}, Note: "defaults to Local to preserve client source IP"},
			"loadBalancerSourceRanges": {Type: "[]string", Note: "optional L3/L4 outer guard; intersected with workspace allowlist on Dedicated gateways"},
			"proxyProtocol":            {Type: "boolean", Note: "enable PROXY protocol v2 client-IP parsing"},
			"listenPort":               {Type: "integer", Note: "defaults to 22"},
			"portRange":                {Type: "string", Note: `range allocated to routes, default "30000-40000"`},
			"hostKeySecretRef":         {Type: "string"},
			"authorizedKeysSecretRef":  {Type: "string", Note: "workspace-key broker secret"},
			"fileTransfer":             {Type: "object", Note: "web upload/download service"},
			"externalLabels":           {Type: "map[string]string", Note: "opaque upstream billing/order metadata"},
		},
	},
	"httpgateway": {
		Kind: "HTTPGateway", APIVersion: "gateway.scclabs.dev/v1alpha1", Scope: "Cluster",
		Spec: map[string]FieldDoc{
			"displayName":          {Type: "string"},
			"tenancyMode":          {Type: "string", Enum: []string{"Shared", "Dedicated"}, Note: "defaults to Shared; Dedicated binds to one billable workspace"},
			"workspace":            {Type: "string", Note: "required when tenancyMode is Dedicated"},
			"tier":                 {Type: "string", Note: "gateway capacity/pricing tier reported to metering for Dedicated gateways"},
			"billingMode":          {Type: "string", Enum: []string{"subscription", "elastic", "free"}, Note: "defaults to subscription"},
			"gatewayClassName":     {Type: "string", Required: true, Note: "Kubernetes Gateway API GatewayClass (e.g. cilium, eg)"},
			"namespace":            {Type: "string", Note: "defaults to workspace namespace for Dedicated, or kubeport-system for Shared"},
			"dataPlaneNamespace":   {Type: "string", Note: "Gateway data-plane proxy pod namespace for workspace NetworkPolicy baseline"},
			"dataPlanePodSelector": {Type: "map[string]string", Note: "optional Gateway data-plane pod selector"},
			"policyDialect":        {Type: "string", Enum: []string{"Auto", "EnvoyGateway", "Cilium", "Annotations"}, Note: "defaults to Auto"},
			"trustedProxyHops":     {Type: "integer", Note: "trusted X-Forwarded-For proxy hops for Envoy ClientTrafficPolicy (0-10)"},
			"proxyProtocol":        {Type: "boolean", Note: "enable PROXY protocol on Envoy ClientTrafficPolicy"},
			"externalAuthURL":      {Type: "string", Note: "kp-apiserver /v1/auth/verify endpoint for api-key edge auth"},
			"jwksURI":              {Type: "string", Note: "kp-apiserver JWKS endpoint for offline sts-jwt auth"},
			"baseDomain":           {Type: "string", Note: "default base domain for GatewayRoutes"},
			"httpPort":             {Type: "integer", Note: "defaults to 80"},
			"httpsPort":            {Type: "integer", Note: "defaults to 443"},
			"tlsSecretRef":         {Type: "string"},
			"allowedWorkspaces":    {Type: "[]string", Note: "empty allows all workspaces on Shared gateways"},
			"defaultAnnotations":   {Type: "map[string]string"},
			"externalLabels":       {Type: "map[string]string", Note: "opaque upstream billing/order metadata"},
		},
		Example: map[string]any{
			"apiVersion": "gateway.scclabs.dev/v1alpha1",
			"kind":       "HTTPGateway",
			"metadata":   map[string]any{"name": "default"},
			"spec": map[string]any{
				"gatewayClassName":   "cilium",
				"dataPlaneNamespace": "kube-system",
				"baseDomain":         "apps.example.com",
			},
		},
	},
	"gatewayroute": {
		Kind: "GatewayRoute", APIVersion: "gateway.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"workspace":        {Type: "string", Required: true},
			"displayName":      {Type: "string"},
			"gatewayRef":       {Type: "string", Note: `HTTPGateway name (defaults to "default")`},
			"gatewayNamespace": {Type: "string"},
			"sectionName":      {Type: "string", Note: `optional Gateway listener name (e.g. "https")`},
			"host":             {Type: "string", Note: "auto-derived from HTTPGateway baseDomain if omitted"},
			"path":             {Type: "string", Note: `defaults to "/"`},
			"pathType":         {Type: "string", Enum: []string{"Prefix", "Exact"}, Note: "defaults to Prefix"},
			"targetKind":       {Type: "string", Enum: []string{"infer", "devbox", "service"}, Note: "defaults to infer"},
			"targetName":       {Type: "string", Required: true},
			"targetPort":       {Type: "integer", Note: "defaults to 8000 (infer) or 8080"},
			"tlsEnabled":       {Type: "boolean"},
			"authMode":         {Type: "string", Enum: []string{"none", "sts-jwt", "api-key"}, Note: "defaults to none"},
			"allowedCIDRs":     {Type: "[]string", Note: "client-IP allowlist intersected with workspace NetworkAccessPolicy"},
			"deniedCIDRs":      {Type: "[]string", Note: "client-IP blocklist merged with workspace NetworkAccessPolicy"},
			"annotations":      {Type: "map[string]string"},
			"backends":         {Type: "[]object", Note: "weighted or header-matched Service/InferencePool backends"},
			"mirror":           {Type: "object", Note: "shadow RequestMirror target and fractionPercent"},
			"trafficPolicy":    {Type: "object", Note: "rateLimit, circuitBreaker, retry, loadBalancer, and SSE timeout policy"},
			"aiGateway":        {Type: "object", Note: "optional Envoy AI Gateway model routing and token rate-limiting (AIGatewayRoute)"},
			"disabled":         {Type: "boolean"},
		},
		Example: map[string]any{
			"apiVersion": "gateway.scclabs.dev/v1alpha1",
			"kind":       "GatewayRoute",
			"metadata":   map[string]any{"name": "qwen-api", "namespace": "default"},
			"spec": map[string]any{
				"workspace":  "default",
				"targetKind": "infer",
				"targetName": "qwen-serving",
				"targetPort": 8000,
				"host":       "qwen.apps.example.com",
				"path":       "/",
			},
		},
	},
	"networkaccesspolicy": {
		Kind: "NetworkAccessPolicy", APIVersion: "gateway.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"workspace":   {Type: "string", Required: true},
			"displayName": {Type: "string"},
			"description": {Type: "string"},
			"mode":        {Type: "string", Required: true, Enum: []string{"Allowlist", "Blocklist"}, Note: "defaults to Allowlist"},
			"direction":   {Type: "string", Enum: []string{"Egress", "Ingress", "Both"}, Note: "defaults to Egress"},
			"scope":       {Type: "string", Enum: []string{"All", "Pod", "Gateway"}, Note: "Ingress enforcement scope (defaults to All)"},
			"cidrs":       {Type: "[]string", Note: "IP addresses or CIDR blocks enforced via Cilium/NetworkPolicy and gateways"},
			"domains":     {Type: "[]string", Note: "domain patterns enforced natively via Cilium toFQDNs on Egress Allowlist"},
			"ports":       {Type: "[]integer", Note: "optional target ports (Blocklist ports require Cilium)"},
			"protocol":    {Type: "string", Enum: []string{"TCP", "UDP", "All"}, Note: "defaults to TCP"},
			"disabled":    {Type: "boolean", Note: "when true, suspends enforcement without deleting the policy"},
		},
		Example: map[string]any{
			"apiVersion": "gateway.scclabs.dev/v1alpha1",
			"kind":       "NetworkAccessPolicy",
			"metadata":   map[string]any{"name": "allow-corporate-egress", "namespace": "default"},
			"spec": map[string]any{
				"workspace": "default",
				"mode":      "Allowlist",
				"direction": "Egress",
				"cidrs":     []string{"10.0.0.0/8"},
				"domains":   []string{"pypi.org", "*.huggingface.co"},
				"ports":     []int{443},
				"protocol":  "TCP",
			},
		},
	},
	"imageregistry": {
		Kind: "ImageRegistry", APIVersion: "image.scclabs.dev/v1alpha1", Scope: "Cluster",
		Spec: map[string]FieldDoc{
			"host":           {Type: "string", Required: true, Note: "e.g. harbor.example.com"},
			"insecure":       {Type: "boolean", Note: "skip TLS verification (on-prem Harbor without a CA)"},
			"adminSecretRef": {Type: "string", Note: "service-account credential secret"},
			"default":        {Type: "boolean", Note: "used when a workload names no registry"},
			"replicas":       {Type: "[]object", Note: "peer registries this one syncs to"},
		},
	},
	"imagerepository": {
		Kind: "ImageRepository", APIVersion: "image.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"workspace":     {Type: "string", Required: true},
			"registry":      {Type: "string", Required: true, Note: "ImageRegistry object name"},
			"project":       {Type: "string", Required: true, Note: "Harbor project; defaults to the workspace name"},
			"quotaGiB":      {Type: "integer", Note: "0 means the registry default"},
			"retentionDays": {Type: "integer", Note: "0 keeps everything"},
			"public":        {Type: "boolean", Note: "anonymously readable"},
		},
	},
	"clouddisk": {
		Kind: "CloudDisk", APIVersion: "storage.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"workspace":        {Type: "string", Required: true},
			"owner":            {Type: "string"},
			"size":             {Type: "string", Required: true, Note: `quantity such as "500Gi"`},
			"storageClassName": {Type: "string"},
			"type":             {Type: "string", Enum: []string{"pvc", "hostpath"}},
			"mountPath":        {Type: "string"},
			"deleteWithOwner":  {Type: "boolean"},
		},
	},
	"objectmount": {
		Kind: "ObjectMount", APIVersion: "storage.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"workspace":           {Type: "string", Required: true},
			"type":                {Type: "string", Required: true, Enum: []string{"S3", "TOS", "OSS", "MinIO"}},
			"endpoint":            {Type: "string", Required: true},
			"bucket":              {Type: "string", Required: true},
			"prefix":              {Type: "string"},
			"credentialSecretRef": {Type: "string", Note: "Secret with access-key / secret-key; omit for anonymous public buckets"},
			"mountPath":           {Type: "string"},
			"readOnly":            {Type: "boolean"},
			"cacheSizeGiB":        {Type: "integer"},
			"memoryLimitMB":       {Type: "integer", Note: "GeeseFS --memory-limit in MiB"},
			"extraArgs":           {Type: "[]string", Note: "extra GeeseFS CLI flags (e.g. --no-checksum, --subdomain)"},
			"region":              {Type: "string"},
		},
	},
	"publicdata": {
		Kind: "PublicData", APIVersion: "storage.scclabs.dev/v1alpha1", Scope: "Cluster",
		Spec: map[string]FieldDoc{
			"displayName":      {Type: "string", Required: true},
			"kind":             {Type: "string", Required: true, Enum: []string{"hf-model", "hf-dataset", "webdataset", "raw"}},
			"source":           {Type: "string", Required: true},
			"storageClassName": {Type: "string"},
			"mountPath":        {Type: "string"},
			"syncCron":         {Type: "string"},
			"sharedVolume":     {Type: "string"},
		},
	},
	"sharedvolume": {
		Kind: "SharedVolume", APIVersion: "storage.scclabs.dev/v1alpha1", Scope: "Cluster",
		Spec: map[string]FieldDoc{
			"displayName":       {Type: "string", Required: true},
			"backend":           {Type: "string", Required: true, Enum: []string{"Lustre", "GPFS", "NFS", "Local"}},
			"storageClassName":  {Type: "string", Required: true},
			"mountPath":         {Type: "string"},
			"capacity":          {Type: "string", Note: `quantity such as "10Ti"`},
			"endpoints":         {Type: "[]string"},
			"readOnly":          {Type: "boolean"},
			"allowedWorkspaces": {Type: "[]string", Note: "empty allows every workspace"},
			"subPathTemplate":   {Type: "string"},
		},
	},
	"computecohort": {
		Kind: "ComputeCohort", APIVersion: "workspace.scclabs.dev/v1alpha1", Scope: "Cluster",
		Spec: map[string]FieldDoc{
			"displayName":      {Type: "string"},
			"parentCohort":     {Type: "string", Note: "optional parent ComputeCohort name for hierarchical borrowing"},
			"hotSpareDefaults": {Type: "object", Note: "{defaultNodes, perFlavorNodes} N+1 physical node reserves"},
			"iaasSpotCapGPUs":  {Type: "map[string]integer", Note: "cloud spot autoscaler GPU cap by flavor name"},
		},
	},
	"resourcepool": {
		Kind: "ResourcePool", APIVersion: "workspace.scclabs.dev/v1alpha1", Scope: "Cluster",
		Spec: map[string]FieldDoc{
			"displayName":           {Type: "string", Required: true},
			"mode":                  {Type: "string", Enum: []string{"Dedicated", "SharedDevBox"}},
			"nodeSelector":          {Type: "map[string]string"},
			"taints":                {Type: "[]object"},
			"billingMode":           {Type: "string", Enum: []string{"subscription", "elastic", "spot", "free"}},
			"instanceTypes":         {Type: "[]string"},
			"reservedForWorkspaces": {Type: "[]string", Note: "deprecated: prefer logical Workspace.spec.computeQuotas"},
			"rdmaEnabled":           {Type: "boolean"},
			"autoAllocate":          {Type: "object", Note: "deprecated: {instanceType, nodeCount} whole-node claiming"},
			"availability":          {Type: "object", Note: "{kind (AlwaysOn|Tidal), desiredState, timezone, onlineCron, drainStartCron, offlineCron, preDrainSeconds, gracePeriodSeconds, allowAutoAllocate, allowedWorkloads}"},
			"cohort":                {Type: "string", Note: "ComputeCohort name aggregating this pool's capacity"},
			"gpuModel":              {Type: "string", Note: "normalized accelerator slug (e.g. h800, a100, cpu)"},
			"provisioning":          {Type: "string", Enum: []string{"ondemand", "tidal", "iaas-spot", "shared-devbox"}},
			"hotSpareNodes":         {Type: "integer", Note: "N+1 hot-spare node reserve count"},
			"admissionCheck":        {Type: "string", Note: "optional Kueue AdmissionCheck name (e.g. ProvisioningRequest)"},
			"iaasCapGPUs":           {Type: "integer", Note: "cloud spot capacity cap advertised to the cohort when provisioning=iaas-spot"},
		},
	},
	"queue": {
		Kind: "Queue", APIVersion: "workspace.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"workspace":                  {Type: "string", Required: true},
			"resourcePool":               {Type: "string", Note: "legacy single pool name (optional when flavors is set)"},
			"displayName":                {Type: "string"},
			"nominalQuota":               {Type: "integer"},
			"borrowLimit":                {Type: "integer"},
			"priorityClass":              {Type: "string"},
			"preemptionPolicy":           {Type: "string", Enum: []string{"Never", "LowerPriority", "LowerOrEqualPriority"}},
			"quotaMode":                  {Type: "string", Enum: []string{"Static", "DynamicPool"}, Note: "DynamicPool tracks the backing ResourcePool's live schedulableGPU"},
			"fallbackPools":              {Type: "[]string", Note: "ordered secondary ResourcePools for multi-flavor overflow scheduling"},
			"queueClass":                 {Type: "string", Enum: []string{"OnDemand", "Spot", "Tidal", "Custom"}},
			"cohort":                     {Type: "string", Note: "Kueue cohort name override (defaults to Workspace.spec.cohort)"},
			"flavors":                    {Type: "[]object", Note: "ordered {name, nominalQuota, borrowLimit, lendingLimit} entries"},
			"borrowMaxPriorityThreshold": {Type: "integer", Note: "preemption threshold while borrowing (default -100 on OnDemand)"},
			"flavorFungibility":          {Type: "object", Note: "{whenCanBorrow, whenCanPreempt}"},
			"admissionChecks":            {Type: "[]string", Note: "Kueue AdmissionCheck names"},
		},
	},
	"sandbox": {
		Kind: "Sandbox", APIVersion: "sandbox.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"pool":      {Type: "string", Required: true, Note: "owning SandboxPool name"},
			"workspace": {Type: "string"},
		},
	},
	"usagerecord": {
		Kind: "UsageRecord", APIVersion: "metering.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"workspace":          {Type: "string", Required: true},
			"cluster":            {Type: "string", Required: true},
			"workloadKind":       {Type: "string"},
			"workloadName":       {Type: "string"},
			"metric":             {Type: "string", Required: true, Enum: []string{"gpu-hour", "cpu-hour", "storage-gib-hour", "registry-gib", "object-gib", "sandbox-second", "gateway-hour"}},
			"quantity":           {Type: "string", Required: true},
			"windowStart":        {Type: "string", Required: true, Note: "RFC 3339 timestamp"},
			"windowEnd":          {Type: "string", Note: "RFC 3339 timestamp; open when absent"},
			"billingMode":        {Type: "string", Enum: []string{"subscription", "elastic", "spot", "free"}},
			"instanceType":       {Type: "string"},
			"resourcePool":       {Type: "string"},
			"queueClass":         {Type: "string", Note: "logical queue tier: ondemand | spot"},
			"actualProvisioning": {Type: "string", Note: "physical node tier observed from capacity.scclabs.dev/provisioning"},
			"externalLabels":     {Type: "map[string]string", Note: "opaque upstream product metadata echoed verbatim"},
		},
	},
	"trainjobgroup": {
		Kind: "TrainJobGroup", APIVersion: "train.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"workspace":      {Type: "string", Required: true},
			"displayName":    {Type: "string"},
			"mode":           {Type: "string", Enum: []string{"Sequential", "Parallel"}, Note: "defaults to Sequential"},
			"maxParallelism": {Type: "integer", Note: "how many members run at once, sliding as they finish; 0 or absent keeps the mode's own window (Sequential: one at a time, Parallel: all at once)"},
			"jobs":           {Type: "[]object", Required: true, Note: "each entry is {name, trainJob}; trainJob is a full TrainJobSpec; at most 256 entries"},
			"sweep":          {Type: "object", Note: "{envKeys, values}: jobs become the Cartesian product over the grid; at most 8 envKeys, at most 8 keys with at most 64 values each, no repeated key; a grid whose total member count exceeds 256 fails the group with SweepTooLarge"},
		},
		Example: map[string]any{
			"apiVersion": "train.scclabs.dev/v1alpha1",
			"kind":       "TrainJobGroup",
			"metadata":   map[string]any{"name": "example-trainjobgroup", "namespace": "default"},
			"spec": map[string]any{
				"workspace": "default",
				"mode":      "Sequential",
				"jobs": []map[string]any{{
					"name": "member-1",
					"trainJob": map[string]any{
						"workspace":    "default",
						"framework":    "Torchrun",
						"image":        "registry.example.com/kubeport/pytorch:latest",
						"resourcePool": "default",
						"instanceType": "example-instance",
						"workers":      1,
						"command":      []string{"torchrun", "train.py"},
					},
				}},
			},
		},
	},
	"benchmarksuite": {
		Kind: "BenchmarkSuite", APIVersion: "train.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"workspace":       {Type: "string", Required: true},
			"displayName":     {Type: "string"},
			"pattern":         {Type: "string", Required: true, Enum: []string{"all-reduce", "nccl-test", "llama-pretrain", "resnet", "custom"}},
			"command":         {Type: "[]string", Note: `argv to run for pattern "custom"; required there, refused for the named patterns, which carry their own launcher. Values only the shell can read (WORLD_SIZE, RANK, MASTER_ADDR...) mean saying so: ["bash","-lc"] with the line in args`},
			"args":            {Type: "[]string", Note: `launcher arguments for pattern "custom"`},
			"image":           {Type: "string", Required: true},
			"resourcePool":    {Type: "string", Required: true},
			"queue":           {Type: "string", Note: "optional Kueue LocalQueue each ladder step's child job absorbs quota from"},
			"instanceType":    {Type: "string", Required: true},
			"ladder":          {Type: "[]integer", Note: "worker counts to sweep, default [8,64,256]; 1..32 steps, each 1..4096, refused at create otherwise"},
			"rdma":            {Type: "boolean", Note: "defaults to false; set it to measure an RDMA fabric"},
			"durationSeconds": {Type: "integer", Note: "defaults to 600, per ladder step"},
			"preemptible":     {Type: "boolean", Note: "runs each ladder step as an opportunistic Spot workload"},
		},
	},
}

func init() {
	// One flat catalog for every consumer; the second map is a reading aid only.
	for k, v := range moreCatalog {
		catalog[k] = v
	}
	for k, v := range catalog {
		if v.Example == nil {
			v.Example = buildMinimalExample(v)
			catalog[k] = v
		}
	}
}
