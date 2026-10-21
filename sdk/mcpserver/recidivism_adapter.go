// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package mcpserver

import (
	"context"
	"fmt"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/recidivism"
)

// recidivismBackend is the subset of the recidivism module used by the adapter (for testability).
// Renamed from "checker" to avoid clashing with the public RecidivismChecker interface in recidivist_check_tool.go.
// The method stays CheckRecidivistSync to distinguish sync calls from Temporal activities.
type recidivismBackend interface {
	CheckRecidivistSync(ctx context.Context, input recidivism.CheckRecidivistInput) (*recidivism.RecidivistStatus, error)
}

// recidivismCheckerImpl implements RecidivismChecker by calling the recidivism backend.
type recidivismCheckerImpl struct {
	backend recidivismBackend
}

// Check implements RecidivismChecker by calling backend.CheckRecidivistSync and mapping the result.
func (a *recidivismCheckerImpl) Check(ctx context.Context, params *RecidivistCheckParams) (RecidivistCheckResult, error) {
	input := paramsToInput(params)
	status, err := a.backend.CheckRecidivistSync(ctx, input)
	if err != nil {
		return RecidivistCheckResult{}, fmt.Errorf("recidivism check: %w", err)
	}
	return statusToResult(status), nil
}

// paramsToInput maps MCP RecidivistCheckParams to recidivism.CheckRecidivistInput.
func paramsToInput(params *RecidivistCheckParams) recidivism.CheckRecidivistInput {
	in := recidivism.CheckRecidivistInput{
		ClusterID:               params.ClusterID,
		TimeWindow:              params.TimeWindow,
		RepeatCount:             0,
		SameClassCountThreshold: -1,
	}
	idType := params.IdentifierType
	if idType == "" {
		idType = IdentifierTypeAuto
	}
	switch idType {
	case IdentifierTypeHostname, IdentifierTypeAuto:
		in.Hostname = params.Identifier
	case IdentifierTypeSerial:
		in.StableIDField = stableIDFieldSerial
		in.DatacenterNodeID = params.Identifier
	}
	if params.TotalFailureThreshold != nil {
		in.RepeatCount = *params.TotalFailureThreshold
	}
	if params.RepeatFailureThreshold != nil {
		in.SameClassCountThreshold = *params.RepeatFailureThreshold
	}
	return in
}

// stableIDFieldSerial is the tag field name used when identifier_type is "serial".
const stableIDFieldSerial = "serial_number"

// statusToResult maps recidivism.RecidivistStatus to MCP RecidivistCheckResult.
func statusToResult(s *recidivism.RecidivistStatus) RecidivistCheckResult {
	if s == nil {
		return RecidivistCheckResult{}
	}
	history := make([]FailureHistoryEntry, len(s.FailureHistory))
	for i, d := range s.FailureHistory {
		history[i] = FailureHistoryEntry{
			Timestamp:   d.Timestamp,
			TriageClass: d.TriageClass,
		}
	}
	return RecidivistCheckResult{
		ClusterID:              s.ClusterID,
		FailureCount:           len(s.FailureHistory),
		IsRecidivist:           s.IsRecidivist,
		RecidivistIDField:      s.RecidivistIDField,
		RecidivistID:           s.RecidivistID,
		TimeWindowDuration:     formatDuration(s.TimeWindowDuration),
		TotalFailureThreshold:  s.RepeatCountThreshold,
		FailureHistory:         history,
		RepeatFailureThreshold: s.SameClassCountThreshold,
		RepeatClass:            s.RepeatClass,
	}
}

// formatDuration formats a time.Duration for API responses (e.g. "72h0m0s" -> "72h" when whole hours).
func formatDuration(d time.Duration) string {
	if d == 0 {
		return "0s"
	}
	// Prefer compact form: 72h, 7d-like if we had days. time.Duration is in nanosecond; standard format is 72h0m0s.
	// Return Go's default string representation; it's readable (e.g. "72h0m0s"). Callers can parse with time.ParseDuration.
	return d.String()
}

// NewRecidivismChecker returns a RecidivismChecker that uses the given recidivism module.
func NewRecidivismChecker(module *recidivism.Module) RecidivismChecker {
	if module == nil {
		return nil
	}
	return &recidivismCheckerImpl{backend: module}
}
