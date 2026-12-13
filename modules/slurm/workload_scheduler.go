// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package slurm

import (
	"bufio"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm/slurmutil"
)

type workloadLimits struct {
	jsonBytes, configBytes int64
	perList, visits        int
}

var defaultWorkloadLimits = workloadLimits{
	jsonBytes: 256 << 20, configBytes: 1 << 20, perList: 65_536, visits: 1 << 20,
}

// Both readers consume through EOF. The extra byte distinguishes an exact
// fit from a valid-looking prefix followed by excess whitespace or fields.
func boundedWorkloadRead(r io.Reader, limit int64, read func(io.Reader) error) error {
	input := &io.LimitedReader{R: r, N: limit + 1}
	if err := read(input); err != nil {
		return err
	}
	if input.N == 0 {
		return errors.New("workload response exceeds byte limit")
	}
	return nil
}

func workloadJSON[T any](ctx context.Context, run workloadCommand, cmd, field string, limit int64, observe func(T) error) error {
	// Slurm 24.05 lacks the latest alias. Since 24.11, bare --json can
	// inherit parser flags that turn an empty tres_used into null. Check
	// each client first: squeue can load all jobs before rejecting a parser.
	script := `set -- ` + cmd + ` || exit 1
client=$1
shift
version=$("$client" --version) || exit 1
[[ $version =~ ^slurm\ ([0-9]{2}\.[0-9]{2})\.[0-9]+(-[^[:space:]]+)?$ ]] || exit 1
release=${BASH_REMATCH[1]}
if [[ $release == 24.05 ]]; then
    json=--json
elif [[ $release < 24.11 ]]; then
    exit 1
else
    json=--json=latest
fi
SLURM_JSON=compact "$client" "$json" "$@" | gzip -c`
	return run(ctx, workloadSlurmCommand(script), func(r io.Reader) error {
		data, err := gzip.NewReader(r)
		if err != nil {
			return err
		}
		defer data.Close()
		return boundedWorkloadRead(data, limit, func(r io.Reader) error {
			return readWorkloadList(r, field, observe)
		})
	})
}

