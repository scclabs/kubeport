//go:build integration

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

package controller_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"

	trainv1alpha1 "github.com/scclabs/kubeport/apis/train/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/pkg/testenv"
)

// The condition types under test. The reconciler's own constants are
// unexported and this file is the external test package, so the names are
// pinned here: a rename there must fail these tests, not pass them silently.
const (
	workersCondition     = "WorkersReady"
	childCreateCondition = "ChildCreateFailed"
)

// suiteSpec is a BenchmarkSuite a user would write, minus the field a case
// wants to break. Only keys the author typed are present, as in the schema test.
func suiteSpec() map[string]any {
	return map[string]any{
		"workspace": trainWorkspace, "pattern": "all-reduce", "image": "busybox:1.36",
		"resourcePool": trainPool, "instanceType": trainInstanceType,
		"ladder": []any{2},
	}
}

// groupSpec is a TrainJobGroup a user would write: one member with a valid
// template, plus whatever the case adds to it.
func groupSpec() map[string]any {
	return map[string]any{
		"workspace": trainWorkspace,
		"jobs": []any{map[string]any{"name": "a", "trainJob": map[string]any{
			"workspace": trainWorkspace, "framework": "Torchrun", "image": "busybox:1.36",
			"resourcePool": trainPool, "instanceType": trainInstanceType,
			"workers": 1, "command": []any{"true"},
		}}},
	}
}

func repeatValues(n int) []any {
	out := make([]any, n)
	for i := range out {
		out[i] = fmt.Sprintf("v%d", i)
	}
	return out
}

// TestSubmitGuardrailsRejectAtCreate is B1 and B2b: an object outside the
// bounds is refused by the API server, so it never reaches a reconciler.
func TestSubmitGuardrailsRejectAtCreate(t *testing.T) {
	env, ctx, ns := startTrain(t)

	// A TrainJob workers count above the ceiling. The job template inside a
	// group is the same schema, so one case covers both kinds.
	bigJob := map[string]any{
		"workspace": trainWorkspace, "framework": "Torchrun", "image": "busybox:1.36",
		"resourcePool": trainPool, "instanceType": trainInstanceType,
		"workers": 4097, "command": []any{"true"},
	}
	bigGroup := groupSpec()
	bigGroup["jobs"].([]any)[0].(map[string]any)["trainJob"] = bigJob

	ladder := func(l ...any) map[string]any {
		s := suiteSpec()
		s["ladder"] = l
		return s
	}
	sweep := func(keys []any, values map[string]any) map[string]any {
		g := groupSpec()
		g["sweep"] = map[string]any{"envKeys": keys, "values": values}
		return g
	}
	manyKeys := make([]any, 9)
	manyValues := map[string]any{}
	for i := range manyKeys {
		k := fmt.Sprintf("K%d", i)
		manyKeys[i] = k
		manyValues[k] = []any{"x"}
	}
	fiveKeys := []any{"A", "B", "C", "D", "E"}

	rejected := []struct {
		name string
		want string // a substring the API server must name in its refusal
		obj  client.Object
	}{
		{"TrainJob workers above the ceiling", "spec.workers", unstructuredObject(ns, "big-job", "TrainJob", bigJob)},
		{"TrainJobGroup member workers above the ceiling", "workers", unstructuredObject(ns, "big-group", "TrainJobGroup", bigGroup)},
		{"BenchmarkSuite ladder with a zero step", "ladder", unstructuredObject(ns, "ladder-zero", "BenchmarkSuite", ladder(int64(0)))},
		{"BenchmarkSuite ladder with a negative step", "ladder", unstructuredObject(ns, "ladder-neg", "BenchmarkSuite", ladder(int64(-1)))},
		{"BenchmarkSuite ladder step above the ceiling", "ladder", unstructuredObject(ns, "ladder-big", "BenchmarkSuite", ladder(int64(4097)))},
		{"BenchmarkSuite ladder longer than 32", "ladder", unstructuredObject(ns, "ladder-long", "BenchmarkSuite", ladder(repeatInts(33)...))},
		{"sweep with nine envKeys", "envKeys", unstructuredObject(ns, "nine-keys", "TrainJobGroup", sweep(manyKeys, manyValues))},
		{"sweep key with 65 values", "at most 64 values", unstructuredObject(ns, "many-values", "TrainJobGroup", sweep(fiveKeys, map[string]any{
			"A": repeatValues(65), "B": []any{"x"}, "C": []any{"x"}, "D": []any{"x"}, "E": []any{"x"},
		}))},
		{"group with more than 256 jobs", "jobs", unstructuredObject(ns, "too-many-jobs", "TrainJobGroup", func() map[string]any {
			g := groupSpec()
			jobs := make([]any, 257)
			for i := range jobs {
				jobs[i] = g["jobs"].([]any)[0]
			}
			g["jobs"] = jobs
			return g
		}())},
	}
	for _, tc := range rejected {
		err := env.Client.Create(ctx, tc.obj)
		if err == nil {
			t.Errorf("%s: accepted by the API server, want rejected", tc.name)
			continue
		}
		if !apierrors.IsInvalid(err) {
			t.Errorf("%s: error = %v, want an Invalid (schema) rejection", tc.name, err)
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: refused, but not for the field under test: %v (want %q)", tc.name, err, tc.want)
		}
	}

	// The same shapes at their bounds must be accepted: the rejections above
	// are the bound, not the fixture. The ladder of 32 steps is the largest
	// suite the CRD allows.
	okSweep := sweep(fiveKeys, map[string]any{"A": repeatValues(64)})
	okLadder := ladder(repeatInts(32)...)
	for _, obj := range []client.Object{
		unstructuredObject(ns, "ok-job", "TrainJob", map[string]any{
			"workspace": trainWorkspace, "framework": "Torchrun", "image": "busybox:1.36",
			"resourcePool": trainPool, "instanceType": trainInstanceType,
			"workers": 4096, "command": []any{"true"},
		}),
		unstructuredObject(ns, "ok-ladder", "BenchmarkSuite", okLadder),
		unstructuredObject(ns, "ok-sweep", "TrainJobGroup", okSweep),
	} {
		if err := env.Client.Create(ctx, obj); err != nil {
			t.Errorf("%s at its bound: rejected: %v", obj.GetObjectKind().GroupVersionKind().Kind, err)
		}
	}
}

