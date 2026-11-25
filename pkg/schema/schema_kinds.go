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
	"resourcepool": {
		Kind: "ResourcePool", APIVersion: "workspace.scclabs.dev/v1alpha1", Scope: "Cluster",
		Spec: map[string]FieldDoc{
			"displayName":           {Type: "string", Required: true},
			"mode":                  {Type: "string", Enum: []string{"Dedicated", "SharedDevBox"}},
			"nodeSelector":          {Type: "map[string]string"},
			"taints":                {Type: "[]object"},
			"billingMode":           {Type: "string", Enum: []string{"subscription", "elastic", "spot", "free"}},
			"instanceTypes":         {Type: "[]string"},
			"reservedForWorkspaces": {Type: "[]string"},
			"rdmaEnabled":           {Type: "boolean"},
			"pricePerGPUHour":       {Type: "string"},
		},
	},
	"queue": {
		Kind: "Queue", APIVersion: "workspace.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"workspace":        {Type: "string", Required: true},
			"resourcePool":     {Type: "string", Required: true},
			"displayName":      {Type: "string"},
			"nominalQuota":     {Type: "integer", Required: true},
			"borrowLimit":      {Type: "integer"},
			"priorityClass":    {Type: "string"},
			"preemptionPolicy": {Type: "string", Enum: []string{"Never", "LowerPriority", "LowerOrEqualPriority"}},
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
			"workspace":      {Type: "string", Required: true},
			"cluster":        {Type: "string", Required: true},
			"workloadKind":   {Type: "string"},
			"workloadName":   {Type: "string"},
			"metric":         {Type: "string", Required: true, Enum: []string{"gpu-hour", "cpu-hour", "storage-gib-hour", "registry-gib", "object-gib", "sandbox-second", "gateway-hour"}},
			"quantity":       {Type: "string", Required: true},
			"unitPrice":      {Type: "string"},
			"amount":         {Type: "string"},
			"currency":       {Type: "string"},
			"windowStart":    {Type: "string", Required: true, Note: "RFC 3339 timestamp"},
			"windowEnd":      {Type: "string", Note: "RFC 3339 timestamp; open when absent"},
			"billingMode":    {Type: "string", Enum: []string{"subscription", "elastic", "spot", "free"}},
			"instanceType":   {Type: "string"},
			"resourcePool":   {Type: "string"},
			"externalLabels": {Type: "map[string]string", Note: "opaque upstream product metadata echoed verbatim"},
		},
	},
	"billingrule": {
		Kind: "BillingRule", APIVersion: "metering.scclabs.dev/v1alpha1", Scope: "Cluster",
		Spec: map[string]FieldDoc{
			"metric":        {Type: "string", Required: true, Enum: []string{"gpu-hour", "cpu-hour", "storage-gib-hour", "registry-gib", "object-gib", "sandbox-second", "gateway-hour"}},
			"resourcePool":  {Type: "string"},
			"instanceType":  {Type: "string"},
			"billingMode":   {Type: "string", Enum: []string{"subscription", "elastic", "spot", "free"}},
			"unitPrice":     {Type: "string", Required: true},
			"currency":      {Type: "string", Note: "ISO code, defaults to CNY"},
			"freeTier":      {Type: "string", Note: "monthly quantity charged at zero (decimal string)"},
			"effectiveFrom": {Type: "string", Note: "RFC 3339 timestamp"},
			"effectiveTo":   {Type: "string", Note: "RFC 3339 timestamp"},
		},
	},
	"trainjobgroup": {
		Kind: "TrainJobGroup", APIVersion: "train.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"workspace":   {Type: "string", Required: true},
			"displayName": {Type: "string"},
			"mode":        {Type: "string", Enum: []string{"Sequential", "Parallel"}, Note: "defaults to Sequential"},
			"jobs":        {Type: "[]object", Required: true, Note: "each entry is {name, trainJob}; trainJob is a full TrainJobSpec"},
			"sweep":       {Type: "object", Note: "{envKeys, values}: jobs become the Cartesian product over the grid"},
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
			"image":           {Type: "string", Required: true},
			"resourcePool":    {Type: "string", Required: true},
			"instanceType":    {Type: "string", Required: true},
			"ladder":          {Type: "[]integer", Note: "worker counts to sweep, default [8,64,256]"},
			"rdma":            {Type: "boolean", Note: "defaults to true"},
			"durationSeconds": {Type: "integer", Note: "defaults to 600, per ladder step"},
			"reportVolume":    {Type: "string", Note: "receives the raw benchmark output"},
			"preemptible":     {Type: "boolean", Note: "runs each ladder step as an opportunistic Spot workload"},
		},
	},
	"workspacewallet": {
		Kind: "WorkspaceWallet", APIVersion: "workspace.scclabs.dev/v1alpha1", Scope: "Cluster",
		Spec: map[string]FieldDoc{
			"workspace":           {Type: "string", Required: true, Note: "owning Workspace; the wallet object shares its name"},
			"owner":               {Type: "string", Note: "WorkspaceMember.Name for a member wallet; empty for the workspace wallet"},
			"currency":            {Type: "string", Note: "ISO-4217 code, defaults to CNY"},
			"balance":             {Type: "string", Note: "prepaid balance as an exact decimal; platform administrators only"},
			"lowBalanceThreshold": {Type: "string", Note: "raises LowBalance below this amount; empty disables"},
			"purchaseLimit":       {Type: "string", Note: "caps one ResourcePoolOrder charged to this wallet; empty disables"},
			"suspended":           {Type: "boolean", Note: "blocks new purchases without changing the balance"},
		},
	},
	"wallettransaction": {
		Kind: "WalletTransaction", APIVersion: "workspace.scclabs.dev/v1alpha1", Scope: "Cluster",
		Spec: map[string]FieldDoc{
			"wallet":        {Type: "string", Required: true, Note: "WorkspaceWallet object name"},
			"workspace":     {Type: "string", Required: true},
			"owner":         {Type: "string", Note: "mirrors WorkspaceWallet.spec.owner"},
			"type":          {Type: "string", Required: true, Enum: []string{"credit", "debit", "refund"}},
			"amount":        {Type: "string", Required: true, Note: "positive decimal amount"},
			"currency":      {Type: "string"},
			"balanceBefore": {Type: "string"},
			"balanceAfter":  {Type: "string"},
			"entryID":       {Type: "string", Note: "idempotency identity; replaying the same entry is a no-op"},
			"reason":        {Type: "string"},
			"operator":      {Type: "string", Note: "principal that requested the entry, or system"},
			"orderRef":      {Type: "string", Note: "ResourcePoolOrder this entry belongs to"},
		},
	},
	"resourcepoolorder": {
		Kind: "ResourcePoolOrder", APIVersion: "workspace.scclabs.dev/v1alpha1", Scope: "Cluster",
		Spec: map[string]FieldDoc{
			"workspace":       {Type: "string", Required: true, Note: "workspace that will own the reserved pool"},
			"displayName":     {Type: "string"},
			"instanceType":    {Type: "string", Required: true, Note: "whole-node flavor (spec.isResourceSpec=true) with a referencePrice"},
			"nodeCount":       {Type: "integer", Required: true, Note: "1-64 whole nodes"},
			"durationDays":    {Type: "integer", Required: true, Note: "1-365 days"},
			"payer":           {Type: "string", Enum: []string{"workspace", "member"}, Note: "wallet charged; defaults to workspace"},
			"payerName":       {Type: "string", Note: "WorkspaceMember.Name when payer is member"},
			"requestedBy":     {Type: "string"},
			"note":            {Type: "string"},
			"cancelRequested": {Type: "boolean", Note: "asks the controller to release and refund"},
			"quote":           {Type: "object", Note: "frozen price breakdown; set by the API server, never by the buyer"},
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
