// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package slurm

import (
	"bufio"
	"context"
	_ "embed"
	"errors"
	"io"
	"strconv"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

//go:embed workload_local.sh
var workloadLocalScript string

func inspectLocal(ctx context.Context, hostname string, run workloadCommand) *LocalWorkload {
	cmd := "bash -c " + command.ShellQuote(workloadLocalScript) + " -- " + command.ShellQuote(hostname)
	result := &LocalWorkload{Status: workloadUnknown, Reason: "local_read_failed"}
	var steps stepDetails
	var busy, extern, complete, freezer, slurmdVerified bool
	var systemdID string
	err := run(ctx, cmd, func(r io.Reader) error {
		s := bufio.NewScanner(r)
		if !s.Scan() {
			return errors.New("missing scope check")
		}
		switch s.Text() {
		case "hostname_mismatch", "unsupported_cgroup", "scope_unverified":
			result.Reason = s.Text()
			return errors.New("unverified scope")
		case "v1", "v2":
			freezer = s.Text() == "v1"
			result.Reason = "incomplete_scan"
		default:
			return errors.New("unexpected scope check")
		}
		incomplete := false
		for s.Scan() {
			line := s.Text()
			if line == "scope_unverified" {
				result.Reason = line
				return errors.New("scope changed during scan")
			}
			if id, ok := strings.CutPrefix(line, "done "); ok && !freezer {
				systemdID = id
				line = "done"
			}
			if line == "done" || (!freezer && line == "slurmd_verified") {
				slurmdVerified = line == "slurmd_verified"
				complete = !incomplete && !s.Scan()
				break
			}
			step, ok := parseWorkloadStep(line)
			if !ok {
				incomplete = true
				continue
			}
			priority := workloadInactive
			if step.Populated {
				if label, _, _ := strings.Cut(step.Step, "+"); label == "extern" {
					// Both an adopted login and a namespace helper can set this bit.
					extern = true
					priority = workloadAmbiguous
				} else {
					busy = true
					priority = workloadDeciding
				}
			}
			steps.add(step, priority)
		}
		return s.Err()
	})
	switch {
	case busy:
		result.Status, result.Reason = workloadBusy, "populated_step"
	case err != nil:
		result.Reason = workloadFailure(err, result.Reason)
	case complete && extern:
		result.Reason = "extern_only"
	case complete:
		// The standard v2 tree can outlive its systemd unit. Only a
		// possible negative on that path needs a second command.
		if freezer || slurmdVerified || hasActiveSystemdScope(ctx, run, systemdID) {
			result.Status, result.Reason = workloadEmpty, ""
		} else {
			result.Reason = "scope_unverified"
		}
	}
	steps.finish(result)
	return result
}

func hasActiveSystemdScope(ctx context.Context, run workloadCommand, before string) bool {
	if before == "" {
		return false
	}
	// Slurm can reuse a literal "(null)" hierarchy while an old unit is active.
	const check = `root=/sys/fs/cgroup
other="$root/(null)"
[[ ! -e "$other" && ! -L "$other" ]] &&
    LC_ALL=C systemctl --no-pager show slurmstepd.scope -p ActiveState -p Slice -p ControlGroup &&
    stat -c 'ScopeID=%d:%i' "$root/system.slice/slurmstepd.scope"`
	required := map[string]bool{
		"ActiveState=active":                          true,
		"Slice=system.slice":                          true,
		"ControlGroup=/system.slice/slurmstepd.scope": true,
		"ScopeID=" + before:                           true,
	}
	err := run(ctx, "bash -c "+command.ShellQuote(check), func(r io.Reader) error {
		s := bufio.NewScanner(r)
		for s.Scan() {
			property := s.Text()
			if !required[property] {
				return errors.New("unexpected systemd scope property")
			}
			delete(required, property)
		}
		return s.Err()
	})
	return err == nil && len(required) == 0
}

func parseWorkloadStep(line string) (*WorkloadStep, bool) {
	fields := strings.Fields(line)
	if len(fields) != 3 || (fields[2] != "0" && fields[2] != "1") {
		return nil, false
	}
	jobID, err := strconv.ParseUint(fields[0], 10, 32)
	if err != nil || jobID == 0 {
		return nil, false
	}
	label, component, hasComponent := strings.Cut(fields[1], "+")
	if hasComponent {
		if _, err := strconv.ParseUint(component, 10, 32); err != nil {
			return nil, false
		}
	}
	switch label {
	case "batch", "interactive", "extern":
	default:
		if _, err := strconv.ParseUint(label, 10, 32); err != nil {
			return nil, false
		}
	}
	return &WorkloadStep{JobID: uint32(jobID), Step: fields[1], Populated: fields[2] == "1"}, true
}
