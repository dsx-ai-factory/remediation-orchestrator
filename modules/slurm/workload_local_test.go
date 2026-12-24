// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package slurm

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func localResult(t *testing.T, output string) *LocalWorkload {
	t.Helper()
	return inspectLocal(t.Context(), workloadTarget, func(_ context.Context, cmd string, read func(io.Reader) error) error {
		if strings.Contains(cmd, "systemctl") {
			return read(strings.NewReader(scopeCheckOutput))
		}
		return read(strings.NewReader(output))
	})
}

func TestLocalWorkloadStatus(t *testing.T) {
	for _, tc := range []struct{ output, status, reason string }{
		{"v1\ndone\n", "EMPTY", ""},
		{"v2\n1 batch 0\n" + systemdDone, "EMPTY", ""},
		{"v2\ndone\n", "UNKNOWN", "scope_unverified"},
		{"v2\n1 4+2 0\nslurmd_verified\n", "EMPTY", ""},
		{"v2\n1 extern 1\n" + systemdDone, "UNKNOWN", "extern_only"},
		{"v2\n1 extern+2 1\n1 batch 0\n" + systemdDone, "UNKNOWN", "extern_only"},
		{"v2\n1 extern 1\n1 interactive 1\n" + systemdDone, "BUSY", "populated_step"},
		{"v1\n1 batch 1\nincomplete\n", "BUSY", "populated_step"},
		{"v2\n1 0 1\nscope_unverified\n", "BUSY", "populated_step"},
		{"hostname_mismatch\n", "UNKNOWN", "hostname_mismatch"},
		{"unsupported_cgroup\n", "UNKNOWN", "unsupported_cgroup"},
		{"scope_unverified\n", "UNKNOWN", "scope_unverified"},
		{"", "UNKNOWN", "local_read_failed"},
		{"v2\n", "UNKNOWN", "incomplete_scan"},
		{"v2\n17 0 0\n", "UNKNOWN", "incomplete_scan"},
		{"v2\nbad\n" + systemdDone, "UNKNOWN", "incomplete_scan"},
		{"v2\n17 2 0\n" + systemdDone + "trailing\n", "UNKNOWN", "incomplete_scan"},
		{"v1\n" + systemdDone, "UNKNOWN", "incomplete_scan"},
		{"v1\nslurmd_verified\n", "UNKNOWN", "incomplete_scan"},
	} {
		got := localResult(t, tc.output)
		if got.Status != tc.status || got.Reason != tc.reason {
			t.Errorf("%q: got %s/%s, want %s/%s", tc.output, got.Status, got.Reason, tc.status, tc.reason)
		}
	}
}

func TestLocalWorkloadIncompleteExternScan(t *testing.T) {
	for _, tc := range []struct {
		suffix string
		err    error
		reason string
	}{
		{"incomplete\n" + systemdDone, nil, "incomplete_scan"},
		{"", nil, "incomplete_scan"},
		{systemdDone, io.ErrUnexpectedEOF, "incomplete_scan"},
		{"", context.DeadlineExceeded, "timeout"},
	} {
		got := inspectLocal(t.Context(), workloadTarget, func(_ context.Context, _ string, read func(io.Reader) error) error {
			if err := read(strings.NewReader("v2\n41 extern 1\n" + tc.suffix)); err != nil {
				return err
			}
			return tc.err
		})
		if got.Status != "UNKNOWN" || got.Reason != tc.reason ||
			len(got.Steps) != 1 || got.Steps[0].Step != "extern" || !got.Steps[0].Populated {
			t.Errorf("suffix=%q err=%v: %+v", tc.suffix, tc.err, got)
		}
	}
}

// Exercise the remote script with a synthetic cgroup tree and systemd unit.
type cgroupFixture struct {
	root, hostname, magic, unit, extra string
}

const (
	stepScope        = "system.slice/slurmstepd.scope"
	activeStepUnit   = "Slice=system.slice\nControlGroup=/" + stepScope + "\nActiveState=active\n"
	scopeCheckOutput = activeStepUnit + "ScopeID=25:123\n"
	systemdDone      = "done 25:123\n"
	emptyScopeOutput = "v2\n" + systemdDone
)

func newCgroupFixture(t *testing.T) *cgroupFixture {
	t.Helper()
	f := newScopeFixture(t, stepScope, activeStepUnit)
	f.write(t, stepScope+"/identity", "25:123\n")
	return f
}

