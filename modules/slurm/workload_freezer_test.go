// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package slurm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	freezerMount = "38 1 0:35 / /sys/fs/cgroup/freezer rw,nosuid shared:7 - cgroup cgroup rw,freezer\n"
	freezerRoot  = "freezer/slurm"
	freezerUser  = freezerRoot + "/uid_1001"
	freezerJob   = freezerUser + "/job_17"
	freezerStep  = freezerJob + "/step_batch"
)

func freezerScheduler() *schedulerInput {
	s := idleScheduler()
	// Slurm 24.05 has no CgroupSlice setting.
	s.config = strings.Replace(standardConfig, "CgroupSlice             = system.slice\n", "", 1)
	return s
}

func newFreezerFixture(t *testing.T) *cgroupFixture {
	t.Helper()
	f := &cgroupFixture{root: filepath.Join(t.TempDir(), "node's cgroups"), hostname: workloadTarget, magic: "1021994"}
	f.write(t, "proc/self/mountinfo", freezerMount)
	f.write(t, "proc/self/ns/pid", "4026531836\n")
	f.write(t, "proc/self/ns/cgroup", "4026531835\n")
	f.write(t, "systemd/magic", "27e0eb\n")
	f.write(t, freezerRoot+"/magic", "27e0eb\n")
	f.write(t, freezerRoot+"/identity", "35:123\n")
	f.write(t, freezerRoot+"/freezer.state", "THAWED\n")
	f.write(t, freezerRoot+"/cgroup.procs", "")
	return f
}

func (f *cgroupFixture) addFreezerJob(t *testing.T) {
	t.Helper()
	f.write(t, freezerUser+"/cgroup.procs", "")
	f.write(t, freezerJob+"/cgroup.procs", "42\n")
	f.write(t, "proc/42/comm", "slurmstepd\n")
	f.write(t, freezerStep+"/cgroup.procs", "")
}

func TestInspectNodeWorkloadFreezer(t *testing.T) {
	f := newFreezerFixture(t)
	f.inspect(t, "CLEAR")
	f.addFreezerJob(t)
	// Empty step directories can survive teardown. The manager is outside the step.
	inspection := newInspection(t)
	inspection.scheduler, inspection.local = freezerScheduler().inspect(t, "CLEAR", true), f.scan(t)
	got := inspection.run(t)
	if got.Status != "CLEAR" || !got.Local.Empty || got.Local.Reason != "" || len(got.Local.Steps) != 1 || got.Local.Steps[0].Populated {
		t.Fatalf("idle with residual step: %+v, %+v", got.Scheduler, got.Local)
	}
	f.write(t, freezerJob+"/step_extern/cgroup.procs", "101\n")
	if local := f.inspect(t, "UNKNOWN"); local.Reason != "extern_only" {
		t.Fatalf("extern only: %+v", local)
	}
	f.write(t, freezerJob+"/step_4+2/cgroup.procs", "105\n106\n")
	f.write(t, freezerJob+"/step_4+2/task_0/cgroup.procs", "")
	f.write(t, freezerRoot+"/uid_1002/cgroup.procs", "invalid\n")
	got = summarizeWorkload(&SchedulerWorkload{Status: "UNKNOWN"}, f.scan(t))
	if got.Status != "BUSY" || got.Local.Reason != "populated_step" || len(got.Local.Steps) != 3 ||
		*got.Local.Steps[0] != (WorkloadStep{JobID: 17, Step: "4+2", Populated: true}) {
		t.Fatalf("lost surviving work: %+v", got.Local)
	}
}

