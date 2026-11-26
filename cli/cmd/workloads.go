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

package cmd

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/apiclient"
	"github.com/scclabs/kubeport/cli/ui"
)

// NewTrainCommand builds `kpctl train`.
func NewTrainCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:   "train",
		Short: "Distributed training jobs, job groups and scale benchmarks",
	}
	c.AddCommand(
		newTrainSubmit(a),
		simpleList(a, "trainjobs", "", "List training jobs with workers and phase"),
		newWorkloadAction(a, "trainjobs", "get"),
		newLogsCommand(a, "trainjobs", "Stream training job logs"),
		newTrainExec(a),
		newTrainDumpStacks(a),
		newWorkloadAction(a, "trainjobs", "stop"),
		newTrainGroupCommand(a),
		newBenchmark(a),
	)
	return c
}

// newTrainExec builds `kpctl train exec`: one command, inside one worker rank,
// with stdout, stderr and the remote exit code coming back as JSON.
//
// The command exits 0 when the call itself succeeded, even when the remote
// command failed -- the remote exit code is in the result, and conflating the
// two would make a job-side failure look like a kpctl-side one. There is no
// TTY and no stdin (that is the SSH gateway's job), and the rank is resolved
// server-side, so a pod name is never accepted in place of a rank.
func newTrainExec(a *ui.Attributes) *cobra.Command {
	var rank int32
	c := &cobra.Command{
		Use:   "exec JOB -- COMMAND...",
		Short: "Run one command inside a worker rank of a running training job",
		Long: `Run one command inside one worker rank of a running TrainJob.

The rank defaults to 0, the rendezvous rank; --rank picks another. A stuck job
is exactly the case this is for: its logs can show that it hangs, but only a
command aimed at one rank can say which rank is stuck and on what.`,
		Args: cobra.MinimumNArgs(2),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			body := map[string]any{"command": args[1:], "rank": rank}
			if err := cl.Post(cmd.Context(), "/api/v1/trainjobs/"+url.PathEscape(args[0])+":exec", body, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().Int32Var(&rank, "rank", 0, "worker rank to run in (0 is the rendezvous rank)")
	return c
}

func newTrainGroupCommand(a *ui.Attributes) *cobra.Command {
	var file string
	c := &cobra.Command{
		Use:     "group",
		Aliases: []string{"groups"},
		Short:   "Manage TrainJobGroups (sequential or parallel sweep/experiment groups)",
	}
	submit := &cobra.Command{
		Use:   "submit [-f FILE]",
		Short: "Submit a TrainJobGroup from a manifest",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			body, err := loadManifest(file)
			if err != nil {
				return err
			}
			return createAndMaybeWait(a, cmd, cl, "/api/v1/trainjobgroups", body, "train job group")
		}),
	}
	submit.Flags().StringVarP(&file, "file", "f", "-", "manifest path (- for stdin)")
	c.AddCommand(
		submit,
		simpleList(a, "trainjobgroups", "", "List training job groups"),
		newWorkloadAction(a, "trainjobgroups", "get"),
		newKindDeleteCommand(a, "trainjobgroups", "Delete a training job group"),
	)
	return c
}

func newTrainSubmit(a *ui.Attributes) *cobra.Command {
	var file string
	c := &cobra.Command{
		Use:   "submit [-f FILE]",
		Short: "Submit a training job from a manifest or a JSON/YAML body",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			body, err := loadManifest(file)
			if err != nil {
				return err
			}
			return createAndMaybeWait(a, cmd, cl, "/api/v1/trainjobs", body, "train job")
		}),
	}
	c.Flags().StringVarP(&file, "file", "f", "-", "manifest path (- for stdin)")
	return c
}