func collectScheduler(ctx context.Context, run workloadCommand, members []string, limits workloadLimits) (map[string]*SchedulerWorkload, error) {
	queue := workloadQueue{hosts: make(map[string]*hostJobs, len(members)), limits: limits}
	for _, name := range members {
		queue.hosts[name] = &hostJobs{}
	}
	jobErr := workloadJSON(ctx, run, "squeue --local --all --states=all", "jobs", limits.jsonBytes,
		func(row workloadJobRow) error { return queue.observe(ctx, row) })
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	results := make(map[string]*SchedulerWorkload, len(members))
	nodeErr := workloadJSON(ctx, run, "scontrol --all show node", "nodes", limits.jsonBytes, func(node workloadNode) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if node.Name == "" || node.Hostname == "" {
			return errors.New("incomplete Slurm node identity")
		}
		// An excluded row can alias an included host, in either order.
		if node.Name != node.Hostname || results[node.Name] != nil {
			for _, key := range []string{node.Name, node.Hostname} {
				delete(queue.hosts, key)
				delete(results, key)
			}
		} else if jobs := queue.hosts[node.Name]; jobs != nil {
			result := node.observation()
			jobs.apply(result, jobErr, queue.uncertain)
			results[node.Name] = result
		}
		return nil
	})
	if nodeErr != nil {
		return nil, errors.New("workload node inventory failed")
	}

	// show config also pings the controllers. Only possible negatives
	// need visibility and tracking, even if the check succeeds for a peer.
	var candidates []*SchedulerWorkload
	for _, result := range results {
		if result.Status == workloadClear {
			candidates = append(candidates, result)
		}
	}
	if len(candidates) > 0 {
		config := make(workloadConfig)
		err := run(ctx, workloadSlurmCommand("scontrol show config"), func(r io.Reader) error {
			return boundedWorkloadRead(r, limits.configBytes, config.read)
		})
		reason := config.jobRestriction()
		tracking, freezer := config.tracking()
		if err != nil {
			reason = "config_read_failed"
			tracking, freezer = reason, false
		}
		for _, result := range candidates {
			result.Tracking, result.AllowsFreezer = tracking, freezer
			if reason != "" {
				result.Status, result.Reason = workloadUnknown, reason
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return results, nil
}

func workloadSlurmCommand(cmd string) string {
	// Both clients inherit selection filters (including SCONTROL_FUTURE).
	// Preserve the host's configured Slurm installation and credentials.
	const clearFilters = `unset -v SLURM_CLUSTERS "${!SQUEUE_@}" "${!SCONTROL_@}" && `
	// A successful gzip must not mask a failed Slurm client.
	return "bash -o pipefail -c " + command.ShellQuote(clearFilters+cmd)
}

type workloadQueue struct {
	hosts     map[string]*hostJobs
	limits    workloadLimits
	visits    int
	uncertain bool
}

type hostJobs struct {
	seen    [workloadPriorities]bool
	details workloadDetails[*WorkloadJob]
}

type workloadJobRow struct {
	ID     uint32   `json:"job_id"`
	States []string `json:"job_state"`
	Nodes  *string  `json:"nodes"`
}

func (j *hostJobs) apply(result *SchedulerWorkload, jobErr error, uncertain bool) {
	if jobErr != nil {
		// A streamed job can precede a JSON error or a failed command exit.
		// Only the independent node read can establish scheduler work here.
		if result.Status != workloadBusy {
			result.Status, result.Reason = workloadUnknown, "queue_read_failed"
		}
		result.Jobs = []*WorkloadJob{}
		return
	}
	switch {
	case result.Status == workloadBusy:
		// A positive allocation does not require a visible job.
	case j.seen[workloadDeciding]:
		result.Status, result.Reason = workloadBusy, "active_job"
	case result.Status != workloadClear:
		// Unavailability can cause Slurm to give up waiting for cleanup.
	case j.seen[workloadCleanup]:
		// The cleanup list can lag this node's epilog, even across a requeue.
		result.Status, result.Reason = workloadUnknown, "cleanup_conflict"
	case j.seen[workloadAmbiguous] || uncertain:
		result.Status, result.Reason = workloadUnknown, "job_unverified"
	}
	j.details.finish(result, &result.Jobs, &result.OmittedJobs)
}

func (r *WorkloadJob) priority() int {
	base := ""
	bases := 0
	for _, state := range r.States {
		switch state {
		case "PENDING", "RUNNING", "SUSPENDED", "COMPLETED", "CANCELLED", "FAILED",
			"TIMEOUT", "NODE_FAIL", "PREEMPTED", "BOOT_FAIL", "DEADLINE", "OUT_OF_MEMORY":
			bases++
			base = state
		}
	}
	switch {
	case r.JobID == 0 || bases != 1:
		return workloadAmbiguous
	case slices.Contains(r.States, "COMPLETING"):
		return workloadCleanup
	case base == "RUNNING" || base == "SUSPENDED" || slices.Contains(r.States, "CONFIGURING"):
		return workloadDeciding
	case base != "PENDING" && len(r.States) == 1:
		// Slurm retains finished jobs with their original allocation. Only
		// an unflagged finished base is unambiguously historical.
		return workloadInactive
	default:
		// A late SIGSTOP reply can set STOPPED even after cancellation.
		return workloadAmbiguous
	}
}

// EnumerateNodeList skips empty elements and trims whitespace. A truncated
// allocation must not qualify a retained job as verified history.
var incompleteAllocation = regexp.MustCompile(`(^|,|\[)(,|\]|$)|[^a-zA-Z0-9._,\[\]-]`)

func (q *workloadQueue) observe(ctx context.Context, row workloadJobRow) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if row.Nodes != nil && *row.Nodes == "" {
		return nil
	}
	if row.Nodes == nil || incompleteAllocation.MatchString(*row.Nodes) {
		q.uncertain = true
		return nil
	}
	nodes, err := slurmutil.EnumerateNodeList(*row.Nodes)
	if err != nil {
		q.uncertain = true
		return nil
	}
	// Do not attribute even the prefix until the entire allocation is known.
	targets := make(map[*hostJobs]struct{})
	count := 0
	for name := range nodes {
		if err := ctx.Err(); err != nil {
			return err
		}
		q.visits++
		if q.visits > q.limits.visits {
			return errors.New("workload queue exceeds allocation visit limit")
		}
		count++
		if count > q.limits.perList || !validResolveIdentifier.MatchString(name) {
			q.uncertain = true
			return nil
		}
		if jobs := q.hosts[name]; jobs != nil {
			targets[jobs] = struct{}{}
		}
	}
	if len(targets) == 0 {
		return nil
	}
	job := &WorkloadJob{JobID: row.ID, States: row.States}
	priority, detail := job.priority(), sizeWorkloadDetail(job)
	for jobs := range targets {
		jobs.seen[priority] = true
		if job.JobID != 0 && len(job.States) != 0 {
			jobs.details.addSized(detail, priority)
		}
	}
	return nil
}

type workloadNode struct {
	Name        string   `json:"name"`
	Hostname    string   `json:"hostname"`
	States      []string `json:"state"`
	AllocCPUs   *uint16  `json:"alloc_cpus"`
	AllocMemory *uint64  `json:"alloc_memory"`
	TRESUsed    *string  `json:"tres_used"`
}

func (n *workloadNode) observation() *SchedulerWorkload {
	r := &SchedulerWorkload{
		Status: workloadUnknown, Reason: "node_unverified",
		AllocCPUs: n.AllocCPUs, AllocMemory: n.AllocMemory,
	}
	// Bound the non-list metadata independently of the job budget. A
	// missing or oversized field cannot establish a negative.
	if len(n.States) <= 64 && !slices.ContainsFunc(n.States, func(s string) bool { return len(s) > 64 }) {
		r.NodeStates = n.States
	} else {
		r.NodeTruncated = true
	}
	if n.TRESUsed != nil && len(*n.TRESUsed) > 16_384 {
		r.NodeTruncated = true
	} else {
		r.TRESUsed = n.TRESUsed
	}
	idle, responsive := false, true
	for _, state := range n.States {
		switch state {
		case "ALLOCATED", "MIXED", "COMPLETING":
			r.Status, r.Reason = workloadBusy, "node_allocated_or_completing"
			return r
		case "IDLE":
			if idle {
				responsive = false
			}
			idle = true
		case "RESERVED", "MAINTENANCE", "BLOCKED", "DRAIN", "PLANNED", "DYNAMIC_NORM", "CLOUD":
			// Admission and provisioning flags do not imply work.
			// CLOUD can persist after power-up.
		default:
			responsive = false
		}
	}
	if n.AllocCPUs != nil && *n.AllocCPUs > 0 || n.AllocMemory != nil && *n.AllocMemory > 0 ||
		n.TRESUsed != nil && hasAllocatedTRES(*n.TRESUsed) {
		r.Status, r.Reason = workloadBusy, "allocated_resources"
	} else if idle && responsive && r.NodeStates != nil && r.AllocCPUs != nil && r.AllocMemory != nil && r.TRESUsed != nil && *r.TRESUsed == "" {
		r.Status, r.Reason = workloadClear, ""
	}
	return r
}

// A no-consume TRES can appear with a literal zero. A nonempty string by
// itself is neither proof of positive allocation nor a verified empty TRES.
var workloadTRES = regexp.MustCompile(`^[[:alnum:]_./:-]+=([0-9]+(?:\.[0-9]+)?)[KkMGTPE]?$`)

func hasAllocatedTRES(value string) bool {
	for pair := range strings.SplitSeq(value, ",") {
		if match := workloadTRES.FindStringSubmatch(pair); match != nil && strings.ContainsAny(match[1], "123456789") {
			return true
		}
	}
	return false
}

type workloadConfig map[string]string

func (c workloadConfig) read(r io.Reader) error {
	scanner := bufio.NewScanner(r)
	// Slurm prints host lists on one line. Leave room for the EOF check
	// when that line fills the entire response without a final newline.
	scanner.Buffer(nil, int(defaultWorkloadLimits.configBytes)+1)
	for scanner.Scan() {
		key, value, _ := strings.Cut(scanner.Text(), "=")
		key = strings.TrimSpace(key)
		switch key {
		case "PrivateData", "ProctrackType", "CgroupPlugin", "CgroupMountpoint", "CgroupSlice",
			"IgnoreSystemd", "IgnoreSystemdOnFailure":
			if _, duplicate := c[key]; duplicate {
				value = ""
			}
			c[key] = strings.TrimSpace(value)
		}
	}
	return scanner.Err()
}

func (c workloadConfig) jobRestriction() string {
	if c["PrivateData"] == "none" {
		return ""
	}
	seen := make(map[string]bool)
	for flag := range strings.SplitSeq(c["PrivateData"], ",") {
		switch flag {
		case "jobs":
			return "private_jobs"
		case "accounts", "events", "nodes", "partitions", "reservations", "usage", "users":
			if seen[flag] {
				return "visibility_unverified"
			}
			seen[flag] = true
		default:
			return "visibility_unverified"
		}
	}
	return ""
}

// Autodetect selects the plugin on each worker. A missing v2 slice says
// nothing about whether the controller permits the v1 freezer hierarchy.
func (c workloadConfig) tracking() (v2Scope string, allowsFreezer bool) {
	if c["ProctrackType"] != "proctrack/cgroup" {
		return "tracking_unverified", false
	}
	if c["CgroupMountpoint"] != "/sys/fs/cgroup" {
		return "scope_unverified", false
	}
	switch c["CgroupPlugin"] {
	case "autodetect":
		return c.v2Scope(), true
	case "cgroup/v1":
		return "tracking_unverified", true
	case "cgroup/v2":
		return c.v2Scope(), false
	default:
		return "tracking_unverified", false
	}
}

func (c workloadConfig) v2Scope() string {
	slice := c["CgroupSlice"]
	if slice != "system.slice" && slice != "(null)" {
		return "scope_unverified"
	}
	// Only an explicit IgnoreSystemd=yes identifies a Slurm-managed scope.
	// IgnoreSystemdOnFailure alone cannot tell us which path the node took.
	ignore, specified := c["IgnoreSystemd"]
	if ignore == "yes" {
		return workloadNeedsSlurmdScope
	}
	if specified && ignore != "no" {
		return "scope_unverified"
	}
	// An unset slice and a literal "(null)" look identical to the controller.
	if slice == "system.slice" || (ignore == "no" && c["IgnoreSystemdOnFailure"] == "no") {
		return workloadNeedsSystemdScope
	}
	return "scope_unverified"
}
