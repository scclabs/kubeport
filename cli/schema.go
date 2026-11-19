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

package cli

import (
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/ui"
)

// NewSchemaCommand builds `kpctl schema`.
//
// It prints the Go-typed JSON Schema of a CRD spec plus a minimal valid
// example, so an agent never has to read prose documentation to author a
// manifest — the single most effective guard against hallucinated fields.
func NewSchemaCommand() *cobra.Command {
	var exampleOnly bool
	c := &cobra.Command{
		Use:   "schema KIND",
		Short: "Print the JSON Schema and a minimal example for any kubeport kind",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			entry, ok := schemaCatalog[strings.ToLower(args[0])]
			if !ok {
				return &ui.Error{
					Code:    "UNKNOWN_KIND",
					Message: "no schema for kind " + args[0],
					Hint:    "known kinds: " + strings.Join(KnownKinds(), ", "),
				}
			}
			if exampleOnly {
				return ui.Render(os.Stdout, "yaml", entry.Example)
			}
			return ui.Render(os.Stdout, "yaml", entry)
		},
	}
	c.Flags().BoolVar(&exampleOnly, "example", false, "print only the minimal example")
	return c
}

// SchemaEntry documents one kind for agents and --help-json consumers.
type SchemaEntry struct {
	// Kind, APIVersion and Scope let an agent emit a complete object.
	Kind       string `json:"kind" yaml:"kind"`
	APIVersion string `json:"apiVersion" yaml:"apiVersion"`
	Scope      string `json:"scope" yaml:"scope"`
	// Spec maps every settable field to its type and required marker.
	Spec map[string]FieldDoc `json:"spec" yaml:"spec"`
	// Example is a minimal valid object.
	Example any `json:"example,omitempty" yaml:"example,omitempty"`
}

// FieldDoc is one field's documentation row.
type FieldDoc struct {
	Type     string   `json:"type" yaml:"type"`
	Required bool     `json:"required,omitempty" yaml:"required,omitempty"`
	Enum     []string `json:"enum,omitempty" yaml:"enum,omitempty"`
	Note     string   `json:"note,omitempty" yaml:"note,omitempty"`
}

