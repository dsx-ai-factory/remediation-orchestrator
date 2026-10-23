// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ocisr

import (
	"github.com/oracle/oci-go-sdk/v65/cims"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

type incidentState struct {
	Key              string
	LifecycleState   cims.LifecycleStateEnum
	LifecycleDetails cims.LifecycleDetailsEnum
	TimeUpdated      *int
	IsAvailable      bool
}

func (i *incidentState) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"key":               scriptrt.MakeStarValue("The incident key.", i.Key),
		"lifecycle_state":   scriptrt.MakeStarValue("The incident lifecycle state.", string(i.LifecycleState)),
		"lifecycle_details": scriptrt.MakeStarValue("The incident lifecycle details.", string(i.LifecycleDetails)),
		"time_updated":      scriptrt.MakeStarValue("The timestamp when the incident was in this state.", i.TimeUpdated),
		"is_available":      scriptrt.MakeStarValue("Boolean indicating if the data for this incident is available.", i.IsAvailable),
	}
}

type incidentChangeEvent struct {
	PreviousState incidentState
	CurrentState  incidentState
}

func (i *incidentChangeEvent) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"previous_state": scriptrt.MakeStarValue("The last known state of the incident.", i.PreviousState),
		"current_state":  scriptrt.MakeStarValue("The current state of the incident.", i.CurrentState),
	}
}
