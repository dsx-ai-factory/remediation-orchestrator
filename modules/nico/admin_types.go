// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nico

import "github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"

type AdminPowerArgs struct {
	MachineID                   string `json:"machine_id"`
	Action                      string `json:"action"`
	DataHall                    string `json:"data_hall,omitempty"`
	AcknowledgeAttachedInstance bool   `json:"acknowledge_attached_instance,omitempty"`
}

type AdminPowerResult struct {
	Success   bool   `json:"success"`
	Error     string `json:"error,omitempty"`
	Cluster   string `json:"cluster,omitempty"`
	MachineID string `json:"machine_id,omitempty"`
	Action    string `json:"action,omitempty"`
}

func (r *AdminPowerResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"success":    scriptrt.MakeStarValue("Whether the call succeeded", r.Success),
		"error":      scriptrt.MakeStarValue("Error message if failed", r.Error),
		"cluster":    scriptrt.MakeStarValue("Source cluster label", r.Cluster),
		"machine_id": scriptrt.MakeStarValue("Target machine id", r.MachineID),
		"action":     scriptrt.MakeStarValue("Power action sent", r.Action),
	}
}
