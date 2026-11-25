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
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/kinds"
)

// Bounds on one :dumpStacks call. A hung 128-rank job is the case this action
// exists for, so the numbers are picked to make that call finish rather than to
// be generous with any one rank.
const (
	// maxStackRanks caps how many ranks one call may visit. Its real job is to
	// keep stackOutputBudget an honest bound: without a ceiling, "every rank" of
	// a job claiming a million workers is a memory bound nobody can state. A job
	// above it is told to name the ranks it cares about instead.
	maxStackRanks = 1024
	// stackOutputBudget is the heap the whole fan-out may hold at once, divided
	// evenly among the ranks it visits (stackOutputPerRank). The command is
	// caller-supplied, so without this 1024 ranks each allowed the single-exec
	// ceiling of 4 MiB would be gigabytes in this process.
	stackOutputBudget = 32 << 20
	// stackOutputFloor keeps one rank's share big enough for a real torch stack,
	// which is kilobytes.
	stackOutputFloor = 32 << 10
	// stackLanes is how many ranks are collected at once. Concurrency is what
	// makes one call replace 128 calls; the lanes are what keeps it from opening
	// one SPDY connection per rank against the API server and every kubelet.
	stackLanes = 16
	// defaultStackTimeout is one rank's budget. A stack is already resident
	// memory: the dump either attaches quickly or the rank is wedged past the
	// point where waiting helps.
	defaultStackTimeout = 15 * time.Second
	maxStackTimeout     = 300 * time.Second
	// maxStackBudget caps the whole call, so a large fan-out cannot hold a
	// request (and its exec streams) open indefinitely. Ranks that never got
	// their turn are reported as timed out rather than failing the call.
	maxStackBudget = 10 * time.Minute
)

// defaultStackCommand is what runs when the caller does not pick a command.
//
// py-spy is the default and *only* the default: if the image has no py-spy the
// command says so and exits 127, which the rank's own row reports. Quietly
// substituting another tool -- gdb, /proc/<pid>/stack -- would answer a question
// nobody asked and read like a real stack.
//
// Every python-ish process is dumped rather than PID 1, because in a torchrun
// job PID 1 is the launcher, whose stack is a correct and useless "waiting for
// children". /proc is scanned instead of asking the runtime so this stays a
// plain shell snippet with no dependency on the training framework.
const defaultStackCommand = `if ! command -v py-spy >/dev/null 2>&1; then
  echo "py-spy is not installed in this image; pass an explicit command to dump stacks another way" >&2
  exit 127
fi
found=0
for d in /proc/[0-9]*; do
  [ -r "$d/comm" ] || continue
  comm=$(cat "$d/comm" 2>/dev/null) || continue
  case "$comm" in
    *python*|*pt_main*|*torch*) ;;
    *) continue ;;
  esac
  found=1
  pid=${d#/proc/}
  echo "== pid $pid ($comm) =="
  py-spy dump --pid "$pid" 2>&1 || true
done
if [ "$found" = 0 ]; then
  echo "no python process is running in this rank to dump" >&2
  exit 3
fi`

// dumpStacksRequest is the body of
// POST /v1/workspaces/{ws}/trainjobs/{job}:dumpStacks.
//
// Every field is optional, which is the point: the useful request is "collect
// every rank", so a body-less POST is a valid call and the defaults are the
// answer rather than a form to fill in.
type dumpStacksRequest struct {
	// Command replaces the default stack producer. What a stack is, is the
	// caller's business: py-spy, gdb, cat /proc/<pid>/stack, a framework's own
	// dump hook.
	Command   []string `json:"command,omitempty"`
	Container string   `json:"container,omitempty"`
	// Ranks narrows the collection. Absent means every rank in [0, spec.workers).
	Ranks []int32 `json:"ranks,omitempty"`
	// TimeoutSeconds is one rank's budget; it defaults to defaultStackTimeout.
	TimeoutSeconds int32 `json:"timeoutSeconds,omitempty"`
}

