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
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
)

// rankStackFixture is a py-spy dump whose differences from another rank's dump
// are exactly the ones a hang investigation is supposed to ignore: the pid, the
// rank flag in argv, the thread ids and the addresses.
func rankStackFixture(pid, localRank int, marker string) string {
	return fmt.Sprintf(`Process %d: python -m torch.distributed.run train.py --local-rank=%d
Thread %d (idle): "MainThread"
    _PyEval_EvalFrameDefault (python3.11)
    c10d::ProcessGroupNCCL::watchdogHandler (0x%x)
    train.py:42
Thread %d (active): "Thread-7 (worker)"
    %s
`, pid, localRank, pid, pid*7, pid+7, marker)
}

// TestStackGroupsFoldRanksThatAgree is the clustering contract: two ranks whose
// dumps differ only in per-process noise are one group, the rank whose stack
// really differs is its own group, and that group is reported first because in a
// collective hang the odd stack out is the one being waited on.
func TestStackGroupsFoldRanksThatAgree(t *testing.T) {
	waiting := "ncclAllReduce (libnccl.so.2)"
	groups, group := stackGroups([]rankedStack{
		{Rank: 0, Raw: rankStackFixture(120, 0, waiting)},
		{Rank: 1, Raw: rankStackFixture(131, 1, waiting)},
		{Rank: 2, Raw: rankStackFixture(142, 2, "poll (libc.so.6)")},
	})

	if len(groups) != 2 {
		t.Fatalf("groups = %d, want 2: %+v", len(groups), groups)
	}
	if got := groups[0].Ranks; len(got) != 1 || got[0] != 2 {
		t.Fatalf("first group = %v, want the single rank that differs ([2])", got)
	}
	if got := groups[1].Ranks; len(got) != 2 || got[0] != 0 || got[1] != 1 {
		t.Fatalf("second group = %v, want [0 1]", got)
	}
	// The group's stack is raw, not the normalized key it was grouped by: an
	// operator reading the answer wants the pid and the address, not 0xADDR.
	if !strings.Contains(groups[1].Stack, "Process 120:") || !strings.Contains(groups[1].Stack, "0x348") {
		t.Fatalf("group stack is normalized, want rank 0's raw dump:\n%s", groups[1].Stack)
	}
	if !strings.Contains(groups[1].Stack, "--local-rank=0") {
		t.Fatalf("group stack = %q, want the lowest rank's own dump", groups[1].Stack)
	}
	if group[0] != 1 || group[1] != 1 || group[2] != 0 {
		t.Fatalf("rank -> group = %v, want {0:1 1:1 2:0}", group)
	}
}

// TestNormalizeStackKeepsWhatIsSignal pins both halves of the normalization:
// what differs between two runs of the same code is erased, and what identifies
// the code -- file names and line numbers -- is untouched. Without the second
// half, "the same stack" would be true of every Python process on the cluster.
func TestNormalizeStackKeepsWhatIsSignal(t *testing.T) {
	a := rankStackFixture(120, 0, "ncclAllReduce (libnccl.so.2)")
	b := rankStackFixture(999, 7, "ncclAllReduce (libnccl.so.2)")
	if normalizeStack(a) != normalizeStack(b) {
		t.Fatalf("two ranks running the same code normalized differently:\n%s\n---\n%s", normalizeStack(a), normalizeStack(b))
	}
	if strings.Contains(normalizeStack(a), "Process 120") {
		t.Fatal("normalization kept the per-rank Process header, which is what splits every rank apart")
	}
	// Same code, one line moved: the stacks must not be folded together.
	moved := strings.Replace(a, "train.py:42", "train.py:43", 1)
	if normalizeStack(moved) == normalizeStack(a) {
		t.Fatal("normalization erased a line number, so different code reads as the same stack")
	}
	if normalizeStack("   \n\t\n") != "" {
		t.Fatal("an empty dump should normalize to nothing, not to whitespace")
	}
}

