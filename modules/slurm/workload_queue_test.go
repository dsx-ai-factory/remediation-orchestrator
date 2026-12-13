// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package slurm

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func idleRow(name string) string {
	return strings.ReplaceAll(idleNode, workloadTarget, name)
}

func assignedJob(id int, allocation string, states ...string) string {
	return strings.Replace(jobRow(id, states...), "node[01-03]", allocation, 1)
}

func twoNodeScheduler() *schedulerInput {
	s := idleScheduler()
	s.nodes = slurmList("nodes", idleNode, idleRow("node02"))
	return s
}

func TestWorkloadRefreshJSONFlags(t *testing.T) {
	s := idleScheduler()
	s.inspect(t, "CLEAR", true)

	// Trace argv separately from the compressed response so even a failed
	// read or a version check inside command substitution is counted.
	const clients = `
export SQUEUE_USERS=someone SQUEUE_ACCOUNT=test SQUEUE_STATES=PENDING SQUEUE_NEW_FILTER=test SLURM_CLUSTERS=other SCONTROL_FUTURE=1
slurm() {
    [[ -z ${SQUEUE_USERS+x}${SQUEUE_ACCOUNT+x}${SQUEUE_STATES+x}${SQUEUE_NEW_FILTER+x}${SLURM_CLUSTERS+x}${SCONTROL_FUTURE+x} ]] || exit 3
    printf '%s\n' "$@" >&2
    if [[ $2 == --version ]]; then
        printf '%s\n' "$CLIENT_VERSION"
        [[ $FAIL != version ]]
    else
        [[ $2 == show || $SLURM_JSON == compact ]] || exit 4
        printf 'data\n'
        [[ $FAIL != read ]]
    fi
}
squeue() { CLIENT_VERSION=$QUEUE_VERSION slurm squeue "$@"; }
scontrol() { CLIENT_VERSION=$CONTROL_VERSION slurm scontrol "$@"; }
export -f squeue scontrol slurm
`
	for _, tc := range []struct {
		name           string
		index          int
		queue, control string
		fail, want     string
		wantErr        bool
	}{
		{"older queue", 0, "slurm 24.05.5", "slurm 24.11.0", "", "squeue --version squeue --json --local --all --states=all", false},
		{"newer inventory", 1, "slurm 24.05.5", "slurm 24.11.0", "", "scontrol --version scontrol --json=latest --all show node", false},
		{"newer queue", 0, "slurm 25.11.8", "slurm 24.05.4-1", "", "squeue --version squeue --json=latest --local --all --states=all", false},
		{"older inventory", 1, "slurm 25.11.8", "slurm 24.05.4-1", "", "scontrol --version scontrol --json --all show node", false},
		{"settings", 2, "", "", "", "scontrol show config", false},
		{"invalid version", 0, "slurm 24.05.bad", "", "", "squeue --version", true},
		{"unsupported version", 1, "", "slurm 23.11.9", "", "scontrol --version", true},
		{"failed version", 0, "slurm 24.05.5", "", "version", "squeue --version", true},
		{"failed read", 0, "slurm 25.11.8", "", "read", "squeue --version squeue --json=latest --local --all --states=all", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := clients + s.commands[tc.index]
			if tc.index < 2 && !tc.wantErr {
				script += " | gzip -dc"
			}
			cmd := exec.CommandContext(t.Context(), "/bin/bash", "-o", "pipefail", "-c", script)
			cmd.Env = append(cmd.Environ(), "QUEUE_VERSION="+tc.queue, "CONTROL_VERSION="+tc.control, "FAIL="+tc.fail)
			var trace strings.Builder
			cmd.Stderr = &trace
			out, err := cmd.Output()
			if (err != nil) != tc.wantErr || trace.String() != strings.ReplaceAll(tc.want, " ", "\n")+"\n" || err == nil && string(out) != "data\n" {
				t.Fatalf("argv=%q, output=%q, err=%v; want %q, error=%t", trace.String(), out, err, tc.want, tc.wantErr)
			}
		})
	}
}