func TestInspectNodeWorkloadFreezerTracking(t *testing.T) {
	local := newFreezerFixture(t).scan(t)
	for _, tc := range []struct{ from, to, want string }{
		{"autodetect", "cgroup/v1", "CLEAR"},
		{"system.slice", "(null)", "CLEAR"},
		{"autodetect", "cgroup/v2", "UNKNOWN"},
		{"autodetect", "autodetect\nCgroupPlugin = cgroup/v1", "UNKNOWN"},
		{"proctrack/cgroup", "proctrack/linuxproc", "UNKNOWN"},
		{"/sys/fs/cgroup", "/custom", "UNKNOWN"},
	} {
		s := idleScheduler()
		s.config = strings.Replace(standardConfig, tc.from, tc.to, 1)
		if got := summarizeWorkload(s.inspect(t, "CLEAR", true), local); got.Status != tc.want {
			t.Errorf("%s -> %s: %+v, %+v", tc.from, tc.to, got.Scheduler, got.Local)
		}
	}
	s := freezerScheduler()
	if got := summarizeWorkload(s.inspect(t, "CLEAR", true), localResult(t, emptyScopeOutput)); got.Status != "UNKNOWN" {
		t.Fatal("missing slice verified a v2 scan")
	}
	s.failCommand = "show config"
	if got := summarizeWorkload(s.inspect(t, "UNKNOWN", true), local); got.Local.Status != "UNKNOWN" || got.Local.Reason != "config_read_failed" {
		t.Fatalf("used partial config: %+v", got.Local)
	}
}

func TestInspectNodeWorkloadFreezerAmbiguity(t *testing.T) {
	for _, tc := range []struct{ name, path, data string }{
		{"hybrid", "proc/self/mountinfo", freezerMount + cgroupMount},
		{"two mounts", "proc/self/mountinfo", freezerMount + strings.Replace(freezerMount, "/freezer", "/alias", 1)},
		{"subtree mount", "proc/self/mountinfo", strings.Replace(freezerMount, " / ", " /slurm ", 1)},
		{"hidden steps", "proc/self/mountinfo", freezerMount + "39 38 0:36 / /sys/fs/cgroup/freezer/slurm rw - tmpfs tmpfs rw\n"},
		{"other controller", "proc/self/mountinfo", strings.Replace(freezerMount, "rw,freezer", "rw,cpu", 1)},
		{"PID namespace", "proc/self/ns/pid", "4026532900\n"},
		{"cgroup namespace", "proc/self/ns/cgroup", "4026532901\n"},
		{"wrong filesystem", freezerRoot + "/magic", "1021994\n"},
		{"competing tree", "freezer/slurm_node01/freezer.state", "THAWED\n"},
		{"unexpected user", freezerRoot + "/other/cgroup.procs", ""},
		{"unexpected job", freezerUser + "/job_x/cgroup.procs", ""},
		{"missing step", freezerUser + "/job_18/cgroup.procs", ""},
		{"untracked process", freezerUser + "/cgroup.procs", "123\n"},
		{"unexpected job process", "proc/42/comm", "other\n"},
		{"invalid PID", freezerStep + "/cgroup.procs", "0\n"},
		{"nested tasks", freezerStep + "/task_0/cgroup.procs", "123\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFreezerFixture(t)
			f.addFreezerJob(t)
			f.write(t, tc.path, tc.data)
			f.inspect(t, "UNKNOWN")
		})
	}
	for _, path := range []string{freezerRoot + "/freezer.state", freezerStep + "/cgroup.procs"} {
		f := newFreezerFixture(t)
		f.addFreezerJob(t)
		if err := os.Remove(filepath.Join(f.root, path)); err != nil {
			t.Fatal(err)
		}
		f.inspect(t, "UNKNOWN")
	}
}

func TestInspectNodeWorkloadFreezerChanged(t *testing.T) {
	f := newFreezerFixture(t)
	f.addFreezerJob(t)
	f.extra = `find() {
    command find "$@" || return 1
    if [[ $1 == */uid_1001 ]]; then echo 35:124 > freezer/slurm/identity; fi
}
export -f find
`
	f.inspect(t, "UNKNOWN")
	f.extra = `find() {
    if [[ $1 == */uid_1001 ]]; then return 1; fi
    command find "$@"
}
export -f find
`
	f.inspect(t, "UNKNOWN")
}