// TestDumpStacksCollectsEveryRankAtOnce is the action end to end against a fake
// API server and a fake exec seam: one call answers for every rank of the job,
// the ranks that agree share one dump, and the ranks that failed are reported in
// their own row instead of failing the call.
func TestDumpStacksCollectsEveryRankAtOnce(t *testing.T) {
	var selectors []string
	pods := []map[string]any{
		workerPod("job-big-0", "job-big", 0),
		workerPod("job-big-1", "job-big", 1),
		workerPod("job-big-2", "job-big", 2),
		// Rank 3 exists but is not Running: nothing to attach to, and saying so
		// beats an exec that ends the moment it starts.
		workerPod("job-big-3", "job-big", 3),
	}
	pods[3]["status"] = map[string]any{"phase": "Pending"}
	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/version":
			_, _ = w.Write([]byte(`{"major":"1","minor":"31","gitVersion":"v1.31.2"}`))
		case "/apis/train.scclabs.dev/v1alpha1/namespaces/team-a/trainjobs/job-big":
			_, _ = w.Write([]byte(`{"apiVersion":"train.scclabs.dev/v1alpha1","kind":"TrainJob","metadata":{"name":"job-big","namespace":"team-a"},"spec":{"workers":5},"status":{"phase":"Running"}}`))
		case "/api/v1/namespaces/team-a/pods":
			selectors = append(selectors, r.URL.Query().Get("labelSelector"))
			items, _ := json.Marshal(pods)
			_, _ = fmt.Fprintf(w, `{"apiVersion":"v1","kind":"PodList","items":%s}`, items)
		default:
			http.NotFound(w, r)
		}
	}))
	defer k8sSrv.Close()

	s := newStandaloneTestServer(t, k8sSrv.URL)
	sc, err := s.scope(t.Context(), &identity.Principal{User: "bob", KeyID: "other", Workspaces: []string{"team-a"}}, "gpu-bj-1", "team-a")
	if err != nil {
		t.Fatal(err)
	}
	kind, err := kinds.LookupKind("TrainJob")
	if err != nil {
		t.Fatal(err)
	}

	waiting := "ncclAllReduce (libnccl.so.2)"
	fake := &fakeStackExec{replies: map[string]execResponse{
		"job-big-0": {Stdout: rankStackFixture(120, 0, waiting)},
		"job-big-1": {Stdout: rankStackFixture(131, 1, waiting)},
		"job-big-2": {Stdout: rankStackFixture(142, 2, "poll (libc.so.6)")},
	}}
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost,
		"/v1/workspaces/team-a/trainjobs/job-big:dumpStacks", http.NoBody)
	s.dumpStacks(rec, req, sc, &kind, "job-big", "team-a", fake.factory())

	if rec.Code != http.StatusOK {
		t.Fatalf("dumpStacks = %d %s", rec.Code, rec.Body.String())
	}
	var out dumpStacksResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}

	// The pod list is one call for the whole job and carries no rank: the ranks
	// are the answer's index, not the query's.
	if len(selectors) != 1 {
		t.Fatalf("pod lists = %d, want one for the whole job: %v", len(selectors), selectors)
	}
	for _, want := range []string{"kubeport.scclabs.dev/job=job-big", "workload-kind=train"} {
		if !strings.Contains(selectors[0], want) {
			t.Fatalf("selector %q missing %q", selectors[0], want)
		}
	}
	if strings.Contains(selectors[0], "rank=") {
		t.Fatalf("selector %q narrowed to a rank, want every worker in one list", selectors[0])
	}

	// Five ranks because spec.workers says five, even though only four pods
	// exist: the rank that has no pod is part of the answer.
	if len(out.Ranks) != 5 {
		t.Fatalf("ranks = %d, want every rank of the job (5): %+v", len(out.Ranks), out.Ranks)
	}
	for i, row := range out.Ranks {
		if row.Rank != int32(i) {
			t.Fatalf("ranks[%d].Rank = %d, want the answer in rank order", i, row.Rank)
		}
	}
	if len(out.Groups) != 2 {
		t.Fatalf("groups = %d, want 2: %+v", len(out.Groups), out.Groups)
	}
	if got := out.Groups[0].Ranks; len(got) != 1 || got[0] != 2 {
		t.Fatalf("first group = %v, want the odd rank first ([2])", got)
	}
	if got := out.Groups[1].Ranks; len(got) != 2 || got[0] != 0 || got[1] != 1 {
		t.Fatalf("second group = %v, want [0 1]", got)
	}
	if out.Ranks[0].Group != 1 || out.Ranks[2].Group != 0 {
		t.Fatalf("rank -> group = %d/%d, want 1/0", out.Ranks[0].Group, out.Ranks[2].Group)
	}
	if out.Collected != 3 || out.Failed != 2 {
		t.Fatalf("collected/failed = %d/%d, want 3/2", out.Collected, out.Failed)
	}
	// Rank 3 is not Running and rank 4 has no pod at all; both are explained,
	// and neither row claims a group.
	for _, i := range []int{3, 4} {
		if out.Ranks[i].Group != -1 || out.Ranks[i].Error == "" {
			t.Fatalf("rank %d = %+v, want a stated reason and no group", i, out.Ranks[i])
		}
	}
	if !strings.Contains(out.Ranks[3].Error, "no Running pod") {
		t.Fatalf("rank 3 error = %q, want it to say the pod is not running", out.Ranks[3].Error)
	}
	if !strings.Contains(out.Ranks[4].Error, "not have started") {
		t.Fatalf("rank 4 error = %q, want the job-phase hint for a rank with no pod", out.Ranks[4].Error)
	}
	if len(out.Command) != 3 || out.Command[0] != "sh" || out.Command[1] != "-c" {
		t.Fatalf("command = %v, want the default stack producer echoed back", out.Command)
	}
	// The rank with no Running pod is never exec'd: three pods, three execs.
	if got := fake.called(); len(got) != 3 {
		t.Fatalf("execs = %v, want only the three Running ranks", got)
	}
}

