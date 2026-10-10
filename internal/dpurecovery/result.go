// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package dpurecovery

import (
	"fmt"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
)

// Result crosses the module boundary as a typed value so a script cannot
// substitute a dictionary or a caller-supplied healthy boolean for evidence.
type Result struct {
	Recovered     bool
	Reason        string
	Action        string
	DataHall      string
	SiteID        string
	HostMachineID string
	DpuMachineIDs []string
	IncidentKey   string
	WorkflowID    string
	RunID         string
	StartedAt     time.Time
	VerifiedAt    time.Time
	ValidUntil    time.Time
	Details       string
}

func (r *Result) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"recovered":       scriptrt.MakeStarValue("Whether recovery was verified", r.Recovered),
		"reason":          scriptrt.MakeStarValue("Recovery or escalation reason", r.Reason),
		"action":          scriptrt.MakeStarValue("Observed action branch", r.Action),
		"host_machine_id": scriptrt.MakeStarValue("Verified host", r.HostMachineID),
		"dpu_machine_ids": scriptrt.MakeStarValue("Observed DPUs", r.DpuMachineIDs),
		"incident_key":    scriptrt.MakeStarValue("Observed incident", r.IncidentKey),
		"details":         scriptrt.MakeStarValue("Last observation as JSON", r.Details),
	}
}

func (r *Result) ValidateOwnerIdentity(workflowID, runID string) error {
	if r == nil || !r.Recovered || r.Reason != "stable_health" {
		return fmt.Errorf("claim completion requires verified DPU recovery")
	}
	if r.WorkflowID == "" || r.RunID == "" || r.WorkflowID != workflowID || r.RunID != runID {
		return fmt.Errorf("recovery evidence belongs to a different workflow owner")
	}
	if r.HostMachineID == "" || r.SiteID == "" || r.DataHall == "" || r.IncidentKey == "" || len(r.DpuMachineIDs) == 0 ||
		(r.Action != "restart" && r.Action != "firmware") {
		return fmt.Errorf("recovery evidence is incomplete")
	}
	if r.StartedAt.IsZero() || !r.VerifiedAt.After(r.StartedAt) || !r.ValidUntil.After(r.VerifiedAt) {
		return fmt.Errorf("recovery evidence is expired or has invalid timestamps")
	}
	return nil
}

func (r *Result) ValidateOwner(workflowID, runID string, now time.Time) error {
	if err := r.ValidateOwnerIdentity(workflowID, runID); err != nil {
		return err
	}
	if now.Before(r.VerifiedAt) || !now.Before(r.ValidUntil) {
		return fmt.Errorf("recovery evidence is expired or has invalid timestamps")
	}
	return nil
}