func newScopeFixture(t *testing.T, scope, unit string) *cgroupFixture {
	t.Helper()
	// A space and an apostrophe catch paths spliced into either shell command.
	root := filepath.Join(t.TempDir(), "node's cgroups")
	f := &cgroupFixture{root: root, hostname: workloadTarget, magic: "63677270", unit: unit}
	f.write(t, scope+"/system/cgroup.events", "populated 1\n")
	f.write(t, scope+"/cgroup.events", "populated 1\n")
	return f
}

func (f *cgroupFixture) write(t *testing.T, path, contents string) {
	t.Helper()
	path = filepath.Join(f.root, path)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f *cgroupFixture) scan(t *testing.T) *LocalWorkload {
	t.Helper()
	calls := 0
	result := inspectLocal(t.Context(), workloadTarget, func(ctx context.Context, command string, read func(io.Reader) error) error {
		calls++
		if ctx != t.Context() {
			t.Fatal("local command changed the probe context")
		}
		if strings.Contains(command, "sudo") || strings.Contains(command, "squeue") || strings.Contains(command, "scontrol") ||
			!strings.Contains(command, "/sys/fs/cgroup") {
			t.Fatalf("unexpected probe: %s", command)
		}
		const shell = `
hostname() { echo "$FAKE_HOST"; }
pgrep() {
    [[ "$*" == "-x slurmd" ]] || return 2
    [[ -f proc/pids ]] || return 1
    cat proc/pids
}
stat() {
    case "$1 $2" in
        "-f -c")
            case "$4" in
                */freezer/slurm|*/systemd) cat "$4/magic" ;;
                *) echo "$FAKE_MAGIC" ;;
            esac ;;
        "-Lc %i") shift 2; cat "$@" ;;
        "-c %d:%i") cat "$3/identity" ;;
        "-c ScopeID=%d:%i") printf 'ScopeID='; cat "$3/identity" ;;
        *) return 1 ;;
    esac
}
systemctl() {
    printf x >>systemctl.calls
    [[ "$*" == "--no-pager show slurmstepd.scope -p ActiveState -p Slice -p ControlGroup" ]] || return 1
    printf '%s' "$FAKE_UNIT"
    return "${FAKE_UNIT_STATUS:-0}"
}
export -f hostname pgrep stat systemctl
`
		fixture := strings.NewReplacer(
			"root=/sys/fs/cgroup", "root=$(pwd -P)",
			"/proc/", "./proc/",
		).Replace(command)
		cmd := exec.CommandContext(ctx, "/bin/bash", "-c", shell+f.extra+fixture)
		cmd.Dir = f.root
		cmd.Env = append(os.Environ(), "FAKE_HOST="+f.hostname, "FAKE_MAGIC="+f.magic, "FAKE_UNIT="+f.unit)
		out, err := cmd.Output()
		if parseErr := read(bytes.NewReader(out)); parseErr != nil {
			return parseErr
		}
		return err
	})
	if calls > 2 {
		t.Fatalf("local probe ran %d commands", calls)
	}
	return result
}

func (f *cgroupFixture) inspect(t *testing.T, want string) *LocalWorkload {
	t.Helper()
	got := f.scan(t)
	if got.Status != want || (got.Reason == "") != (want == "EMPTY") {
		t.Fatalf("got %+v, want %s", got, want)
	}
	return got
}

func TestLocalWorkloadStepEvidence(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*testing.T) *cgroupFixture
		scope string
	}{
		{"freezer", newFreezerFixture, freezerRoot},
		{"systemd", newCgroupFixture, stepScope},
		{"nested", newSlurmdFixture, nestedScope},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := tc.setup(t)
			if tc.scope == freezerRoot {
				f.addFreezerJob(t)
			} else {
				f.write(t, tc.scope+"/job_17/step_batch/slurm/cgroup.events", "populated 1\n")
				f.write(t, tc.scope+"/job_17/step_batch/user/cgroup.events", "populated 0\n")
			}
			// Only the manager or persistent helper remains.
			if got := f.inspect(t, "EMPTY"); len(got.Steps) != 1 || got.Steps[0].Populated {
				t.Fatalf("counted a helper as a task: %+v", got)
			}
			if tc.scope == freezerRoot {
				f.write(t, freezerStep+"/cgroup.procs", "105\n")
			} else {
				f.write(t, tc.scope+"/job_17/step_batch/user/cgroup.events", "populated 1\n")
			}
			if got := f.inspect(t, "BUSY"); len(got.Steps) != 1 || *got.Steps[0] != (WorkloadStep{JobID: 17, Step: "batch", Populated: true}) {
				t.Fatalf("missing populated step: %+v", got)
			}
		})
	}
}