// rankStack is one rank's row in the answer: what came back, which group it
// landed in, and -- when it produced nothing -- why.
//
// The raw output is deliberately not repeated here. It is in the group this
// rank points at, once, which is the whole reason to cluster: 128 identical
// dumps pasted 128 times is the thing this action exists to avoid.
type rankStack struct {
	Rank int32  `json:"rank"`
	Pod  string `json:"pod,omitempty"`
	// ExitCode is the remote command's own exit status, as in :exec.
	ExitCode int `json:"exitCode"`
	// Group indexes Groups; -1 means this rank produced no stack, which Error
	// then explains.
	Group     int    `json:"group"`
	Error     string `json:"error,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

// stackGroup is one distinct stack and the ranks that reported it. Stack is the
// *raw* output of the lowest-ranked member, not the normalized form it was
// grouped by: normalization erases the pids and addresses a reader wants.
type stackGroup struct {
	Stack string  `json:"stack"`
	Ranks []int32 `json:"ranks"`
}

type dumpStacksResponse struct {
	Job     string   `json:"job"`
	Command []string `json:"command"`
	// Collected and Failed split Ranks in two. A 200 with Collected 0 is not
	// "the job has nothing to show": it means the collection failed everywhere,
	// and the per-rank errors say why.
	Collected int          `json:"collected"`
	Failed    int          `json:"failed"`
	Groups    []stackGroup `json:"groups"`
	Ranks     []rankStack  `json:"ranks"`
}

// stackExec runs one command in one rank's pod. It is the seam the fan-out is
// built on: production binds it to the exec pipeline, and a test binds it to a
// fake so that concurrency, timeouts and grouping are exercised without a
// kubelet to exec into.
type stackExec func(ctx context.Context, pod *corev1.Pod, container string, command []string) execResponse

// stackExecFactory builds that seam for one call, given the per-rank output
// allowance the call's rank count implies.
//
// It is a factory rather than a plain function because the allowance is not
// known until the job has been read: how much of the fan-out's output budget
// each rank may have depends on how many ranks are being visited, and the
// caller of the action does not decide that -- spec.workers does.
type stackExecFactory func(perRankOutput int) stackExec

// dumpStacks collects a stack from every rank of a job in one call and folds
// the ranks that agree into groups.
//
// The problem it solves is arithmetic. A 128-rank collective hang prints the
// same nothing on every pod, so :exec -- one rank per call -- leaves the
// operator with 128 calls and an eyeball diff. Here one call visits all of them
// concurrently, and the answer is not 128 dumps but the handful of distinct
// stacks they contain, smallest group first: the ranks that agree are the ones
// waiting, and the odd stack out is the one that is worth reading.
//
// A rank that fails is reported, not fatal. Half a cluster answering is exactly
// the evidence a hang investigation is made of, so the call answers 200 with the
// reasons attached.
func (s *Server) dumpStacks(w http.ResponseWriter, r *http.Request, sc *scoped, kind *kinds.Kind, job, ns string, execFor stackExecFactory) {
	req, ok := readStackBody(w, r)
	if !ok {
		return
	}
	if ns == "" {
		writeErr(w, api.BadRequest("dumpStacks needs a workspace", "pass --workspace so the API server knows which namespace the job is in"))
		return
	}

	workers, phase, err := s.trainJobWorkers(r.Context(), sc, kind, job, ns)
	if err != nil {
		writeErr(w, err)
		return
	}
	if workers > maxStackRanks {
		writeErr(w, &api.Error{Status: http.StatusBadRequest, Code: api.CodeBadRequest,
			Message: fmt.Sprintf("TrainJob %s claims %s, more than the %d ranks one dumpStacks call collects",
				job, pluralWorkers(workers), maxStackRanks),
			Hint: "name the ranks to collect, e.g. \"ranks\": [0, 1, 2]"})
		return
	}
	ranks, err := stackRanks(job, workers, req.Ranks)
	if err != nil {
		writeErr(w, err)
		return
	}
	pods, err := s.trainJobRankPods(r.Context(), sc, job, ns)
	if err != nil {
		writeErr(w, err)
		return
	}

	command := req.Command
	if len(command) == 0 {
		command = []string{"sh", "-c", defaultStackCommand}
	}
	per := stackOutputPerRank(len(ranks))
	timeout := defaultStackTimeout
	if req.TimeoutSeconds > 0 {
		timeout = time.Duration(req.TimeoutSeconds) * time.Second
	}
	exec := execFor(per)

	budget := stackBudget(len(ranks), timeout)
	ctx, cancel := context.WithTimeout(r.Context(), budget)
	defer cancel()

	// One slot per lane, so the fan-out never exceeds stackLanes concurrent
	// execs however many ranks were asked for. A channel rather than
	// golang.org/x/sync: it is an indirect dependency, and this is four lines.
	lanes := make(chan struct{}, stackLanes)
	raw := make([]string, len(ranks))
	rows := make([]rankStack, len(ranks))
	var wg sync.WaitGroup
	for i, rank := range ranks {
		pod := pods[rank]
		if pod == nil {
			rows[i] = rankStack{Rank: rank, Group: -1,
				Error: "no Running pod for this rank; " + rankAbsentHint(job, phase)}
			continue
		}
		wg.Add(1)
		lanes <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-lanes }()
			rctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			res := exec(rctx, pod, req.Container, command)
			raw[i] = res.Stdout
			row := rankStack{Rank: rank, Pod: pod.Name, ExitCode: res.ExitCode, Truncated: res.Truncated}
			row.Error = stackErr(res, rctx, timeout)
			rows[i] = row
		}()
	}
	wg.Wait()

	stacks := make([]rankedStack, 0, len(ranks))
	for i := range ranks {
		// A rank whose command failed has nothing to cluster: its stderr is
		// already in its row, and grouping a partial dump against a full one
		// would say two ranks agree when one of them was cut off.
		if rows[i].Error == "" {
			stacks = append(stacks, rankedStack{Rank: ranks[i], Raw: raw[i]})
		}
	}
	groups, group := stackGroups(stacks)
	out := dumpStacksResponse{Job: job, Command: command, Groups: groups, Ranks: rows}
	for i := range out.Ranks {
		if g, ok := group[out.Ranks[i].Rank]; ok {
			out.Ranks[i].Group = g
			out.Collected++
			continue
		}
		out.Ranks[i].Group = -1
		out.Failed++
	}
	writeJSON(w, http.StatusOK, out)
}

// stackErr turns one rank's exec result into the reason it has no stack, or ""
// when it produced one.
//
// A per-rank deadline is named as such rather than passed through as
// "context deadline exceeded": an operator reading a wall of identical rows
// needs to know at a glance whether the rank had nothing to say or the dump
// never came back.
func stackErr(res execResponse, ctx context.Context, timeout time.Duration) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Sprintf("timed out after %s", timeout)
	}
	if res.ExitCode != 0 {
		detail := firstLine(res.Stderr)
		if detail == "" {
			detail = firstLine(res.Stdout)
		}
		if detail == "" {
			return fmt.Sprintf("the command exited %d without saying why", res.ExitCode)
		}
		return fmt.Sprintf("the command exited %d: %s", res.ExitCode, detail)
	}
	if strings.TrimSpace(res.Stdout) == "" {
		return "the command produced no stack on stdout"
	}
	return ""
}

// firstLine is the one line worth repeating out of a stream: enough to name the
// cause, short enough to sit in a table.
func firstLine(s string) string {
	for line := range strings.SplitSeq(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			if len(line) > 200 {
				return line[:200] + "..."
			}
			return line
		}
	}
	return ""
}

// readStackBody parses a dumpStacks body, writing the error response itself.
//
// An absent body is accepted here, unlike every other action: the defaults are
// the useful request, and "POST and read the answer" is how this action gets
// used from a shell.
func readStackBody(w http.ResponseWriter, r *http.Request) (*dumpStacksRequest, bool) {
	raw, err := readBodyOptional(w, r)
	if err != nil {
		writeErr(w, err)
		return nil, false
	}
	var req dumpStacksRequest
	if strings.TrimSpace(string(raw)) != "" {
		if err := json.Unmarshal(raw, &req); err != nil {
			writeErr(w, api.BadRequest("dumpStacks body: "+err.Error(),
				`{"timeoutSeconds": 10, "ranks": [0, 1, 2]}`))
			return nil, false
		}
	}
	if req.TimeoutSeconds < 0 {
		writeErr(w, api.BadRequest("timeoutSeconds cannot be negative", "seconds one rank may take, e.g. 15"))
		return nil, false
	}
	if int64(req.TimeoutSeconds) > int64(maxStackTimeout/time.Second) {
		writeErr(w, api.BadRequest(
			fmt.Sprintf("timeoutSeconds %d is longer than the %ds ceiling", req.TimeoutSeconds, int(maxStackTimeout/time.Second)),
			"a stack is resident memory: if it did not come back in 300s the rank is wedged past where waiting helps"))
		return nil, false
	}
	return &req, true
}

// stackRanks turns the request's rank list into the ranks to visit: absent means
// every rank the job has, and a list is checked, de-duplicated and sorted, so
// each rank is answered once however the caller spelled it.
func stackRanks(job string, workers int64, want []int32) ([]int32, error) {
	if len(want) == 0 {
		all := make([]int32, 0, workers)
		for r := range int(workers) {
			all = append(all, int32(r))
		}
		return all, nil
	}
	seen := make(map[int32]bool, len(want))
	out := make([]int32, 0, len(want))
	for _, r := range want {
		if err := checkRank(job, workers, r); err != nil {
			return nil, err
		}
		if seen[r] {
			continue
		}
		seen[r] = true
		out = append(out, r)
	}
	slices.Sort(out)
	return out, nil
}

// stackBudget is how long the whole fan-out may take: enough for every rank to
// get its own timeout through the lanes, capped so a large call cannot hold a
// request open for as long as it likes.
//
// The cap is not a hidden failure mode. Ranks that never get their turn come
// back as timed out in their own rows, so a truncated call still says which
// ranks it reached and which it did not.
func stackBudget(ranks int, per time.Duration) time.Duration {
	laps := (ranks + stackLanes - 1) / stackLanes
	return min(time.Duration(laps)*per+5*time.Second, maxStackBudget)
}

// stackOutputPerRank is one rank's share of the fan-out's output budget.
//
// The share is fixed from the rank count rather than drawn from a shared pool
// as it is used, so every rank is truncated at the same place: two ranks whose
// dumps were cut off at different points would not compare, and comparing them
// is the entire point of collecting them in one call.
func stackOutputPerRank(ranks int) int {
	if ranks < 1 {
		ranks = 1
	}
	per := stackOutputBudget / ranks
	return min(max(per, stackOutputFloor), maxExecOutput)
}

// trainJobRankPods lists a job's worker pods once and keys them by rank.
//
// Once, not once per rank: a 128-rank call would otherwise make 128 round trips
// to the API server before a single stack was collected. Only Running pods are
// kept -- a rank that exists but is not up has nothing to attach to, and saying
// that in its row is more useful than an exec that immediately ends.
func (s *Server) trainJobRankPods(ctx context.Context, sc *scoped, job, ns string) (map[int32]*corev1.Pod, error) {
	cs, err := clientsetFor(sc.cfg)
	if err != nil {
		return nil, FromAPI(err)
	}
	sel := labelTrainJob + "=" + job + "," + wellknown.LabelWorkloadKind + "=train"
	pods, err := cs.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: sel})
	if err != nil {
		return nil, FromAPI(err)
	}
	out := make(map[int32]*corev1.Pod, len(pods.Items))
	for i := range pods.Items {
		pod := &pods.Items[i]
		if pod.Status.Phase != corev1.PodRunning || pod.DeletionTimestamp != nil {
			continue
		}
		n, err := strconv.Atoi(pod.Labels[labelTrainRank])
		if err != nil || n < 0 {
			continue
		}
		// A retried round can leave two pods claiming one rank; the newer one is
		// the container that is actually running.
		if prev, ok := out[int32(n)]; ok && prev.CreationTimestamp.After(pod.CreationTimestamp.Time) {
			continue
		}
		out[int32(n)] = pod
	}
	return out, nil
}

// rankStackExec is the fan-out's production exec seam: the same exec pipeline
// as :exec, with the per-rank output allowance the fan-out computed.
func (s *Server) rankStackExec(sc *scoped) stackExecFactory {
	return func(perRankOutput int) stackExec {
		return func(ctx context.Context, pod *corev1.Pod, container string, command []string) execResponse {
			return s.runExecTo(ctx, sc, pod, container, command,
				newBoundedBuffer(perRankOutput), newBoundedBuffer(perRankOutput))
		}
	}
}

// rankedStack is one rank's raw output, paired with the rank it came from.
type rankedStack struct {
	Rank int32
	Raw  string
}

// stackGroups folds ranks that reported the same stack into one group, and
// returns the group index per rank so each row can point at its own.
//
// Groups come back smallest first. In a collective hang the ranks that agree
// are the ones doing the waiting, and the stack that differs is the one being
// waited on, so the interesting group should not be 900 lines down a page. That
// is a heuristic and it is stated as one -- a caller that wants them by size can
// sort them itself. Ties break on the lowest rank so two calls agree.
func stackGroups(stacks []rankedStack) (groups []stackGroup, index map[int32]int) {
	type acc struct {
		raw   string
		first int32
		ranks []int32
	}
	byKey := map[string]*acc{}
	var keys []string
	for _, s := range stacks {
		key := normalizeStack(s.Raw)
		if key == "" {
			continue
		}
		a, ok := byKey[key]
		if !ok {
			a = &acc{raw: s.Raw, first: s.Rank}
			byKey[key] = a
			keys = append(keys, key)
		}
		if s.Rank < a.first {
			a.raw = s.Raw
			a.first = s.Rank
		}
		a.ranks = append(a.ranks, s.Rank)
	}

	groups = make([]stackGroup, 0, len(keys))
	for _, k := range keys {
		a := byKey[k]
		slices.Sort(a.ranks)
		groups = append(groups, stackGroup{Stack: a.raw, Ranks: a.ranks})
	}
	slices.SortFunc(groups, func(a, b stackGroup) int {
		if c := cmp.Compare(len(a.Ranks), len(b.Ranks)); c != 0 {
			return c
		}
		return cmp.Compare(a.Ranks[0], b.Ranks[0])
	})

	index = make(map[int32]int, len(stacks))
	for i, g := range groups {
		for _, rank := range g.Ranks {
			index[rank] = i
		}
	}
	return groups, index
}

// The three things that differ between two ranks running the same code, and
// that must not be allowed to split a group of otherwise identical stacks.
var (
	// py-spy's first line is "Process 1234: python train.py --local-rank=3".
	reStackProcHeader = regexp.MustCompile(`^Process \d+:`)
	// Addresses and thread ids are per-run, not per-rank, but they are per-rank
	// too: both are normalized for the same reason.
	reStackHex        = regexp.MustCompile(`0x[0-9a-fA-F]+`)
	reStackThread     = regexp.MustCompile(`^Thread \d+`)
	reStackThreadName = regexp.MustCompile(`Thread-\d+`)
	reStackPidText    = regexp.MustCompile(`\bpid \d+\b`)
)

// normalizeStack reduces a stack to what two ranks running the same code share,
// so that "the same stack" is an exact comparison rather than a similarity
// score. It is deliberately conservative: file names and line numbers are the
// signal and are left alone, and only things that *cannot* be the same across
// two processes -- pids, addresses, thread ids -- are rewritten.
//
// It is used as a grouping key only. What a reader sees is the raw dump.
func normalizeStack(raw string) string {
	out := make([]string, 0, strings.Count(raw, "\n")+1)
	for line := range strings.SplitSeq(raw, "\n") {
		line = strings.TrimRight(line, " \t\r")
		if line == "" {
			continue
		}
		if reStackProcHeader.MatchString(line) {
			continue
		}
		line = reStackHex.ReplaceAllString(line, "0xADDR")
		line = reStackThread.ReplaceAllString(line, "Thread N")
		line = reStackThreadName.ReplaceAllString(line, "Thread-N")
		line = reStackPidText.ReplaceAllString(line, "pid N")
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}