// TestDumpStacksBoundsConcurrencyAndReportsTimeouts pins the two properties that
// make the fan-out safe rather than merely parallel: it visits several ranks at
// once (or a 128-rank hang would take 128 round trips), and it never exceeds
// stackLanes of them (or the call would open one exec stream per rank against
// the API server and every kubelet at once).
func TestDumpStacksBoundsConcurrencyAndReportsTimeouts(t *testing.T) {
	k8sSrv := stackFixtureServer(t, 40, 40)
	defer k8sSrv.Close()

	s := newStandaloneTestServer(t, k8sSrv.URL)
	sc, err := s.scope(t.Context(), &identity.Principal{User: "bob", KeyID: "other", Workspaces: []string{"team-a"}}, "gpu-bj-1", "team-a")
	if err != nil {
		t.Fatal(err)
	}
	kind, err := kinds.LookupKind("TrainJob")
	if err != nil {
		t.Fatal(err)
	}

	fake := &fakeStackExec{dwell: 5 * time.Millisecond}
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost,
		"/v1/workspaces/team-a/trainjobs/job-wide:dumpStacks", http.NoBody)
	s.dumpStacks(rec, req, sc, &kind, "job-wide", "team-a", fake.factory())
	if rec.Code != http.StatusOK {
		t.Fatalf("dumpStacks = %d %s", rec.Code, rec.Body.String())
	}

	if peak := fake.peakLoad(); peak < 2 {
		t.Fatalf("peak concurrency = %d, want the ranks collected in parallel", peak)
	} else if peak > stackLanes {
		t.Fatalf("peak concurrency = %d, want at most %d lanes", peak, stackLanes)
	}
	// Every rank with nothing to say is reported rather than dropped, and the
	// call is still a 200: half a cluster answering is the evidence a hang
	// investigation is made of.
	var out dumpStacksResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Collected != 0 || out.Failed != 40 {
		t.Fatalf("collected/failed = %d/%d, want 0/40 with every reason stated", out.Collected, out.Failed)
	}
	for _, row := range out.Ranks {
		if row.Error == "" {
			t.Fatalf("rank %d has no error, want the fake's refusal recorded: %+v", row.Rank, row)
		}
	}
}

