// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package slurm

import (
	"encoding/json"
	"strconv"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

const (
	workloadBusy    = "BUSY"
	workloadEmpty   = "EMPTY"
	workloadUnknown = "UNKNOWN"

	workloadResultBytes = 512 << 10
)

// LocalWorkload reports the observed tasks in one worker's Slurm cgroups.
type LocalWorkload struct {
	Status       string          `json:"status"`
	Reason       string          `json:"reason"`
	Steps        []*WorkloadStep `json:"steps"`
	OmittedSteps int             `json:"omitted_steps"`
}

func (r *LocalWorkload) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"status":        scriptrt.MakeStarValue("BUSY for a populated non-extern step, EMPTY for a verified tree with no observed step tasks, UNKNOWN otherwise.", r.Status),
		"reason":        scriptrt.MakeStarValue("Reason for the finding, blank for EMPTY. extern_only cannot distinguish a helper from an adopted session.", r.Reason),
		"steps":         scriptrt.MakeStarValue("Observed steps, with populated non-extern steps first, then populated extern steps, then inactive steps.", r.Steps),
		"truncated":     scriptrt.MakeStarValue("Whether the 512 KiB result limit omitted details. False does not imply a complete scan.", r.OmittedSteps != 0),
		"omitted_steps": scriptrt.MakeStarValue("Number of observed steps omitted from steps.", r.OmittedSteps),
	}
}

// WorkloadStep identifies a Slurm step without exposing individual processes.
type WorkloadStep struct {
	JobID     uint32 `json:"job_id"`
	Step      string `json:"step"`
	Populated bool   `json:"populated"`
}

func (r *WorkloadStep) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"job_id":    scriptrt.MakeStarValue("Slurm job ID.", r.JobID),
		"step":      scriptrt.MakeStarValue("Step label, including the heterogeneous component suffix when present.", r.Step),
		"populated": scriptrt.MakeStarValue("Whether the v1 freezer step or v2 user subtree contained live processes.", r.Populated),
	}
}

const (
	workloadDeciding = iota
	workloadAmbiguous
	workloadInactive
	workloadPriorities
)

type sizedStep struct {
	step *WorkloadStep
	size int
}

// Bound each priority separately so a live step at the end of a long
// listing can still displace inactive steps at the beginning.
type stepDetails struct {
	count  int
	groups [workloadPriorities]struct {
		bytes   int
		entries []sizedStep
	}
}

func (d *stepDetails) add(step *WorkloadStep, priority int) {
	d.count++
	group := &d.groups[priority]
	if group.bytes >= workloadResultBytes {
		return
	}
	encoded, err := json.Marshal(step)
	if err != nil || group.bytes+len(encoded) > workloadResultBytes {
		return
	}
	group.bytes += len(encoded) + 1
	group.entries = append(group.entries, sizedStep{step, len(encoded)})
}

// Temporal's JSON converter includes escaped strings, array separators and
// the omission count. Size the envelope once, then account for each change.
func (d *stepDetails) finish(result *LocalWorkload) {
	result.Steps, result.OmittedSteps = []*WorkloadStep{}, 0
	envelope, err := json.Marshal(result)
	result.OmittedSteps = d.count
	if err != nil {
		return
	}
	size := len(envelope) - 1 // exclude the initial zero in the omission count
	for _, group := range d.groups {
		for _, entry := range group.entries {
			extra := entry.size
			if len(result.Steps) > 0 {
				extra++
			}
			if size+extra+len(strconv.Itoa(result.OmittedSteps-1)) > workloadResultBytes {
				continue
			}
			result.Steps = append(result.Steps, entry.step)
			result.OmittedSteps--
			size += extra
		}
	}
}