// repeatInts returns n step values of 2, as the typed-value slice the
// unstructured fixture carries.
func repeatInts(n int) []any {
	out := make([]any, n)
	for i := range out {
		out[i] = int64(2)
	}
	return out
}

// TestTrainJobGroupRefusesAGridBeforeExpandingIt is B2: five keys of 64 values
// pass the CRD, and their product is about a billion members. The group must
// be failed on its size and create nothing.
func TestTrainJobGroupRefusesAGridBeforeExpandingIt(t *testing.T) {
	env, ctx, ns := startTrain(t)

	values := map[string]any{}
	keys := []any{}
	for _, k := range []string{"A", "B", "C", "D", "E"} {
		keys = append(keys, k)
		values[k] = repeatValues(64)
	}
	g := groupSpec()
	g["sweep"] = map[string]any{"envKeys": keys, "values": values}
	group := unstructuredObject(ns, "huge-grid", "TrainJobGroup", g)
	if err := env.Client.Create(ctx, group); err != nil {
		t.Fatalf("create group: %v (the CRD must admit it; the controller refuses it)", err)
	}
	key := client.ObjectKeyFromObject(group)

	var live trainv1alpha1.TrainJobGroup
	testenv.WaitFor(ctx, t, 60*time.Second, func(ctx context.Context) (bool, error) {
		if err := env.Client.Get(ctx, key, &live); err != nil {
			return false, err
		}
		return live.Status.Phase == wellknown.PhaseFailed, nil
	})
	cond := meta.FindStatusCondition(live.Status.Conditions, workersCondition)
	if cond == nil || cond.Reason != "SweepTooLarge" {
		t.Fatalf("%s condition = %+v, want reason SweepTooLarge", workersCondition, cond)
	}

	var children trainv1alpha1.TrainJobList
	if err := env.Client.List(ctx, &children, client.InNamespace(ns),
		client.MatchingLabels{"kubeport.scclabs.dev/group": "huge-grid"}); err != nil {
		t.Fatalf("list children: %v", err)
	}
	if len(children.Items) != 0 {
		t.Fatalf("refused group still created %d member jobs", len(children.Items))
	}
}