// TestStackErrNamesWhyARankHasNoStack checks the three ways a rank comes back
// empty are told apart: a rank that ran out of time, a command that failed, and
// a command that succeeded without printing a stack.
func TestStackErrNamesWhyARankHasNoStack(t *testing.T) {
	expired, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	<-expired.Done()

	if got := stackErr(execResponse{ExitCode: 1, Stderr: "context deadline exceeded"}, expired, 15*time.Second); got != "timed out after 15s" {
		t.Fatalf("expired ctx = %q, want the timeout named rather than passed through", got)
	}
	got := stackErr(execResponse{ExitCode: 127, Stderr: "py-spy is not installed in this image\nsecond line"}, context.Background(), time.Second)
	if got != "the command exited 127: py-spy is not installed in this image" {
		t.Fatalf("missing tool = %q, want the exit code and the first line of stderr", got)
	}
	if got := stackErr(execResponse{ExitCode: 0, Stdout: "\n\t\n"}, context.Background(), time.Second); got != "the command produced no stack on stdout" {
		t.Fatalf("silent success = %q, want it named as no stack", got)
	}
	if got := stackErr(execResponse{ExitCode: 0, Stdout: "Thread 1 (idle)"}, context.Background(), time.Second); got != "" {
		t.Fatalf("a real stack = %q, want no error", got)
	}
}

// TestDumpStacksRejectionsHappenBeforeTheCluster pins the cheap half of the
// contract: a request the API server can answer on its own is answered on its
// own, so a caller who got the body wrong is told what was wrong instead of
// having a hundred ranks exec'd to find out.
func TestDumpStacksRejectionsHappenBeforeTheCluster(t *testing.T) {
	var lists int
	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/version":
			_, _ = w.Write([]byte(`{"major":"1","minor":"31","gitVersion":"v1.31.2"}`))
		case "/apis/train.scclabs.dev/v1alpha1/namespaces/team-a/trainjobs/job-big":
			_, _ = w.Write([]byte(`{"apiVersion":"train.scclabs.dev/v1alpha1","kind":"TrainJob","metadata":{"name":"job-big","namespace":"team-a"},"spec":{"workers":4},"status":{"phase":"Running"}}`))
		case "/apis/train.scclabs.dev/v1alpha1/namespaces/team-a/trainjobs/job-vast":
			_, _ = w.Write([]byte(`{"apiVersion":"train.scclabs.dev/v1alpha1","kind":"TrainJob","metadata":{"name":"job-vast","namespace":"team-a"},"spec":{"workers":100000},"status":{"phase":"Running"}}`))
		case "/api/v1/namespaces/team-a/pods":
			lists++
			_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"PodList","items":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer k8sSrv.Close()

	s := newStandaloneTestServer(t, k8sSrv.URL)
	sc, err := s.scope(t.Context(), &identity.Principal{User: "bob", KeyID: "other", Workspaces: []string{"team-a"}}, "gpu-bj-1", "team-a")
	if err != nil {
		t.Fatal(err)
	}
	kind, err := kinds.LookupKind("TrainJob")
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeStackExec{}

	for _, tc := range []struct {
		name string
		ns   string
		job  string
		body string
	}{
		{"no workspace", "", "job-big", `{}`},
		{"broken body", "team-a", "job-big", `{"ranks":`},
		{"negative timeout", "team-a", "job-big", `{"timeoutSeconds":-1}`},
		{"timeout past the ceiling", "team-a", "job-big", `{"timeoutSeconds":3600}`},
		{"rank past the worker count", "team-a", "job-big", `{"ranks":[4]}`},
		{"negative rank", "team-a", "job-big", `{"ranks":[-1]}`},
		{"more ranks than one call collects", "team-a", "job-vast", `{}`},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost,
			"/v1/workspaces/team-a/trainjobs/job-big:dumpStacks", strings.NewReader(tc.body))
		s.dumpStacks(rec, req, sc, &kind, tc.job, tc.ns, fake.factory())
		if !isJSONError(t, rec, http.StatusBadRequest, api.CodeBadRequest) {
			t.Fatalf("%s: dumpStacks = %d %s", tc.name, rec.Code, rec.Body.String())
		}
	}
	if lists != 0 {
		t.Fatalf("pod lists = %d, want none: a refused request must not read the cluster", lists)
	}
	if got := fake.called(); len(got) != 0 {
		t.Fatalf("execs = %v, want none for a refused request", got)
	}
}