var schemaCatalog = map[string]SchemaEntry{
	"devbox": {
		Kind: "DevBox", APIVersion: "devbox.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"workspace":           {Type: "string", Required: true},
			"image":               {Type: "string", Required: true},
			"resourcePool":        {Type: "string", Required: true},
			"instanceType":        {Type: "string", Required: true, Note: "use `kpctl workspace instancetypes` to list flavors"},
			"idleShutdownMinutes": {Type: "integer", Note: "0 disables idle shutdown"},
			"systemDiskGiB":       {Type: "integer"},
		},
	},
	"trainjob": {
		Kind: "TrainJob", APIVersion: "train.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"workspace":    {Type: "string", Required: true},
			"framework":    {Type: "string", Required: true, Enum: []string{"DDP", "MPI", "Ray", "Torchrun"}},
			"image":        {Type: "string", Required: true},
			"resourcePool": {Type: "string", Required: true},
			"instanceType": {Type: "string", Required: true},
			"workers":      {Type: "integer", Required: true, Note: "defaults to 1"},
			"command":      {Type: "[]string", Required: true},
			"rdma":         {Type: "boolean", Note: "required for multi-node all-reduce"},
		},
	},
	"inferservice": {
		Kind: "InferService", APIVersion: "infer.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"workspace":    {Type: "string", Required: true},
			"image":        {Type: "string", Required: true},
			"resourcePool": {Type: "string", Required: true},
			"instanceType": {Type: "string", Required: true},
			"replicas":     {Type: "integer", Note: "0 stops billing"},
			"model":        {Type: "string", Note: "catalog model version name"},
		},
	},
	"rljob": {
		Kind: "RLJob", APIVersion: "rl.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"workspace":   {Type: "string", Required: true},
			"framework":   {Type: "string", Required: true, Enum: []string{"verl", "openrlhf", "custom-ray"}},
			"algorithm":   {Type: "string", Enum: []string{"grpo", "ppo", "dpo", "agentic"}},
			"rollout":     {Type: "object", Required: true},
			"trainer":     {Type: "object", Required: true},
			"environment": {Type: "object", Note: "SandboxPool name enables tool-call evaluation"},
		},
	},
	"sandboxpool": {
		Kind: "SandboxPool", APIVersion: "sandbox.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"image":             {Type: "string", Required: true},
			"runtimeClassName":  {Type: "string", Enum: []string{"gvisor", "kata", "runc-rootless"}},
			"warmPoolSize":      {Type: "integer", Required: true},
			"maxPoolSize":       {Type: "integer", Required: true},
			"instanceType":      {Type: "string", Required: true},
			"defaultTTLSeconds": {Type: "integer", Note: "defaults to 1800"},
		},
	},
	"sandboxclaim": {
		Kind: "SandboxClaim", APIVersion: "sandbox.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"pool":       {Type: "string", Required: true},
			"workspace":  {Type: "string", Required: true},
			"ttlSeconds": {Type: "integer", Note: "0 falls back to the pool default"},
			"waitPolicy": {Type: "string", Enum: []string{"Immediate", "WaitForWarm"}},
		},
	},
	"workspace": {
		Kind: "Workspace", APIVersion: "workspace.scclabs.dev/v1alpha1", Scope: "Cluster",
		Spec: map[string]FieldDoc{
			"displayName":   {Type: "string", Required: true},
			"members":       {Type: "[]object"},
			"resourcePools": {Type: "[]string"},
			"quota":         {Type: "object"},
		},
	},
	"instancetype": {
		Kind: "InstanceType", APIVersion: "workspace.scclabs.dev/v1alpha1", Scope: "Cluster",
		Spec: map[string]FieldDoc{
			"cpu":           {Type: "integer", Required: true},
			"memory":        {Type: "string", Required: true, Note: `quantity such as "64Gi"`},
			"gpu":           {Type: "integer", Note: "omit for CPU-only flavors"},
			"gpuType":       {Type: "string"},
			"cpuSetPinning": {Type: "boolean"},
		},
	},
	"sshkey": {
		Kind: "SSHKey", APIVersion: "workspace.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"owner":     {Type: "string", Required: true, Note: "the WorkspaceMember.Name the key belongs to, e.g. alice@acme"},
			"publicKey": {Type: "string", Required: true, Note: "one authorized_keys line, e.g. \"ssh-ed25519 AAAA... alice@laptop\""},
			"type":      {Type: "string", Enum: []string{"ssh-ed25519", "ssh-rsa", "ecdsa-sha2-nistp256"}, Note: "derived from the key body when omitted"},
			"comment":   {Type: "string"},
		},
	},
	"clusterimage": {
		Kind: "ClusterImage", APIVersion: "image.scclabs.dev/v1alpha1", Scope: "Cluster",
		Spec: map[string]FieldDoc{
			"displayName": {Type: "string", Required: true},
			"image":       {Type: "string", Required: true},
			"scopes":      {Type: "[]string", Enum: []string{"devbox", "aicoder", "train", "infer", "rl", "sandbox"}},
			"warmup":      {Type: "object", Note: "enabled pre-pulls the image on matching nodes"},
		},
	},
	"imagebuild": {
		Kind: "ImageBuild", APIVersion: "image.scclabs.dev/v1alpha1", Scope: "Namespaced",
		Spec: map[string]FieldDoc{
			"workspace":   {Type: "string", Required: true},
			"mode":        {Type: "string", Required: true, Enum: []string{"BuildKit", "Snapshot", "Import", "Commit"}},
			"targetImage": {Type: "string", Required: true},
			"sourceRef":   {Type: "string", Note: "devbox name for Snapshot / Commit modes"},
		},
	},
	"managedcluster": {
		Kind: "ManagedCluster", APIVersion: "cluster.scclabs.dev/v1alpha1", Scope: "Cluster",
		Spec: map[string]FieldDoc{
			"displayName":         {Type: "string", Required: true},
			"region":              {Type: "string", Required: true},
			"connectMode":         {Type: "string", Enum: []string{"Direct", "Tunnel"}},
			"enabledCapabilities": {Type: "[]string", Enum: []string{"devbox", "train", "infer", "rl", "sandbox"}},
		},
	},
}

// KnownKinds returns the sorted schema keys.
func KnownKinds() []string {
	out := make([]string, 0, len(schemaCatalog))
	for k := range schemaCatalog {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ExampleFor returns the minimal example of a kind, used by MCP tools.
func ExampleFor(kind string) (any, bool) {
	e, ok := schemaCatalog[strings.ToLower(kind)]
	return e.Example, ok
}

// SpecTypes maps a schema key to its spec struct name, so the catalog and the
// API types can be checked against each other in one place. The boundary test
// asserts every key here has a schema entry; keep the two in step.
var SpecTypes = map[string]string{
	"devbox":         "DevBoxSpec",
	"trainjob":       "TrainJobSpec",
	"inferservice":   "InferServiceSpec",
	"rljob":          "RLJobSpec",
	"sandboxpool":    "SandboxPoolSpec",
	"sandboxclaim":   "SandboxClaimSpec",
	"workspace":      "WorkspaceSpec",
	"instancetype":   "InstanceTypeSpec",
	"sshkey":         "SSHKeySpec",
	"clusterimage":   "ClusterImageSpec",
	"imagebuild":     "ImageBuildSpec",
	"managedcluster": "ManagedClusterSpec",
}
