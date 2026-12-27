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

func daemonStat(start string) string {
	return "42 (slurmd) S " + strings.Repeat("0 ", 18) + start + " 0\n"
}

func newSlurmdFixture(t *testing.T) *cgroupFixture {
	t.Helper()
	f := newScopeFixture(t, nestedScope, "")
	f.addSlurmd(t, nestedScope+"/slurmd")
	f.write(t, nestedScope+"/identity", "25:123\n")
	return f
}

func (f *cgroupFixture) addSlurmd(t *testing.T, group string) {
	t.Helper()
	f.write(t, "proc/pids", "42\n")
	f.write(t, "proc/42/comm", "slurmd\n")
	f.write(t, "proc/42/status", "State:\tS (sleeping)\nUid:\t0\t0\t0\t0\n")
	f.write(t, "proc/42/stat", daemonStat("970"))
	f.write(t, "proc/42/cgroup", "0::/tenant/"+group+"\n")
	f.write(t, "proc/self/mountinfo", cgroupMount)
	f.write(t, group+"/cgroup.procs", "42\n")
}

func TestLocalWorkloadCompetingScopes(t *testing.T) {
	f := newSlurmdFixture(t)
	// An old unit can still look active after the daemon has moved.
	f.unit = activeStepUnit
	f.write(t, stepScope+"/cgroup.events", "populated 1\n")
	f.write(t, stepScope+"/identity", "25:124\n")
	f.write(t, "nested.calls", "")
	f.extra = `find() {
    if [[ $1 == */instance.scope/system.slice/slurmstepd.scope ]]; then printf x >>nested.calls; fi
    command find "$@"
}
export -f find
`
	checkConflict := func() {
		t.Helper()
		got := f.scan(t)
		if got.Status != "UNKNOWN" || got.Reason != "scope_unverified" || len(got.Steps) != 0 {
			t.Errorf("conflicting trees: %+v", got)
		}
	}
	checkConflict()
	f.write(t, nestedScope+"/job_17/step_2/user/cgroup.events", "populated 1\n")
	checkConflict()
	f.write(t, stepScope+"/job_23/step_batch/user/cgroup.events", "populated 1\n")
	if got := f.inspect(t, "BUSY"); len(got.Steps) != 1 || got.Steps[0].JobID != 23 {
		t.Fatalf("lost standard step or merged trees: %+v", got)
	}
	if calls, err := os.ReadFile(filepath.Join(f.root, "nested.calls")); err != nil || len(calls) != 0 {
		t.Fatalf("unexpected nested listing: %q, %v", calls, err)
	}

	if err := os.Rename(filepath.Join(f.root, stepScope), filepath.Join(f.root, "old")); err != nil {
		t.Fatal(err)
	}
	if got := f.inspect(t, "BUSY"); len(got.Steps) != 1 || got.Steps[0].JobID != 17 {
		t.Fatalf("missing nested step: %+v", got)
	}
}

func TestLocalWorkloadDaemonVisibility(t *testing.T) {
	for _, group := range []string{stepScope + "/slurmd", "system.slice/slurmd.service", "system.slice/slurmd.service/slurmd"} {
		t.Run(group, func(t *testing.T) {
			f := newCgroupFixture(t)
			f.addSlurmd(t, group)
			f.inspect(t, "EMPTY")
		})
	}
	const usePidof = `command() {
    if [[ "$*" == "-v pgrep" ]]; then return 1; fi
    builtin command "$@"
}
export -f command
`
	for _, tc := range []struct{ name, extra, want string }{
		{"no visible pid", "", "EMPTY"},
		{"pidof no match", usePidof + "pidof() { return 1; }; export -f pidof\n", "EMPTY"},
		{"pidof failed", usePidof + "pidof() { return 127; }; export -f pidof\n", "UNKNOWN"},
		{"lookup failed", "pgrep() { return 3; }; export -f pgrep\n", "UNKNOWN"},
		{"no match with output", "pgrep() { echo 42; return 1; }; export -f pgrep\n", "UNKNOWN"},
		{"missing metadata", "pgrep() { echo 42; }; export -f pgrep\n", "UNKNOWN"},
		{"multiple", "pgrep() { printf '42\\n43\\n'; }; export -f pgrep\n", "UNKNOWN"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCgroupFixture(t)
			f.extra = tc.extra
			if got := f.inspect(t, tc.want); tc.want == "UNKNOWN" && got.Reason != "scope_unverified" {
				t.Fatalf("failed daemon check: %+v", got)
			}
		})
	}
	t.Run("malformed visible group", func(t *testing.T) {
		f := newCgroupFixture(t)
		f.addSlurmd(t, "system.slice/slurmd.service")
		f.write(t, "proc/42/cgroup", "invalid\n")
		f.inspect(t, "UNKNOWN")
	})
	t.Run("nested without visible daemon", func(t *testing.T) {
		newScopeFixture(t, nestedScope, activeStepUnit).inspect(t, "UNKNOWN")
	})
	t.Run("nested with mount at root", func(t *testing.T) {
		f := newSlurmdFixture(t)
		f.write(t, "proc/self/mountinfo", strings.Replace(cgroupMount, "/tenant", "/", 1))
		f.write(t, "proc/42/cgroup", strings.Replace(daemonGroup, "/tenant", "", 1))
		f.inspect(t, "EMPTY")
	})
}