func TestWorkloadRefreshSlurm2511(t *testing.T) {
	// Keep the client field shapes independent of the Go fixtures. These are
	// excerpts from Slurm 25.11.0 (select/cons_tres, CR_CPU) with a two-node
	// salloc and a held sbatch requesting node03. Only unrelated fields were removed.
	s := &schedulerInput{
		jobs: `{"jobs":[
			{"job_id":1,"job_state":["RUNNING"],"nodes":"node[01-02]","required_nodes":"node[01-02]","scheduled_nodes":""},
			{"job_id":2,"job_state":["PENDING"],"nodes":"","required_nodes":"node03","scheduled_nodes":""}
		],"meta":{"plugin":{"data_parser":"data_parser/v0.0.44"},"slurm":{"release":"25.11.0"}},"errors":[],"warnings":[]}`,
		nodes: `{"nodes":[
			{"name":"node01","hostname":"node01","state":["MIXED"],"alloc_memory":0,"alloc_cpus":1,"alloc_idle_cpus":1,"tres_used":"cpu=1"},
			{"name":"node02","hostname":"node02","state":["MIXED"],"alloc_memory":0,"alloc_cpus":1,"alloc_idle_cpus":1,"tres_used":"cpu=1"},
			{"name":"node03","hostname":"node03","state":["IDLE"],"alloc_memory":0,"alloc_cpus":0,"alloc_idle_cpus":2,"tres_used":""}
		],"meta":{"plugin":{"data_parser":"data_parser/v0.0.44"},"slurm":{"release":"25.11.0"}},"errors":[],"warnings":[]}`,
		config: `PrivateData             = none
ProctrackType           = proctrack/cgroup
SLURM_VERSION           = 25.11.0
CgroupMountpoint        = /sys/fs/cgroup
CgroupPlugin            = cgroup/v2
CgroupSlice             = (null)
IgnoreSystemd           = no
IgnoreSystemdOnFailure  = no
`,
	}
	got := s.collect(t, "node01", "node02", "node03")
	for _, name := range []string{"node01", "node02"} {
		if r := got[name]; r == nil || r.Status != "BUSY" || len(r.Jobs) != 1 || r.Jobs[0].JobID != 1 {
			t.Fatalf("%s allocation: %+v", name, r)
		}
	}
	if r := got["node03"]; r == nil || r.Status != "CLEAR" || len(r.Jobs) != 0 || r.Tracking != workloadNeedsSystemdScope {
		t.Fatalf("requested but unassigned host: %+v", r)
	}
	f := newInspection(t)
	f.scheduler = got["node01"]
	f.runStarlark(t, `
def main():
    s = slurm.inspect_node_workload("node01").scheduler
    if s.jobs[0].states != ["RUNNING"] or s.node_states != ["MIXED"] or s.alloc_cpus != 1 or s.tres_used != "cpu=1":
        fail("missing Slurm allocation evidence")
`)
}

func TestWorkloadRefreshUnfilteredLocalQueue(t *testing.T) {
	s := twoNodeScheduler()
	s.nodes = slurmList("nodes", idleNode, idleRow("node02"), idleRow("excluded"))
	s.jobs = slurmList("jobs", assignedJob(42, "node01,excluded", "RUNNING"))
	got := s.collect(t, "node01", "node02")
	if len(got) != 2 || got["node01"].Status != "BUSY" || len(got["node01"].Jobs) != 1 ||
		got["node02"].Status != "CLEAR" || len(got["node02"].Jobs) != 0 {
		t.Fatalf("unexpected assignments: %+v", got)
	}
	if len(s.commands) != 3 || strings.Contains(s.commands[0], " -w") || strings.Contains(s.commands[0], "--nodelist") {
		t.Fatalf("expected one unfiltered local queue: %v", s.commands)
	}
}

func TestWorkloadRefreshFixedWidthAllocation(t *testing.T) {
	s := idleScheduler()
	var names, rows []string
	for i := 1; i <= 101; i++ {
		name := fmt.Sprintf("node%03d", i)
		names = append(names, name)
		rows = append(rows, idleRow(name))
	}
	s.jobs = slurmList("jobs", assignedJob(1, "node[001-100]", "SUSPENDED"))
	s.nodes = slurmList("nodes", rows...)
	got := s.collect(t, names...)
	for _, name := range names {
		r := got[name]
		if name == "node101" {
			if r.Status != "CLEAR" || len(r.Jobs) != 0 {
				t.Fatalf("unassigned host: %+v", r)
			}
		} else if r.Status != "BUSY" || len(r.Jobs) != 1 || r.Jobs[0].JobID != 1 {
			t.Errorf("%s: %+v", name, r)
		}
	}
}