// newWorkloadAction builds one verb against one workload family.
//
// The family is a parameter because a copy of this helper hard-coded to
// trainjobs silently sent `infer logs` and `rl get` to the training API: the
// commands existed and exit 0, they just answered about the wrong object.
func newWorkloadAction(a *ui.Attributes, plural, verb string) *cobra.Command {
	short := map[string]string{
		"get":     "Show one object in full",
		"stop":    "Stop the object",
		"status":  "Show role-by-role progress",
		"pause":   "Pause the object",
		"unpause": "Unpause the object",
		"enable":  "Enable the object",
		"disable": "Disable the object",
	}[verb]
	return &cobra.Command{
		Use:   verb + " NAME",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			base := "/api/v1/" + plural + "/" + url.PathEscape(args[0])
			var out any
			switch verb {
			case "stop", "pause", "unpause", "enable", "disable":
				if err := cl.Post(cmd.Context(), base+":"+verb, nil, &out); err != nil {
					return err
				}
			case "get", "status":
				// `status` is the rl-era spelling of the same document `get`
				// returns; both read the object directly at base.
				if err := cl.Get(cmd.Context(), base, &out); err != nil {
					return err
				}
			default:
				if err := cl.Get(cmd.Context(), base+"/"+verb, &out); err != nil {
					return err
				}
			}
			return emit(a, out)
		}),
	}
}

func newBenchmark(a *ui.Attributes) *cobra.Command {
	var file string
	c := &cobra.Command{
		Use:   "benchmark [-f FILE]",
		Short: "Run or inspect multi-step scale benchmarks (e.g. 8 → 64 → 256 → 1024 cards)",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			body, err := loadManifest(file)
			if err != nil {
				return err
			}
			return createAndMaybeWait(a, cmd, cl, "/api/v1/benchmarksuites", body, "benchmark")
		}),
	}
	c.Flags().StringVarP(&file, "file", "f", "-", "manifest path (- for stdin)")
	c.AddCommand(
		simpleList(a, "benchmarksuites", "", "List benchmark suites"),
		newWorkloadAction(a, "benchmarksuites", "get"),
		newKindDeleteCommand(a, "benchmarksuites", "Delete a benchmark suite"),
	)
	return c
}

// NewInferCommand builds `kpctl infer`.
func NewInferCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:   "infer",
		Short: "Model serving: deploy, scale, staged rollout and logs",
	}
	c.AddCommand(
		newInferDeploy(a),
		simpleList(a, "inferservices", "", "List inference services with replicas and URL"),
		newWorkloadAction(a, "inferservices", "get"),
		newInferScale(a),
		newInferRollout(a),
		newWorkloadAction(a, "inferservices", "pause"),
		newWorkloadAction(a, "inferservices", "unpause"),
		newLogsCommand(a, "inferservices", "Stream inference service logs"),
		newKindDeleteCommand(a, "inferservices", "Delete an inference service"),
	)
	return c
}

func newInferDeploy(a *ui.Attributes) *cobra.Command {
	var file string
	c := &cobra.Command{
		Use:   "deploy [-f FILE]",
		Short: "Deploy a model serving endpoint",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			body, err := loadManifest(file)
			if err != nil {
				return err
			}
			return createAndMaybeWait(a, cmd, cl, "/api/v1/inferservices", body, "inference service")
		}),
	}
	c.Flags().StringVarP(&file, "file", "f", "-", "manifest path (- for stdin)")
	return c
}

