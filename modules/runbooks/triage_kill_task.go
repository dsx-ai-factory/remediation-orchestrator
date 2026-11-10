// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

const (
	killTaskRootDiskMaxUsedPercent = 90

	// Brief D-state processes are common during teardown; a second sample avoids
	// treating them as a persistent failure.
	killTaskStuckProcessRecheckDelay = 30 * time.Second
)

var (
	processIDPattern    = regexp.MustCompile(`^[0-9]+$`)
	diskPercentPattern  = regexp.MustCompile(`^([0-9]{1,3})%$`)
	gpuProcessIDPattern = regexp.MustCompile(`^[0-9]+$`)
)

func parseUninterruptibleProcessIDs(output string) ([]string, error) {
	var ids []string
	seen := make(map[string]bool)
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 2 || !processIDPattern.MatchString(fields[1]) {
			return nil, fmt.Errorf("invalid process listing")
		}
		if !strings.HasPrefix(fields[0], "D") || seen[fields[1]] {
			continue
		}
		seen[fields[1]] = true
		ids = append(ids, fields[1])
	}
	sort.Strings(ids)
	return ids, nil
}

func parseRootDiskUsedPercent(output string) (int, error) {
	lines := strings.Split(strings.TrimSpace(output), "\n")
	if len(lines) != 2 || strings.TrimSpace(lines[0]) != "Use%" {
		return 0, fmt.Errorf("invalid root disk usage output")
	}
	match := diskPercentPattern.FindStringSubmatch(strings.TrimSpace(lines[1]))
	if match == nil {
		return 0, fmt.Errorf("invalid root disk usage value")
	}
	percent, err := strconv.Atoi(match[1])
	if err != nil || percent > 100 {
		return 0, fmt.Errorf("invalid root disk usage value")
	}
	return percent, nil
}

func parseGPUComputeProcessIDs(output string) ([]string, error) {
	var ids []string
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !gpuProcessIDPattern.MatchString(line) {
			return nil, fmt.Errorf("invalid GPU process listing")
		}
		ids = append(ids, line)
	}
	return ids, nil
}

func intersectSorted(a, b []string) []string {
	var common []string
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			common = append(common, a[i])
			i++
			j++
		case a[i] < b[j]:
			i++
		default:
			j++
		}
	}
	return common
}

type TriageKillTaskArgs struct {
	config *ClusterConfig
	nodeID NodeID
}

type TriageKillTaskResult struct {
	Healthy bool
	Reason  string
}

// triageKillTask requires evidence that job teardown finished and the node is
// healthy before the caller can consider returning a drained node to service.
func triageKillTask(ctx workflow.Context, m *Module, args *TriageKillTaskArgs) (*TriageKillTaskResult, error) {
	if args == nil {
		return nil, fmt.Errorf("arguments cannot be nil")
	}
	if args.nodeID == "" {
		return nil, fmt.Errorf("invalid node ID")
	}
	if args.config == nil {
		return nil, fmt.Errorf("invalid config")
	}
	if m.ssh == nil {
		return nil, fmt.Errorf("SSH module is required for kill task triage")
	}
	// Reject unknown hosts before SSH so invalid input cannot trigger remote commands.
	if _, err := m.validateHostPresentImpl(ctx, m, &validateHostPresentArgs{
		config: args.config,
		nodeID: args.nodeID,
	}); err != nil {
		return nil, fmt.Errorf("validate host before kill task triage: %w", err)
	}
	nodeID := string(args.nodeID)
	run := func(operation, executable string, commandArgs ...string) (*command.ExecuteCommandResult, error) {
		return executeTriageSSH(ctx, m.ssh, operation, command.ExecuteCommandArgs{
			NodeID:  nodeID,
			Command: executable,
			Args:    commandArgs,
			Timeout: 15 * time.Minute,
		})
	}
	notCleared := func(reason string) (*TriageKillTaskResult, error) {
		return &TriageKillTaskResult{Healthy: false, Reason: reason}, nil
	}

	// Processes stuck in uninterruptible sleep are what keeps Slurm from killing the
	// job step, so sample twice and only trust processes that are stuck in both.
	first, err := run("list processes", "ps", "-eo", "stat=,pid=")
	if err != nil {
		return nil, err
	}
	firstStuck, err := parseUninterruptibleProcessIDs(first.Stdout)
	if err != nil {
		return nil, fmt.Errorf("parse process listing: %w", err)
	}
	if len(firstStuck) > 0 {
		if err = workflow.Sleep(ctx, killTaskStuckProcessRecheckDelay); err != nil {
			return nil, fmt.Errorf("wait before rechecking processes: %w", err)
		}
		second, runErr := run("recheck processes", "ps", "-eo", "stat=,pid=")
		if runErr != nil {
			return nil, runErr
		}
		secondStuck, parseErr := parseUninterruptibleProcessIDs(second.Stdout)
		if parseErr != nil {
			return nil, fmt.Errorf("parse rechecked process listing: %w", parseErr)
		}
		if stuck := intersectSorted(firstStuck, secondStuck); len(stuck) > 0 {
			return notCleared(fmt.Sprintf("%d process(es) stuck in uninterruptible sleep", len(stuck)))
		}
	}

	// A process that still holds a GPU means the job did not tear down.
	gpuProcs, err := run(
		"list GPU processes",
		"nvidia-smi", "--query-compute-apps=pid", "--format=csv,noheader",
	)
	if err != nil {
		return nil, err
	}
	gpuIDs, err := parseGPUComputeProcessIDs(gpuProcs.Stdout)
	if err != nil {
		return nil, fmt.Errorf("parse GPU process listing: %w", err)
	}
	if len(gpuIDs) > 0 {
		return notCleared(fmt.Sprintf("%d process(es) still hold a GPU", len(gpuIDs)))
	}

	disk, err := run("check root disk usage", "df", "--output=pcent", "/")
	if err != nil {
		return nil, err
	}
	used, err := parseRootDiskUsedPercent(disk.Stdout)
	if err != nil {
		return nil, fmt.Errorf("parse root disk usage: %w", err)
	}
	if used > killTaskRootDiskMaxUsedPercent {
		return notCleared(fmt.Sprintf("root filesystem is %d%% full", used))
	}

	// Retain the contract that a node is only cleared when its health check passes.
	health, err := m.healthCheckImpl(ctx, m, &HealthCheckArgs{
		config: args.config,
		nodeID: args.nodeID,
	})
	if err != nil {
		return nil, fmt.Errorf("run health check after kill task triage: %w", err)
	}
	if health == nil || health.Results == nil || health.Results.Result != "PASS" {
		return notCleared("health check did not pass")
	}
	return &TriageKillTaskResult{Healthy: true}, nil
}