func TestWorkloadRefreshExplicitEmptyAllocation(t *testing.T) {
	s := twoNodeScheduler()
	var rows []string
	for i, state := range []string{"PENDING", "COMPLETED", "RUNNING", "COMPLETING"} {
		rows = append(rows, fmt.Sprintf(`{"job_id":%d,"job_state":[%q],"nodes":"","required_nodes":"node01","scheduled_nodes":"node01"}`, i+1, state))
	}
	s.jobs = slurmList("jobs", append(rows, assignedJob(9, "node02", "SUSPENDED"))...)
	got := s.collect(t, "node01", "node02")
	if r := got["node01"]; r.Status != "CLEAR" || len(r.Jobs) != 0 || r.OmittedJobs != 0 {
		t.Fatalf("requested names assigned: %+v", r)
	}
	if r := got["node02"]; r.Status != "BUSY" || len(r.Jobs) != 1 || r.Jobs[0].JobID != 9 {
		t.Fatalf("missing assignment: %+v", r)
	}
	s.jobs = strings.Replace(emptyJobs, `"jobs":[]`, `"jobs":[`+strings.Join(rows, ",")+`]`, 1)
	if r := s.inspect(t, "UNKNOWN", false); r.Reason != "queue_read_failed" {
		t.Fatalf("accepted empty warning for nonempty queue: %+v", r)
	}
}

func TestWorkloadRefreshUncertainAllocation(t *testing.T) {
	s := twoNodeScheduler()
	s.nodes = slurmList("nodes", idleNode, idleRow("node02"), idleRow("node03"))
	for _, tc := range []struct{ row, first, third string }{
		{`{"job_id":1,"job_state":["RUNNING"]}`, "BUSY", "UNKNOWN"},
		{`{"job_id":1,"job_state":["RUNNING"],"nodes":null}`, "BUSY", "UNKNOWN"},
		{assignedJob(1, "node02,node[", "RUNNING"), "BUSY", "UNKNOWN"},
		{assignedJob(1, "node02,node[00001-65536]", "RUNNING"), "BUSY", "UNKNOWN"},
		{assignedJob(0, "node02", "RUNNING"), "BUSY", "CLEAR"},
		{assignedJob(1, "node02", "UNRECOGNIZED"), "BUSY", "CLEAR"},
		{`{"job_id":"wrong","nodes":"node02"}`, "UNKNOWN", "UNKNOWN"},
	} {
		s.jobs = slurmList("jobs", assignedJob(7, "node01", "SUSPENDED"), tc.row)
		got := s.collect(t, "node01", "node02", "node03")
		if a, b, c := got["node01"], got["node02"], got["node03"]; a.Status != tc.first || b.Status != "UNKNOWN" ||
			c.Status != tc.third || (len(a.Jobs) == 1) != (tc.first == "BUSY") || tc.third == "UNKNOWN" && len(b.Jobs) != 0 {
			t.Fatalf("row %s: %+v %+v %+v", tc.row, a, b, c)
		}
	}
}

func TestWorkloadRefreshPartialSchedulerEvidence(t *testing.T) {
	s := twoNodeScheduler()
	s.nodes = slurmList("nodes", nodeWithStates("ALLOCATED"), idleRow("node02"))
	for _, fail := range []string{"squeue", ""} {
		s.jobs = slurmList("jobs", jobRow(2, "RUNNING"))
		s.failCommand = fail
		if fail == "" {
			s.jobs = strings.TrimSuffix(s.jobs, "}")
		}
		got := s.collect(t, "node01", "node02")
		if got["node01"].Status != "BUSY" || got["node02"].Status != "UNKNOWN" || len(s.commands) != 2 {
			t.Fatalf("incomplete queue: %+v, %+v", got["node01"], got["node02"])
		}
		for _, r := range got {
			if len(r.Jobs) != 0 || r.OmittedJobs != 0 || r.Tracking != "" {
				t.Fatalf("retained failed queue evidence: %+v", r)
			}
		}
	}
}