// TestDumpStacksNarrowsRanksAndEchoesTheCommand is the caller-supplied half:
// naming ranks visits exactly those ranks once each, and naming a command runs
// it, so an image without py-spy has a way to answer anyway.
func TestDumpStacksNarrowsRanksAndEchoesTheCommand(t *testing.T) {
	k8sSrv := stackFixtureServer(t, 4, 4)
	defer k8sSrv.Close()

	s := newStandaloneTestServer(t, k8sSrv.URL)
	sc, err := s.scope(t.Context(), &identity.Principal{User: "bob", KeyID: "other", Workspaces: []string{"team-a"}}, "gpu-bj-1", "team-a")
	if err != nil {
		t.Fatal(err)
	}
	kind, err := kinds.LookupKind("TrainJob")
	if err != nil {
		t.Fatal(err)
	}

	var commands [][]string
	fake := &fakeStackExec{onCommand: func(command []string) { commands = append(commands, command) }}
	rec := httptest.NewRecorder()
	body := `{"ranks":[3,1,1],"command":["cat","/proc/1/stack"],"timeoutSeconds":3}`
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost,
		"/v1/workspaces/team-a/trainjobs/job-wide:dumpStacks", strings.NewReader(body))
	s.dumpStacks(rec, req, sc, &kind, "job-wide", "team-a", fake.factory())
	if rec.Code != http.StatusOK {
		t.Fatalf("dumpStacks = %d %s", rec.Code, rec.Body.String())
	}
	var out dumpStacksResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	// Sorted and de-duplicated: the same rank spelled twice is one rank.
	if len(out.Ranks) != 2 || out.Ranks[0].Rank != 1 || out.Ranks[1].Rank != 3 {
		t.Fatalf("ranks = %+v, want [1 3]", out.Ranks)
	}
	if len(out.Command) != 2 || out.Command[0] != "cat" {
		t.Fatalf("command = %v, want the caller's echoed back", out.Command)
	}
	for _, command := range commands {
		if len(command) != 2 || command[0] != "cat" {
			t.Fatalf("ran command %v, want the caller's command on every rank", command)
		}
	}
	// The per-rank share of the output budget follows the rank count, and every
	// rank gets the same share so two dumps are comparable.
	if got := stackOutputPerRank(4); got != maxExecOutput {
		t.Fatalf("per-rank output for 4 ranks = %d, want a small fan-out to keep the exec ceiling", got)
	}
	if got := stackOutputPerRank(maxStackRanks); got < stackOutputFloor || got*2*maxStackRanks > 2*stackOutputBudget {
		t.Fatalf("per-rank output at the rank ceiling = %d, want the budget divided and not exceeded", got)
	}
}