func newInferScale(a *ui.Attributes) *cobra.Command {
	var replicas int32
	c := &cobra.Command{
		Use:   "scale NAME",
		Short: "Set the replica count, including 0 to stop billing",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			body := map[string]any{"replicas": replicas}
			if err := cl.Post(cmd.Context(), "/api/v1/inferservices/"+url.PathEscape(args[0])+":scale", body, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().Int32Var(&replicas, "replicas", 1, "desired replica count")
	return c
}

func newInferRollout(a *ui.Attributes) *cobra.Command {
	var image, strategy string
	var percent int32
	c := &cobra.Command{
		Use:   "rollout NAME",
		Short: "Start a controlled canary or rolling upgrade",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			body := map[string]any{"image": image, "strategy": strategy, "canaryTrafficPercent": percent}
			if err := cl.Post(cmd.Context(), "/api/v1/inferservices/"+url.PathEscape(args[0])+":rollout", body, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringVar(&image, "image", "", "new image reference")
	c.Flags().StringVar(&strategy, "strategy", "Canary", "Canary | RollingUpdate | ManualBatch")
	c.Flags().Int32Var(&percent, "canary-percent", 10, "share of traffic sent to the canary")
	return c
}

// NewRLCommand builds `kpctl rl`.
func NewRLCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:   "rl",
		Short: "Reinforcement learning jobs (GRPO / PPO / Agentic RL)",
	}
	c.AddCommand(
		newManifestSubmit(a, "rl", "RLJob", "Submit a multi-role RL job"),
		simpleList(a, "rljobs", "", "List RL jobs with step progress and role readiness"),
		newWorkloadAction(a, "rljobs", "get"),
		newWorkloadAction(a, "rljobs", "status"),
		newLogsCommand(a, "rljobs", "Stream RL job logs"),
		newWorkloadAction(a, "rljobs", "stop"),
	)
	return c
}

// NewSandboxCommand builds `kpctl sandbox`.
func NewSandboxCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:   "sandbox",
		Short: "Claim isolated sandboxes for agent execution and RL evaluation",
	}
	claimsList := simpleList(a, "sandboxclaims", "", "List claimed sandboxes")
	claimsList.Use = "claims"
	claimsList.Aliases = []string{"claim-list"}
	c.AddCommand(
		newSandboxClaim(a),
		simpleList(a, "sandboxpools", "", "List sandbox pools with warm and claimed counts"),
		claimsList,
		newWorkloadAction(a, "sandboxclaims", "get"),
		newLogsCommand(a, "sandboxes", "Stream sandbox pod logs"),
		newSandboxExec(a),
		newSandboxTransfer(a, "upload"),
		newSandboxTransfer(a, "download"),
		newSandboxRelease(a),
	)
	return c
}

func newSandboxClaim(a *ui.Attributes) *cobra.Command {
	var (
		name string
		pool string
		ttl  int32
	)
	c := &cobra.Command{
		Use:   "claim --pool POOL",
		Short: "Claim a sandbox from a warm pool",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			if pool == "" {
				return &ui.Error{
					Code:    "BAD_ARGS",
					Message: "--pool is required",
					Hint:    "list pools with `kpctl sandbox list`",
				}
			}
			claimName := resourceNameOrGenerated(name, "claim", a.IdempotencyKey)
			body := map[string]any{"name": claimName, "pool": pool, "ttlSeconds": ttl}
			if cl.Workspace != "" {
				body["workspace"] = cl.Workspace
			}
			return createAndMaybeWait(a, cmd, cl, "/api/v1/sandboxclaims", body, "sandbox claim")
		}),
	}
	c.Flags().StringVar(&name, "name", "", "claim object name (auto-generated when omitted)")
	c.Flags().StringVar(&pool, "pool", "", "SandboxPool name (required)")
	c.Flags().Int32Var(&ttl, "ttl", 1800, "claim lifetime in seconds")
	return c
}

// resourceNameOrGenerated returns explicit when set, a stable hash name when
// idemKey is provided (so retried creates remain idempotent), or a random name.
func resourceNameOrGenerated(explicit, prefix, idemKey string) string {
	if explicit != "" {
		return explicit
	}
	if key := strings.TrimSpace(idemKey); key != "" {
		sum := sha256.Sum256([]byte(prefix + "|" + key))
		return prefix + "-" + hex.EncodeToString(sum[:4])
	}
	return randomResourceName(prefix)
}

func randomResourceName(prefix string) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return prefix + "-" + hex.EncodeToString(b[:])
}