func TestWorkloadRefreshSharedSettings(t *testing.T) {
	for _, peers := range [][]string{nil, {"node02"}, {"node02", "node03"}} {
		s := idleScheduler()
		s.nodes = slurmList("nodes", idleNode, idleRow("node02"), idleRow("node03"), idleRow("alias"),
			`{"name":"excluded","hostname":"alias"}`, strings.ReplaceAll(nodeWithStates("ALLOCATED"), "node01", "allocated"))
		s.jobs = slurmList("jobs", assignedJob(1, "node01,alias", "RUNNING"))
		s.config = strings.Replace(standardConfig, "none", "jobs", 1)
		for _, fail := range []string{"", "show config"} {
			s.failCommand = fail
			got := s.collect(t, append([]string{"node01", "alias", "allocated"}, peers...)...)
			if got["alias"] != nil || len(s.commands) != min(3, 2+len(peers)) {
				t.Fatalf("unverified alias or repeated settings: %+v, %v", got, s.commands)
			}
			for _, name := range []string{"node01", "allocated"} {
				if r := got[name]; r.Status != "BUSY" || r.Tracking != "" {
					t.Fatalf("peer tracked or lost positive: %+v", r)
				}
			}
			for _, name := range peers {
				if r := got[name]; r.Status != "UNKNOWN" || (r.Tracking == workloadNeedsSystemdScope) != (fail == "") {
					t.Fatalf("private or failed settings: %+v", r)
				}
			}
		}
	}
}

func TestWorkloadRefreshLongConfigLine(t *testing.T) {
	limit := defaultWorkloadLimits.configBytes
	s := idleScheduler()
	s.config = "SuspendExcNodes = " + strings.Repeat("node01,", 10_000) + "node02\n" + standardConfig
	if got := s.inspect(t, "CLEAR", true); got.Tracking != workloadNeedsSystemdScope {
		t.Fatalf("missed settings after a long line: %+v", got)
	}

	// A single line at the response limit needs room to detect EOF.
	const key = "PrivateData = none"
	line := key + strings.Repeat(" ", int(limit)-len(key))
	cfg := make(workloadConfig)
	if err := boundedWorkloadRead(strings.NewReader(line), limit, cfg.read); err != nil || cfg["PrivateData"] != "none" {
		t.Fatalf("exact fit: %v, %v", cfg, err)
	}
	s.config += strings.Repeat(" ", int(limit)-len(s.config)+1)
	if got := s.inspect(t, "UNKNOWN", true); got.Reason != "config_read_failed" {
		t.Fatalf("accepted oversized settings: %+v", got)
	}
}

func TestWorkloadRefreshQueueTransport(t *testing.T) {
	s := idleScheduler()
	s.jobs = slurmList("jobs", jobRow(9, "RUNNING"))
	wire := compressedResponse(t, s.jobs)
	corrupt := []byte(wire)
	corrupt[len(corrupt)-8] ^= 1
	for _, data := range []string{wire, s.jobs, wire[:len(wire)-1], string(corrupt), wire + "extra"} {
		responses := s.responses(t)
		responses[0] = data
		got, err := collectScheduler(t.Context(), s.runner(t, responses), []string{workloadTarget}, defaultWorkloadLimits)
		r := got[workloadTarget]
		if err != nil || r == nil || r.AllocCPUs == nil || len(s.commands) != 2 ||
			!strings.Contains(s.commands[0], "pipefail") || !strings.Contains(s.commands[0], "| gzip -c") {
			t.Fatalf("commands %v: %+v %v", s.commands, r, err)
		}
		if (r.Status == "BUSY") != (data == wire) || (len(r.Jobs) != 0) != (data == wire) {
			t.Fatalf("accepted corrupt stream or dropped valid one: %+v", r)
		}
	}
}

