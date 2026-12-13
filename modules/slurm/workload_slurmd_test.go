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
	nestedScope = "workers.slice/instance.scope/" + stepScope
	daemonGroup = "0::/tenant/" + nestedScope + "/slurmd\n"
	cgroupMount = "17 1 0:25 /tenant /sys/fs/cgroup rw - cgroup2 cgroup rw\n"
)

func slurmdScheduler() *schedulerInput {
	s := idleScheduler()
	s.config = strings.Replace(standardConfig, "system.slice", "(null)\nIgnoreSystemd = yes\nIgnoreSystemdOnFailure = yes", 1)
	return s
}

func daemonStat(start string) string {
	return "42 (slurmd) S " + strings.Repeat("0 ", 18) + start + " 0\n"
}

func newSlurmdFixture(t *testing.T) *cgroupFixture {
	t.Helper()
	f := newScopeFixture(t, nestedScope, "")
	f.write(t, "proc/pids", "42\n")
	f.write(t, "proc/42/comm", "slurmd\n")
	f.write(t, "proc/42/status", "State:\tS (sleeping)\nUid:\t0\t0\t0\t0\n")
	f.write(t, "proc/42/stat", daemonStat("970"))
	f.write(t, "proc/42/cgroup", daemonGroup)
	f.write(t, "proc/self/mountinfo", cgroupMount)
	f.write(t, nestedScope+"/slurmd/cgroup.procs", "42\n")
	f.write(t, nestedScope+"/identity", "25:123\n")
	return f
}

func TestInspectNodeWorkloadSlurmdScope(t *testing.T) {
	f := newSlurmdFixture(t)
	f.write(t, nestedScope+"/job_17/step_2/user/cgroup.events", "populated 0\n")
	inspection := newInspection(t)
	inspection.scheduler, inspection.local = slurmdScheduler().inspect(t, "CLEAR", true), f.scan(t)
	if got := inspection.run(t); got.Status != "CLEAR" || !got.Local.Empty || got.Local.Reason != "" || len(got.Local.Steps) != 1 {
		t.Fatalf("nested scope: scheduler = %+v, local = %+v", got.Scheduler, got.Local)
	}

	// The controller and compute node must agree on which scope proves absence.
	for _, config := range []string{
		standardConfig,
		strings.Replace(slurmdScheduler().config, "(null)", "custom.slice", 1),
		strings.Replace(slurmdScheduler().config, "IgnoreSystemd = yes", "IgnoreSystemd = no", 1),
	} {
		s := idleScheduler()
		s.config = config
		if got := summarizeWorkload(s.inspect(t, "CLEAR", true), inspection.local); got.Status != "UNKNOWN" || got.Local.Reason != "scope_unverified" {
			t.Errorf("accepted mismatched config %q: %+v", config, got.Local)
		}
	}
	s := slurmdScheduler()
	s.config = strings.NewReplacer("(null)", "system.slice", "OnFailure = yes", "OnFailure = no").Replace(s.config)
	if got := summarizeWorkload(s.inspect(t, "CLEAR", true), inspection.local); got.Status != "CLEAR" {
		t.Errorf("explicit system.slice: %+v", got.Local)
	}

	// A local observation must still find work when the controller read failed.
	f.write(t, "proc/self/mountinfo", strings.Replace(cgroupMount, "/tenant", "/", 1))
	f.write(t, "proc/42/cgroup", strings.Replace(daemonGroup, "/tenant", "", 1))
	f.write(t, nestedScope+"/job_17/step_2/user/cgroup.events", "populated 1\n")
	got := summarizeWorkload(&SchedulerWorkload{Status: "UNKNOWN"}, f.scan(t))
	if got.Status != "BUSY" || len(got.Local.Steps) != 1 || got.Local.Steps[0].JobID != 17 {
		t.Fatalf("lost nested step: %+v", got.Local)
	}
}

func TestInspectNodeWorkloadSlurmdAmbiguity(t *testing.T) {
	scheduler := slurmdScheduler().inspect(t, "CLEAR", true)
	for _, tc := range []struct{ name, file, contents string }{
		{"two daemons", "proc/pids", "42\n43\n"},
		{"wrong process", "proc/42/comm", "other\n"},
		{"wrong owner", "proc/42/status", "State:\tS\nUid:\t1000\t1000\t1000\t1000\n"},
		{"exited", "proc/42/status", "State:\tZ\nUid:\t0\t0\t0\t0\n"},
		{"hybrid", "proc/42/cgroup", daemonGroup + "1:cpu:/\n"},
		{"wrong mount root", "proc/self/mountinfo", strings.Replace(cgroupMount, "/tenant", "/ten", 1)},
		{"two mounts", "proc/self/mountinfo", cgroupMount + cgroupMount},
		{"missing membership", nestedScope + "/slurmd/cgroup.procs", "142\n"},
		{"sibling scope", "workers.slice/instance.scope/system.slice/other_slurmstepd.scope/cgroup.events", ""},
		{"root scope", stepScope + "/cgroup.events", ""},
		{"literal null", "workers.slice/instance.scope/(null)/cgroup.events", ""},
		{"root literal null", "(null)/cgroup.events", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSlurmdFixture(t)
			f.unit = activeStepUnit // A stale unit cannot verify the daemon's scope.
			f.write(t, tc.file, tc.contents)
			got := summarizeWorkload(scheduler, f.scan(t))
			if got.Status != "UNKNOWN" || got.Local.Reason != "scope_unverified" {
				t.Fatalf("ambiguous scope: %+v", got.Local)
			}
		})
	}
	t.Run("symlinked ancestor", func(t *testing.T) {
		f := newSlurmdFixture(t)
		if err := os.Symlink("workers.slice", filepath.Join(f.root, "alias")); err != nil {
			t.Fatal(err)
		}
		f.write(t, "proc/42/cgroup", strings.Replace(daemonGroup, "workers.slice", "alias", 1))
		if got := summarizeWorkload(scheduler, f.scan(t)); got.Status != "UNKNOWN" || got.Local.Reason != "scope_unverified" {
			t.Fatalf("followed symlink: %+v", got.Local)
		}
	})
}

func TestInspectNodeWorkloadSlurmdChangeDuringScan(t *testing.T) {
	scheduler := slurmdScheduler().inspect(t, "CLEAR", true)
	for _, tc := range []struct{ name, file, replacement, populated, want string }{
		{"reused pid", "proc/42/stat", daemonStat("971"), "0", "UNKNOWN"},
		{"replaced scope", nestedScope + "/identity", "25:124\n", "0", "UNKNOWN"},
		{"moved daemon", nestedScope + "/slurmd/cgroup.procs", "", "0", "UNKNOWN"},
		{"live step during restart", "proc/42/stat", daemonStat("971"), "1", "BUSY"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSlurmdFixture(t)
			f.write(t, "replacement", tc.replacement)
			f.extra = `find() {
    command find "$@" || return 1
    if [[ $1 == */slurmstepd.scope ]]; then cp replacement ` + tc.file + `; fi
}
export -f find
`
			f.write(t, nestedScope+"/job_17/step_batch/user/cgroup.events", "populated "+tc.populated+"\n")
			got := summarizeWorkload(scheduler, f.scan(t))
			if got.Status != tc.want || got.Local.Empty || len(got.Local.Steps) != 1 {
				t.Fatalf("changed during scan: %+v", got.Local)
			}
		})
	}
}