func newSandboxExec(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "exec CLAIM -- COMMAND...",
		Short: "Execute a command inside a claimed sandbox",
		Args:  cobra.MinimumNArgs(2),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			body := map[string]any{"command": args[1:]}
			if err := cl.Post(cmd.Context(), "/api/v1/sandboxclaims/"+url.PathEscape(args[0])+":exec", body, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

// newSandboxTransfer builds `kpctl sandbox upload` and `cp`-style `download`.
//
// The payload crosses the wire as a tar stream, because that is the one file
// tool every sandbox image has: no sftp, no shared mount, and `cp` cannot
// carry a directory. kp-apiserver re-emits the tar entry by entry so the sandbox
// only ever sees names it has vetted.
func newSandboxTransfer(a *ui.Attributes, verb string) *cobra.Command {
	usage := verb + " CLAIM LOCAL REMOTE"
	argCheck := cobra.ExactArgs(3)
	if verb == "download" {
		usage = "download CLAIM REMOTE [LOCAL]"
		argCheck = cobra.RangeArgs(2, 3)
	}
	c := &cobra.Command{
		Use:   usage,
		Short: "Move a file in or out of a claimed sandbox",
		Long: `Move a file in or out of a claimed sandbox.

Remote paths are absolute and address the sandbox's own filesystem, so
"REMOTE" is where the file ends up (upload) or where it is read from
(download). Download without LOCAL writes to the local basename.`,
		Args: argCheck,
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			claim := url.PathEscape(args[0])
			if verb == "upload" {
				local, remote := args[1], args[2]
				return sandboxUpload(a, cmd, cl, claim, local, remote)
			}
			local := ""
			if len(args) == 3 {
				local = args[2]
			}
			return sandboxDownload(a, cmd, cl, claim, args[1], local)
		}),
	}
	return c
}