func TestLocalWorkloadLayout(t *testing.T) {
	f := newCgroupFixture(t)
	const events = stepScope + "/job_17/step_4+2/user/cgroup.events"
	f.write(t, events, "populated 0\nfrozen 0\n")
	f.inspect(t, "EMPTY")
	for _, bad := range []string{"", "frozen 1\n", "populated 0\npopulated 1\n", "populated 2\n", "populated 0 extra\n"} {
		f.write(t, events, bad)
		f.inspect(t, "UNKNOWN")
	}
	f.write(t, events, "populated 1\nfrozen 0\n")
	got := f.inspect(t, "BUSY")
	if len(got.Steps) != 1 || got.Steps[0].Step != "4+2" || got.Steps[0].JobID != 17 || !got.Steps[0].Populated {
		t.Fatalf("lost populated step: %+v", got)
	}
	f.write(t, stepScope+"/job_18/step_0/user/cgroup.events", "")
	f.inspect(t, "BUSY")
	f.magic = "27e0eb"
	if got := f.inspect(t, "UNKNOWN"); got.Reason != "unsupported_cgroup" {
		t.Fatalf("unsupported filesystem: %+v", got)
	}
	f.magic, f.extra = "63677270", "find() { return 1; }; export -f find\n"
	f.inspect(t, "UNKNOWN")
}

func TestLocalWorkloadStandardScope(t *testing.T) {
	f := newCgroupFixture(t)
	f.inspect(t, "EMPTY")
	f.write(t, stepScope+"/job_17/step_batch/slurm/cgroup.events", "populated 1\n")
	f.inspect(t, "UNKNOWN")
	f.write(t, stepScope+"/job_17/step_batch/user/cgroup.events", "populated 0\n")
	f.inspect(t, "EMPTY")
	f.write(t, "system.slice/node01_slurmstepd.scope/job_12/step_0/user/cgroup.events", "populated 1\n")
	f.inspect(t, "UNKNOWN")
	if err := os.Rename(filepath.Join(f.root, stepScope), filepath.Join(f.root, "old")); err != nil {
		t.Fatal(err)
	}
	f.inspect(t, "UNKNOWN")
	if err := os.Rename(filepath.Join(f.root, "system.slice/node01_slurmstepd.scope"), filepath.Join(f.root, "prefixed")); err != nil {
		t.Fatal(err)
	}
	f.inspect(t, "UNKNOWN")
	for _, partial := range []string{
		"job_1/cgroup.events", "job_1/step_0/cgroup.events", "job_1/step_batch/user/cgroup.procs",
		"job_1/step_TDB/user/cgroup.events", "job_x/step_0/user/cgroup.events", "unexpected/cgroup.events",
	} {
		tree := newCgroupFixture(t)
		tree.write(t, stepScope+"/"+partial, "populated 0\n")
		tree.inspect(t, "UNKNOWN")
	}
}

func TestLocalWorkloadDaemonDirectory(t *testing.T) {
	t.Run("manual startup", func(t *testing.T) {
		f := newCgroupFixture(t)
		f.write(t, stepScope+"/slurmd/cgroup.events", "populated 1\n")
		if got := f.inspect(t, "EMPTY"); len(got.Steps) != 0 {
			t.Fatalf("daemon counted as a job: %+v", got)
		}
		f.unit = ""
		if got := f.inspect(t, "UNKNOWN"); got.Reason != "scope_unverified" {
			t.Fatalf("daemon without an active unit: %+v", got)
		}
		f.write(t, stepScope+"/job_17/step_batch/user/cgroup.events", "populated 1\n")
		if busy := f.inspect(t, "BUSY"); len(busy.Steps) != 1 || busy.Steps[0].JobID != 17 {
			t.Fatalf("lost the job beside the daemon: %+v", busy)
		}
	})
	t.Run("similar name", func(t *testing.T) {
		f := newCgroupFixture(t)
		f.write(t, stepScope+"/slurmd.old/cgroup.events", "populated 1\n")
		f.inspect(t, "UNKNOWN")
	})
	for _, name := range []string{"system", "slurmd"} {
		t.Run(name+" symlink", func(t *testing.T) {
			f := newCgroupFixture(t)
			target := filepath.Join(f.root, "helper")
			if err := os.Rename(filepath.Join(f.root, stepScope, "system"), target); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(f.root, stepScope, name)); err != nil {
				t.Fatal(err)
			}
			f.inspect(t, "UNKNOWN")
		})
	}
}

