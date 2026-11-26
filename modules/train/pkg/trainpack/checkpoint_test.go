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

package trainpack

import (
	"testing"

	trainv1alpha1 "github.com/scclabs/kubeport/apis/train/v1alpha1"
)

// checkpointJob is a job on a shared volume with the given checkpoint path.
func checkpointJob(name, ckptPath string) *trainv1alpha1.TrainJob {
	job := testJob()
	job.Name = name
	job.Spec.Checkpoint = &trainv1alpha1.TrainCheckpoint{Volume: "ckpt", Path: ckptPath}
	return job
}

// C1: two jobs that leave path empty on the same volume get distinct
// directories, and each directory carries its own job name.
func TestCheckpointPathDefaultsToTheJobDirectory(t *testing.T) {
	a := CheckpointPath(checkpointJob("llama-a", ""))
	b := CheckpointPath(checkpointJob("llama-b", ""))
	if a != "/mnt/shared/checkpoints/llama-a" || b != "/mnt/shared/checkpoints/llama-b" {
		t.Fatalf("default paths = %q, %q", a, b)
	}
	if a == b {
		t.Fatal("two jobs on one volume must not share a checkpoint directory")
	}
	env := func(j *trainv1alpha1.TrainJob) string { return RendezvousEnv(j, 0)["KP_CHECKPOINT_PATH"] }
	if env(checkpointJob("llama-a", "")) == env(checkpointJob("llama-b", "")) {
		t.Fatal("KP_CHECKPOINT_PATH must differ between the two jobs")
	}
}

// C2: an explicit path is passed through byte for byte.
func TestCheckpointPathExplicitIsVerbatim(t *testing.T) {
	const want = "/mnt/shared/ckpt/a"
	job := checkpointJob("llama-a", want)
	if got := CheckpointPath(job); got != want {
		t.Fatalf("CheckpointPath = %q, want %q", got, want)
	}
	if got := RendezvousEnv(job, 0)["KP_CHECKPOINT_PATH"]; got != want {
		t.Fatalf("KP_CHECKPOINT_PATH = %q, want %q", got, want)
	}
}

// C2b: with path empty, the env var, the mount directory and the function
// that feeds status.latestCheckpoint all name the same directory.
func TestCheckpointDefaultPathIsOneDecisionAcrossConsumers(t *testing.T) {
	job := checkpointJob("llama-a", "")
	want := "/mnt/shared/checkpoints/llama-a"

	if got := RendezvousEnv(job, 0)["KP_CHECKPOINT_PATH"]; got != want {
		t.Fatalf("KP_CHECKPOINT_PATH = %q, want %q", got, want)
	}
	if got := CheckpointPath(job); got != want {
		t.Fatalf("CheckpointPath (status.latestCheckpoint source) = %q, want %q", got, want)
	}

	pod := WorkerWithVolumes(job, nil, testFlavor(), 0, nil)
	var mount string
	for _, m := range pod.Spec.Containers[0].VolumeMounts {
		if m.Name == "checkpoint" {
			mount = m.MountPath
		}
	}
	// The mount is the parent of the checkpoint directory, so the job's own
	// directory is reachable from inside the pod.
	if mount != "/mnt/shared/checkpoints" {
		t.Fatalf("checkpoint mount = %q, want /mnt/shared/checkpoints", mount)
	}
}

// C5: a retry is the same job object with a higher attempt; the directory
// must not move with it, or resume would look in the wrong place.
func TestCheckpointPathIsStableAcrossAttempts(t *testing.T) {
	job := checkpointJob("llama-a", "")
	first := RendezvousEnv(job, 0)["KP_CHECKPOINT_PATH"]
	job.Status.Attempt = 2
	if got := RendezvousEnv(job, 0)["KP_CHECKPOINT_PATH"]; got != first {
		t.Fatalf("attempt 2 path = %q, attempt 1 path = %q", got, first)
	}
}

// No checkpoint configured: nothing to report, nothing to mount.
func TestCheckpointPathIsEmptyWithoutSpec(t *testing.T) {
	job := testJob()
	job.Spec.Checkpoint = nil
	if got := CheckpointPath(job); got != "" {
		t.Fatalf("CheckpointPath = %q, want empty", got)
	}
	if _, ok := RendezvousEnv(job, 0)["KP_CHECKPOINT_PATH"]; ok {
		t.Fatal("KP_CHECKPOINT_PATH must not be set without spec.checkpoint")
	}
}