func newSandboxRelease(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "release CLAIM",
		Short: "Release a claim back to the pool",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			if err := cl.Post(cmd.Context(), "/api/v1/sandboxclaims/"+url.PathEscape(args[0])+":release", nil, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

// stackDump mirrors the :dumpStacks answer so the CLI can render it for a
// human without asking the API server for a second shape. The wire document is
// the contract; this is one reader of it.
type stackDump struct {
	Job       string       `json:"job"`
	Command   []string     `json:"command"`
	Collected int          `json:"collected"`
	Failed    int          `json:"failed"`
	Groups    []stackGroup `json:"groups"`
	Ranks     []stackRank  `json:"ranks"`
}

// stackGroup is one distinct stack and the ranks that share it. The ranks come
// smallest-first, and a single-rank group is a rank that disagrees with every
// other -- which in a collective hang is usually the one being waited on.
type stackGroup struct {
	Stack string  `json:"stack"`
	Ranks []int32 `json:"ranks"`
}

// stackRank is the per-rank row: which group it landed in, and why it has no
// stack when it has none.
type stackRank struct {
	Rank  int32  `json:"rank"`
	Group int    `json:"group"`
	Error string `json:"error,omitempty"`
}

// newTrainDumpStacks builds `kpctl train dumpstacks`: every worker rank's stack
// collected in one call, then clustered by the API server so the caller reads
// the distinct stacks rather than one dump per rank.
//
// It is the read side of a hang. `train exec` aims one command at one rank and
// answers "is rank 7 stuck"; this asks the whole job at once, which is the only
// way to tell a rank that is stuck apart from one that is waiting on another.
// Partial failure is not an error: a rank that timed out says so in its row and
// the other ranks still answer, because a hang is exactly when some ranks
// cannot be reached at all.
func newTrainDumpStacks(a *ui.Attributes) *cobra.Command {
	var (
		ranks     string
		container string
		timeout   ui.Duration
	)
	c := &cobra.Command{
		Use:   "dumpstacks JOB [-- COMMAND...]",
		Short: "Collect every worker rank's stack at once and show the distinct ones",
		Long: `Collect one stack per worker rank of a running TrainJob and group the
ranks whose stacks are the same.

With no COMMAND the job's ranks are sampled with py-spy, which the training
image has to provide: if it does not, every rank says so rather than silently
falling back to another tool. COMMAND replaces the sampler and runs in each
rank, so the output is whatever that command prints on stdout.

A rank that times out or fails is reported as a rank without a stack and does
not fail the call -- the ranks that did answer are the point.`,
		Args: cobra.MinimumNArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			body := map[string]any{}
			if len(args) > 1 {
				body["command"] = args[1:]
			}
			if container != "" {
				body["container"] = container
			}
			if ranks != "" {
				list, err := parseRanks(ranks)
				if err != nil {
					return err
				}
				body["ranks"] = list
			}
			if timeout.Duration > 0 {
				body["timeoutSeconds"] = int32(timeout.Seconds())
			}
			var out stackDump
			if err := cl.Post(cmd.Context(), "/api/v1/trainjobs/"+url.PathEscape(args[0])+":dumpStacks", body, &out); err != nil {
				return err
			}
			if a.Output == "table" {
				return renderStackDump(os.Stdout, &out)
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringVar(&ranks, "ranks", "", "comma-separated worker ranks to collect (default: every rank)")
	c.Flags().StringVar(&container, "container", "", "container to sample (default: the pod's first)")
	c.Flags().Var(&timeout, "timeout", "per-rank time limit, e.g. 15s (default 15s, ceiling 5m)")
	return c
}

// parseRanks reads --ranks. Ranges are deliberately not accepted: "3-7" has no
// agreed convention for whether the endpoints are ranks or array positions, and
// a silently misread range would collect the wrong ranks and look like an answer.
func parseRanks(s string) ([]int32, error) {
	parts := strings.Split(s, ",")
	out := make([]int32, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		n, err := strconv.ParseInt(p, 10, 32)
		if err != nil {
			return nil, &ui.Error{
				Code:    "BAD_ARGS",
				Message: fmt.Sprintf("--ranks %q is not a list of whole ranks", s),
				Hint:    "name them one by one, e.g. --ranks 0,7,63",
			}
		}
		out = append(out, int32(n))
	}
	if len(out) == 0 {
		return nil, &ui.Error{
			Code:    "BAD_ARGS",
			Message: "--ranks is empty",
			Hint:    "omit --ranks to collect every rank",
		}
	}
	return out, nil
}

// renderStackDump prints the grouped answer for a terminal.
//
// The JSON document is the contract and agents read it; this is the same answer
// laid out so a human can see the shape of a hang at a glance -- how many ranks
// agree, and which ones do not. Groups print in the server's order, smallest
// first, because in a collective hang the minority stack is the one everyone
// else is blocked on.
func renderStackDump(w io.Writer, out *stackDump) error {
	total := out.Collected + out.Failed
	if _, err := fmt.Fprintf(w, "TrainJob %s: %d of %d ranks produced a stack\n", out.Job, out.Collected, total); err != nil {
		return err
	}
	if len(out.Command) > 0 {
		if _, err := fmt.Fprintf(w, "sampled with: %s\n", strings.Join(out.Command, " ")); err != nil {
			return err
		}
	}
	for i, g := range out.Groups {
		if _, err := fmt.Fprintf(w, "\n--- group %d: %s (%d) ---\n%s\n",
			i, rankList(g.Ranks), len(g.Ranks), strings.TrimRight(g.Stack, "\n")); err != nil {
			return err
		}
	}
	failed := make([]stackRank, 0, out.Failed)
	for _, r := range out.Ranks {
		if r.Error != "" {
			failed = append(failed, r)
		}
	}
	if len(failed) > 0 {
		if _, err := fmt.Fprintf(w, "\nno stack:\n"); err != nil {
			return err
		}
		for _, r := range failed {
			if _, err := fmt.Fprintf(w, "  rank %d: %s\n", r.Rank, r.Error); err != nil {
				return err
			}
		}
	}
	return nil
}

// rankList names a group's ranks the way a person would: one rank, or a run.
func rankList(ranks []int32) string {
	switch len(ranks) {
	case 0:
		return "no ranks"
	case 1:
		return "rank " + strconv.Itoa(int(ranks[0]))
	}
	lo, hi := ranks[0], ranks[0]
	contiguous := true
	for _, r := range ranks[1:] {
		if r != hi+1 {
			contiguous = false
		}
		hi = r
	}
	if contiguous {
		return fmt.Sprintf("ranks %d-%d", lo, hi)
	}
	parts := make([]string, 0, len(ranks))
	for _, r := range ranks {
		parts = append(parts, strconv.Itoa(int(r)))
	}
	return "ranks " + strings.Join(parts, ",")
}