// TestTrainJobGroupNamesARepeatedSweepKey is B3: a key listed twice is refused
// with the key named, not expanded into the wrong grid.
func TestTrainJobGroupNamesARepeatedSweepKey(t *testing.T) {
	env, ctx, ns := startTrain(t)

	g := groupSpec()
	g["sweep"] = map[string]any{
		"envKeys": []any{"LR", "BS", "LR"},
		"values":  map[string]any{"LR": []any{"1e-4"}, "BS": []any{"32"}},
	}
	group := unstructuredObject(ns, "dup-key", "TrainJobGroup", g)
	if err := env.Client.Create(ctx, group); err != nil {
		t.Fatalf("create group: %v", err)
	}
	key := client.ObjectKeyFromObject(group)

	var live trainv1alpha1.TrainJobGroup
	testenv.WaitFor(ctx, t, 60*time.Second, func(ctx context.Context) (bool, error) {
		if err := env.Client.Get(ctx, key, &live); err != nil {
			return false, err
		}
		return live.Status.Phase == wellknown.PhaseFailed, nil
	})
	cond := meta.FindStatusCondition(live.Status.Conditions, workersCondition)
	if cond == nil || cond.Reason != "InvalidSweep" || !strings.Contains(cond.Message, `"LR"`) {
		t.Fatalf("%s condition = %+v, want InvalidSweep naming LR", workersCondition, cond)
	}
}

// longName is a name the API server accepts for the object itself (it is a DNS
// subdomain, up to 253 characters) but that is too long for a label value
// (63). The parent's own name is copied into a label on each child, so the
// child create is refused while the parent is admitted: the real, natural way
// for a child to be refused with no webhook involved.
func longName() string {
	return strings.Repeat("s", 70)
}

// TestBenchmarkSuiteRecordsARefusedChild is B4 for a suite: the child's create
// is refused by the API server, and the suite says so in its status with the
// native error text, instead of sitting in a phase that looks like progress.
func TestBenchmarkSuiteRecordsARefusedChild(t *testing.T) {
	env, ctx, ns := startTrain(t)

	name := longName()
	suite := unstructuredObject(ns, name, "BenchmarkSuite", suiteSpec())
	if err := env.Client.Create(ctx, suite); err != nil {
		t.Fatalf("create suite: %v (the suite itself must be admitted)", err)
	}
	key := client.ObjectKeyFromObject(suite)

	var live trainv1alpha1.BenchmarkSuite
	testenv.WaitFor(ctx, t, 60*time.Second, func(ctx context.Context) (bool, error) {
		if err := env.Client.Get(ctx, key, &live); err != nil {
			return false, err
		}
		return meta.IsStatusConditionTrue(live.Status.Conditions, childCreateCondition), nil
	})
	cond := meta.FindStatusCondition(live.Status.Conditions, childCreateCondition)
	if cond == nil || cond.Reason != "CreateFailed" || !strings.Contains(cond.Message, "must be no more than 63 characters") {
		t.Fatalf("%s condition = %+v, want CreateFailed carrying the API server's length error", childCreateCondition, cond)
	}
}

// TestTrainJobGroupRecordsARefusedChild is B4 for a group: the same refusal on
// a member create, recorded on the group.
func TestTrainJobGroupRecordsARefusedChild(t *testing.T) {
	env, ctx, ns := startTrain(t)

	name := longName()
	group := unstructuredObject(ns, name, "TrainJobGroup", groupSpec())
	if err := env.Client.Create(ctx, group); err != nil {
		t.Fatalf("create group: %v (the group itself must be admitted)", err)
	}
	key := client.ObjectKeyFromObject(group)

	var live trainv1alpha1.TrainJobGroup
	testenv.WaitFor(ctx, t, 60*time.Second, func(ctx context.Context) (bool, error) {
		if err := env.Client.Get(ctx, key, &live); err != nil {
			return false, err
		}
		return meta.IsStatusConditionTrue(live.Status.Conditions, childCreateCondition), nil
	})
	cond := meta.FindStatusCondition(live.Status.Conditions, childCreateCondition)
	if cond == nil || cond.Reason != "CreateFailed" || !strings.Contains(cond.Message, "must be no more than 63 characters") {
		t.Fatalf("%s condition = %+v, want CreateFailed carrying the API server's length error", childCreateCondition, cond)
	}
}
