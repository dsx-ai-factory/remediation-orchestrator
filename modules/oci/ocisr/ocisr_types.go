// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package ocisr

import (
	"github.com/oracle/oci-go-sdk/v65/cims"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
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