// TestStackBudgetLeavesRoomForEveryRankThroughTheLanes checks the total budget
// is derived from the work rather than picked: each rank's timeout times the
// number of laps it takes to get through them, and a cap so a huge call cannot
// hold a request open for as long as it likes.
func TestStackBudgetLeavesRoomForEveryRankThroughTheLanes(t *testing.T) {
	if got := stackBudget(16, 10*time.Second); got != 15*time.Second {
		t.Fatalf("one lap of 16 = %s, want one timeout plus the slack", got)
	}
	if got := stackBudget(32, 10*time.Second); got != 25*time.Second {
		t.Fatalf("two laps = %s, want two timeouts", got)
	}
	if got := stackBudget(1024, 300*time.Second); got != maxStackBudget {
		t.Fatalf("a huge call = %s, want the cap", got)
	}
}

// stackFixtureServer answers the two reads :dumpStacks makes, with a job of the
// given worker count and a pod for each of the given ranks.
func stackFixtureServer(t *testing.T, workers, running int) *httptest.Server {
	t.Helper()
	var pods []map[string]any
	for r := range running {
		pods = append(pods, workerPod(fmt.Sprintf("job-wide-%d", r), "job-wide", r))
	}
	items, err := json.Marshal(pods)
	if err != nil {
		t.Fatal(err)
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/version":
			_, _ = w.Write([]byte(`{"major":"1","minor":"31","gitVersion":"v1.31.2"}`))
		case strings.HasSuffix(r.URL.Path, "/trainjobs/job-wide"):
			_, _ = fmt.Fprintf(w, `{"apiVersion":"train.scclabs.dev/v1alpha1","kind":"TrainJob","metadata":{"name":"job-wide","namespace":"team-a"},"spec":{"workers":%d},"status":{"phase":"Running"}}`, workers)
		case r.URL.Path == "/api/v1/namespaces/team-a/pods":
			_, _ = fmt.Fprintf(w, `{"apiVersion":"v1","kind":"PodList","items":%s}`, items)
		default:
			http.NotFound(w, r)
		}
	}))
}

// workerPod is a trainpack-shaped worker: the two labels are the addressing
// contract, so a fixture missing one would not be a pod this action can find.
func workerPod(name, job string, rank int) map[string]any {
	return map[string]any{
		"metadata": map[string]any{
			"name":      name,
			"namespace": "team-a",
			"labels": map[string]any{
				"kubeport.scclabs.dev/job":           job,
				"kubeport.scclabs.dev/rank":          fmt.Sprint(rank),
				"kubeport.scclabs.dev/workload-kind": "train",
			},
		},
		"spec":   map[string]any{"containers": []map[string]any{{"name": "main"}}},
		"status": map[string]any{"phase": "Running"},
	}
}

// fakeStackExec stands in for the exec pipeline, which a unit test has no
// kubelet to reach. It answers from canned replies, and records what the
// fan-out actually did with it: how many ranks were in flight at once, and in
// what order they were called.
type fakeStackExec struct {
	mu        sync.Mutex
	replies   map[string]execResponse
	dwell     time.Duration
	onCommand func([]string)
	calls     []string
	live      int
	peak      int
}

func (f *fakeStackExec) factory() stackExecFactory {
	return func(int) stackExec { return f.run }
}

func (f *fakeStackExec) run(ctx context.Context, pod *corev1.Pod, _ string, command []string) execResponse {
	f.mu.Lock()
	f.calls = append(f.calls, pod.Name)
	f.live++
	if f.live > f.peak {
		f.peak = f.live
	}
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.live--
		f.mu.Unlock()
	}()
	if f.onCommand != nil {
		f.onCommand(command)
	}
	if f.dwell > 0 {
		select {
		case <-time.After(f.dwell):
		case <-ctx.Done():
			return execResponse{ExitCode: 1, Stderr: ctx.Err().Error()}
		}
	}
	if res, ok := f.replies[pod.Name]; ok {
		return res
	}
	return execResponse{ExitCode: 127, Stderr: "py-spy is not installed in this image"}
}

func (f *fakeStackExec) called() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeStackExec) peakLoad() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.peak
}
