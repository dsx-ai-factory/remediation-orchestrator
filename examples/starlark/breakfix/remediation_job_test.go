// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package breakfix

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
)

type heldWork struct {
	fixture   *remediationFixture
	directory string
	id        string
	released  bool
}

func (f *remediationFixture) startHeldWork(t *testing.T) *heldWork {
	t.Helper()
	h := &heldWork{fixture: f, directory: "/tmp/held-work-" + uuid.NewString()}
	f.worker(t, "mkdir", "-p", h.directory)
	f.worker(t, "mkfifo", h.directory+"/release")
	script := fmt.Sprintf("set -eu; touch %s/ready; read -r release < %s/release; touch %s/finished", h.directory, h.directory, h.directory)
	output := f.controller(t, "sbatch", "--parsable", "--nodes=1", "--ntasks=1", "--nodelist="+exampleHost, "--exclusive", "--no-requeue", "--time=00:05:00", "--chdir=/tmp", "--output="+h.directory+"/output", "--wrap", script)
	h.id = strings.Split(strings.TrimSpace(output), ";")[0]
	if _, err := strconv.ParseUint(h.id, 10, 64); err != nil {
		t.Fatalf("unexpected batch job ID %q", output)
	}
	t.Cleanup(func() { h.releaseAndWait(t) })
	eventually(t, "held batch job running", func() (bool, error) {
		_, err := f.slurm.ExecWorker(1, "timeout", "5s", "test", "-f", h.directory+"/ready")
		job := f.controller(t, "scontrol", "show", "job", h.id, "--oneliner")
		return err == nil && strings.Contains(job, "JobState=RUNNING") && slices.Contains(f.node(t).States, "ALLOCATED"), fmt.Errorf("job %s: %s; ready: %v", h.id, job, err)
	})
	f.syncSlurm(t)
	return h
}

func (h *heldWork) assertRunning(t *testing.T) {
	t.Helper()
	job := h.fixture.controller(t, "scontrol", "show", "job", h.id, "--oneliner")
	if !strings.Contains(job, "JobState=RUNNING") || !slices.Contains(h.fixture.node(t).States, "ALLOCATED") {
		t.Fatalf("held job stopped early: %s", job)
	}
	h.fixture.worker(t, "test", "!", "-e", h.directory+"/finished")
}

func (h *heldWork) releaseAndWait(t *testing.T) {
	t.Helper()
	if h.released {
		return
	}
	h.released = true
	h.fixture.worker(t, "sh", "-c", "printf 'release\\n' > "+h.directory+"/release")
	eventually(t, "normal held-job completion", func() (bool, error) {
		job := h.fixture.controller(t, "scontrol", "show", "job", h.id, "--oneliner")
		return strings.Contains(job, "JobState=COMPLETED") && strings.Contains(job, "ExitCode=0:0") && !slices.Contains(h.fixture.node(t).States, "ALLOCATED"), fmt.Errorf("job: %s", job)
	})
	h.fixture.worker(t, "test", "-f", h.directory+"/finished")
}

func (f *remediationFixture) worker(t *testing.T, args ...string) string {
	t.Helper()
	output, err := f.slurm.ExecWorker(1, append([]string{"timeout", "30s"}, args...)...)
	if err != nil {
		t.Fatalf("worker %v: %v\n%s", args, err, output)
	}
	return output
}

func (f *remediationFixture) assertPinnedJob(t *testing.T) {
	t.Helper()
	f.waitStates(t, "IDLE")
	output := f.controller(t, "srun", "--immediate=10", "--nodes=1", "--ntasks=1", "--nodelist="+exampleHost, "hostname")
	if strings.TrimSpace(output) != exampleHost {
		t.Fatalf("pinned job output = %q, want %s", output, exampleHost)
	}
	f.waitStates(t, "IDLE")
}