func TestWorkloadSnapshotJobDetailLimit(t *testing.T) {
	const limit = 8192
	for _, delta := range []int{-1, 0, 1} {
		jobs := []*WorkloadJob{{JobID: 1, States: []string{"<", "&"}}, {JobID: 2, States: []string{"x"}}}
		jobs[1].States[0] += strings.Repeat("x", limit-payloadBytes(t, jobs)+delta)
		var details workloadDetails[*WorkloadJob]
		for _, job := range jobs {
			details.add(job, workloadAmbiguous)
		}
		r := &SchedulerWorkload{Status: "UNKNOWN", Reason: "job_unverified"}
		details.finish(r, &r.Jobs, &r.OmittedJobs)
		if n := payloadBytes(t, r.Jobs); n > limit || delta <= 0 && n != limit+delta || (r.OmittedJobs == 1) != (delta > 0) {
			t.Fatalf("boundary %+d: %d bytes, %d omitted", delta, n, r.OmittedJobs)
		}
	}
	s := twoNodeScheduler()
	rows := make([]string, 1001)
	for i := range 1000 {
		rows[i] = assignedJob(i+1, "node01", "COMPLETED")
	}
	for _, tc := range []struct {
		states []string
		status string
	}{
		{[]string{"RUNNING"}, "BUSY"},
		{[]string{"COMPLETED"}, "CLEAR"},
		{[]string{"PENDING", "COMPLETING"}, "UNKNOWN"},
	} {
		rows[1000] = assignedJob(1001, "node01", tc.states...)
		s.jobs = slurmList("jobs", rows...)
		got := s.collect(t, "node01", "node02")
		r := got["node01"]
		at := time.Unix(1234, 567000).UTC()
		r.ReadAt = &at
		if r.Status != tc.status || r.OmittedJobs <= 0 || len(r.Jobs)+r.OmittedJobs != len(rows) ||
			payloadBytes(t, r.Jobs) > limit || payloadBytes(t, r) > 512<<10 || tc.status != "CLEAR" && r.Jobs[0].JobID != 1001 ||
			got["node02"].Status != "CLEAR" || got["node02"].OmittedJobs != 0 {
			t.Fatalf("status=%s, first=%+v, omitted=%d", r.Status, r.Jobs[0], r.OmittedJobs)
		}
	}
}

func TestWorkloadRefreshSourceBudgets(t *testing.T) {
	l := defaultWorkloadLimits
	if l.jsonBytes != 256<<20 || l.configBytes != 1<<20 || l.visits != 1<<20 || l.perList != 65536 {
		t.Fatalf("limits: %+v", l)
	}
	s := twoNodeScheduler()
	s.jobs = slurmList("jobs", assignedJob(1, "node01,node[01-02],other", "COMPLETED"))
	got := s.collect(t, "node01", "node02")
	if a, b := got["node01"], got["node02"]; len(a.Jobs) != 1 || len(b.Jobs) != 1 || a.Jobs[0] != b.Jobs[0] {
		t.Fatalf("job detail not shared once: %+v %+v", a, b)
	}
	for i, cmd := range s.commands {
		if strings.Contains(cmd, "SLURM_JSON=compact") != (i < 2) {
			t.Errorf("unexpected output mode: %s", cmd)
		}
	}
}

func TestWorkloadRefreshAggregateLimits(t *testing.T) {
	for _, source := range []string{"queue", "inventory", "settings", "visits", "list"} {
		for _, over := range []bool{false, true} {
			s := idleScheduler()
			s.jobs = slurmList("jobs", assignedJob(1, "node01,other,node01", "COMPLETED"), assignedJob(2, "excluded", "COMPLETED"))
			limits := defaultWorkloadLimits
			extra := 0
			if over {
				extra = 1
			}
			switch source {
			case "queue", "inventory":
				text := &s.jobs
				if source == "inventory" {
					text = &s.nodes
				}
				*text = `{"ignored":"` + strings.Repeat("x", 512) + `",` + (*text)[1:] + "   "
				limits.jsonBytes = int64(len(*text) - extra)
			case "settings":
				limits.configBytes = int64(len(s.config) - extra)
			case "visits":
				limits.visits = 4 - extra
			case "list":
				limits.perList = 3 - extra
			}
			got, err := collectScheduler(t.Context(), s.runner(t, s.responses(t)), []string{workloadTarget}, limits)
			if source == "inventory" && over {
				if err == nil || got != nil {
					t.Fatal("published oversized inventory")
				}
				continue
			}
			if r := got[workloadTarget]; err != nil || r == nil || (r.Status == "CLEAR") == over ||
				over && (r.Reason == "queue_read_failed") != (source == "queue" || source == "visits") {
				t.Fatalf("%s over=%v: %+v, %v", source, over, r, err)
			}
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := idleScheduler()
	s.jobs = slurmList("jobs", assignedJob(1, "node[00001-65536]", "RUNNING"))
	got, err := collectScheduler(&cancelVisits{Context: ctx, cancel: cancel}, s.runner(t, s.responses(t)), []string{workloadTarget}, defaultWorkloadLimits)
	if !errors.Is(err, context.Canceled) || got != nil || len(s.commands) != 1 {
		t.Fatalf("did not stop during allocation: %v, %v", err, s.commands)
	}
}

type cancelVisits struct {
	context.Context
	cancel context.CancelFunc
	n      int
}

func (c *cancelVisits) Err() error {
	c.n++
	if c.n == 30 {
		c.cancel()
	}
	return c.Context.Err()
}