func TestLocalWorkloadSlurmdMountSource(t *testing.T) {
	f := newSlurmdFixture(t)
	f.write(t, "proc/self/mountinfo", strings.Replace(cgroupMount, "cgroup2 cgroup", "cgroup2 ", 1))
	f.write(t, nestedScope+"/job_17/step_batch/user/cgroup.events", "populated 1\n")
	f.inspect(t, "BUSY")
}

func TestLocalWorkloadSlurmdPathPlus(t *testing.T) {
	f := newSlurmdFixture(t)
	f.write(t, "proc/self/mountinfo", strings.Replace(cgroupMount, "/tenant", "/tenant+1", 1))
	f.write(t, "proc/42/cgroup", strings.Replace(daemonGroup, "/tenant", "/tenant+1", 1))
	f.write(t, nestedScope+"/job_17/step_batch/user/cgroup.events", "populated 1\n")
	got := f.inspect(t, "BUSY")
	if len(got.Steps) != 1 || *got.Steps[0] != (WorkloadStep{JobID: 17, Step: "batch", Populated: true}) {
		t.Fatalf("missing populated step: %+v", got)
	}
}

func TestLocalWorkloadSlurmdAmbiguity(t *testing.T) {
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
		{"literal null", "workers.slice/instance.scope/(null)/cgroup.events", ""},
		{"root literal null", "(null)/cgroup.events", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSlurmdFixture(t)
			f.unit = activeStepUnit // A stale unit cannot verify the daemon's scope.
			f.write(t, tc.file, tc.contents)
			if got := f.inspect(t, "UNKNOWN"); got.Reason != "scope_unverified" {
				t.Fatalf("ambiguous scope: %+v", got)
			}
		})
	}
	t.Run("symlinked ancestor", func(t *testing.T) {
		f := newSlurmdFixture(t)
		if err := os.Symlink("workers.slice", filepath.Join(f.root, "alias")); err != nil {
			t.Fatal(err)
		}
		f.write(t, "proc/42/cgroup", strings.Replace(daemonGroup, "workers.slice", "alias", 1))
		if got := f.inspect(t, "UNKNOWN"); got.Reason != "scope_unverified" {
			t.Fatalf("followed symlink: %+v", got)
		}
	})
}

func TestLocalWorkloadNestedLiteralNull(t *testing.T) {
	const events = nestedScope + "/job_17/step_batch/user/cgroup.events"
	const nestedNull = "workers.slice/instance.scope/(null)"
	for _, path := range []string{"(null)", nestedNull} {
		t.Run(path, func(t *testing.T) {
			f := newSlurmdFixture(t)
			f.write(t, path+"/slurmstepd.scope/job_72/step_0/user/cgroup.events", "populated 1\n")
			f.write(t, events, "populated 1\n")
			got := f.inspect(t, "BUSY")
			if got.Reason != "populated_step" || len(got.Steps) != 1 || *got.Steps[0] != (WorkloadStep{JobID: 17, Step: "batch", Populated: true}) {
				t.Fatalf("expected only the daemon's step: %+v", got)
			}
		})
	}
	for _, tc := range []struct{ name, from, to string }{
		{"appears", "other", "(null)"},
		{"disappears", nestedNull, "other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSlurmdFixture(t)
			f.write(t, events, "populated 0\n")
			if err := os.Symlink("missing", filepath.Join(f.root, tc.from)); err != nil {
				t.Fatal(err)
			}
			f.extra = `find() {
    command find "$@" || return 1
    if [[ $1 == */slurmstepd.scope ]]; then mv '` + tc.from + `' '` + tc.to + `'; fi
}
export -f find
`
			if got := f.inspect(t, "UNKNOWN"); got.Reason != "scope_unverified" || len(got.Steps) != 1 {
				t.Fatalf("lost conflict or step during scan: %+v", got)
			}
		})
	}
}

func TestLocalWorkloadSlurmdChangeDuringScan(t *testing.T) {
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
			if got := f.inspect(t, tc.want); len(got.Steps) != 1 {
				t.Fatalf("changed during scan: %+v", got)
			}
		})
	}
}