func TestLocalWorkloadScopeListingFailure(t *testing.T) {
	f := newCgroupFixture(t)
	// Let the slice lookup succeed. A failed scope listing can look empty.
	f.extra = `find() {
    if [[ $1 == */slurmstepd.scope ]]; then return 1; fi
    command find "$@"
}
export -f find
`
	if got := f.inspect(t, "UNKNOWN"); got.Reason != "incomplete_scan" || len(got.Steps) != 0 {
		t.Fatalf("failed scope listing: %+v", got)
	}
}

func TestLocalWorkloadJobListingFailure(t *testing.T) {
	f := newCgroupFixture(t)
	// Force the failed listing first, independent of filesystem order.
	f.extra = `find() {
    case "$1" in
        */slurmstepd.scope) printf '%s\0' "$1/job_17" "$1/job_18" ;;
        */job_17) command find "$@"; return 1 ;;
        *) command find "$@" ;;
    esac
}
export -f find
`
	// Slurm removed job_17 after the scope listing.
	const events = stepScope + "/job_18/step_0/user/cgroup.events"
	f.write(t, events, "populated 0\n")
	if got := f.inspect(t, "UNKNOWN"); got.Reason != "incomplete_scan" || len(got.Steps) != 1 || got.Steps[0].JobID != 18 {
		t.Errorf("lost the readable step after a removed job: %+v", got)
	}
	f.write(t, events, "populated 1\n")
	if got := f.inspect(t, "BUSY"); got.Reason != "populated_step" || len(got.Steps) != 1 || got.Steps[0].JobID != 18 || !got.Steps[0].Populated {
		t.Errorf("missed live work after a removed job: %+v", got)
	}

	// A failed listing can emit a valid step before returning an error.
	f.write(t, events, "populated 0\n")
	f.write(t, stepScope+"/job_17/step_batch/user/cgroup.events", "populated 0\n")
	if got := f.inspect(t, "UNKNOWN"); got.Reason != "incomplete_scan" || len(got.Steps) != 2 {
		t.Errorf("partial job listing: %+v", got)
	}
}

func TestLocalWorkloadStandardScopeRecheck(t *testing.T) {
	const addSibling = "mv late system.slice/node01_slurmstepd.scope"
	for _, tc := range []struct{ name, change, populated, status, reason string }{
		{"late sibling", addSibling, "0", "UNKNOWN", "scope_unverified"},
		{"partial slice listing", "touch fail_recheck", "0", "UNKNOWN", "scope_unverified"},
		{"live step with sibling", addSibling, "1", "BUSY", "populated_step"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCgroupFixture(t)
			f.write(t, "late/job_72/step_batch/user/cgroup.events", "populated 1\n")
			f.write(t, stepScope+"/job_17/step_batch/user/cgroup.events", "populated "+tc.populated+"\n")
			// The original scope keeps its identity. Even a failed find can
			// print the expected name before reporting the error.
			f.extra = `echo probe >>calls
find() {
    command find "$@" || return 1
    case "$1" in
        */*slurmstepd.scope)
            echo scan >>calls
            ` + tc.change + ` ;;
        */system.slice) [[ ! -e fail_recheck ]] ;;
    esac
}
export -f find
`
			got := f.inspect(t, tc.status)
			if got.Reason != tc.reason || len(got.Steps) != 1 || got.Steps[0].JobID != 17 {
				t.Fatalf("unexpected scope evidence: %+v", got)
			}
			if calls, err := os.ReadFile(filepath.Join(f.root, "calls")); err != nil || string(calls) != "probe\nscan\n" {
				t.Fatalf("expected one command and one job scan, got %q: %v", calls, err)
			}
		})
	}
}

func TestLocalWorkloadSystemdScopeReplacement(t *testing.T) {
	f := newCgroupFixture(t)
	f.write(t, "replacement/identity", "25:124\n")
	f.write(t, "replacement/job_17/step_batch/user/cgroup.events", "populated 1\n")
	// The new unit reports exactly the same properties as the one we scanned.
	f.extra = `systemctl() {
    mv system.slice/slurmstepd.scope original &&
        mv replacement system.slice/slurmstepd.scope &&
        printf '%s' "$FAKE_UNIT"
}
export -f systemctl
`
	if got := f.scan(t); got.Status != "UNKNOWN" || got.Reason != "scope_unverified" {
		t.Errorf("scope replaced during verification: %+v", got)
	}
	f.extra = ""
	f.inspect(t, "BUSY")
}

func TestLocalWorkloadSystemdTiming(t *testing.T) {
	for _, tc := range []struct {
		step, events, status string
		calls                int
	}{
		{"batch", "populated 1\n", "BUSY", 0},
		{"extern", "populated 1\n", "UNKNOWN", 0},
		{"0", "frozen 0\n", "UNKNOWN", 0},
		{"TDB", "populated 0\n", "UNKNOWN", 0},
		{"interactive", "populated 0\n", "EMPTY", 1},
	} {
		t.Run(tc.step, func(t *testing.T) {
			f := newCgroupFixture(t)
			f.write(t, stepScope+"/job_17/step_"+tc.step+"/user/cgroup.events", tc.events)
			f.write(t, "systemctl.calls", "")
			f.inspect(t, tc.status)
			calls, err := os.ReadFile(filepath.Join(f.root, "systemctl.calls"))
			if err != nil {
				t.Fatal(err)
			}
			if len(calls) != tc.calls {
				t.Errorf("systemctl ran %d times, want %d", len(calls), tc.calls)
			}
		})
	}
}

func TestLocalWorkloadSystemdScope(t *testing.T) {
	checkUnverified := func(t *testing.T, f *cgroupFixture) {
		t.Helper()
		if got := f.inspect(t, "UNKNOWN"); got.Reason != "scope_unverified" {
			t.Errorf("unverified scope: %+v", got)
		}
	}
	t.Run("active scope elsewhere", func(t *testing.T) {
		tree := newCgroupFixture(t)
		tree.unit = strings.ReplaceAll(activeStepUnit, "system.slice", "other.slice")
		tree.write(t, "other.slice/slurmstepd.scope/job_17/step_0/user/cgroup.events", "populated 1\n")
		checkUnverified(t, tree)
	})
	t.Run("unreadable identity", func(t *testing.T) {
		f := newCgroupFixture(t)
		if err := os.Remove(filepath.Join(f.root, stepScope, "identity")); err != nil {
			t.Fatal(err)
		}
		checkUnverified(t, f)
		f.write(t, stepScope+"/job_17/step_batch/user/cgroup.events", "populated 1\n")
		f.inspect(t, "BUSY")
	})
	for _, tc := range []struct{ name, unit, extra string }{
		{"device changed during listing", activeStepUnit, `find() {
    command find "$@" || return 1
    if [[ $1 == */slurmstepd.scope ]]; then echo 26:123 > "$1/identity"; fi
}
export -f find
`},
		{"missing", "", ""},
		{"failed", activeStepUnit, "export FAKE_UNIT_STATUS=1\n"},
		{"inactive", strings.Replace(activeStepUnit, "=active", "=inactive", 1), ""},
		{"wrong slice", strings.Replace(activeStepUnit, "Slice=system", "Slice=other", 1), ""},
		{"wrong path", strings.Replace(activeStepUnit, "/slurmstepd.scope", "/node01_slurmstepd.scope", 1), ""},
		{"partial", strings.TrimSuffix(activeStepUnit, "ActiveState=active\n"), ""},
		{"duplicate", activeStepUnit + "ActiveState=active\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := newCgroupFixture(t)
			tree.unit, tree.extra = tc.unit, tc.extra
			checkUnverified(t, tree)
		})
	}

	// Slurm can reuse an existing path even when the standard unit is active.
	f := newCgroupFixture(t)
	f.write(t, "(null)/slurmstepd.scope/cgroup.events", "populated 1\n")
	checkUnverified(t, f)
	f.write(t, stepScope+"/job_17/step_0/user/cgroup.events", "populated 1\n")
	if got := f.inspect(t, "BUSY"); got.Reason != "populated_step" {
		t.Fatalf("lost populated step: %+v", got)
	}
}
