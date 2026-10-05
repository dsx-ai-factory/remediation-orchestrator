// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package htmlutil

import (
	"fmt"
	"html"

	"go.temporal.io/api/enums/v1"
)

// TemporalStatusString converts a Temporal WorkflowExecutionStatus enum to
// the uppercase status string expected by maestro-temporal-status-tag.
func TemporalStatusString(status enums.WorkflowExecutionStatus) string {
	switch status {
	case enums.WORKFLOW_EXECUTION_STATUS_RUNNING:
		return "RUNNING"
	case enums.WORKFLOW_EXECUTION_STATUS_COMPLETED:
		return "COMPLETED"
	case enums.WORKFLOW_EXECUTION_STATUS_FAILED:
		return "FAILED"
	case enums.WORKFLOW_EXECUTION_STATUS_CANCELED:
		return "CANCELED"
	case enums.WORKFLOW_EXECUTION_STATUS_TERMINATED:
		return "TERMINATED"
	case enums.WORKFLOW_EXECUTION_STATUS_TIMED_OUT:
		return "TIMED_OUT"
	case enums.WORKFLOW_EXECUTION_STATUS_CONTINUED_AS_NEW:
		return "CONTINUED_AS_NEW"
	default:
		return "UNKNOWN"
	}
}

// TemporalStatusTag creates a maestro-temporal-status-tag component HTML string
// for displaying Temporal workflow execution status with appropriate styling.
// Returns a string so it can be composed with other template.HTML helpers.
func TemporalStatusTag(status enums.WorkflowExecutionStatus) string {
	return TemporalStatusTagFromString(TemporalStatusString(status))
}

// TemporalStatusTagFromString creates a maestro-temporal-status-tag component HTML string
// from a status string (e.g., "RUNNING", "COMPLETED", "FAILED").
// The status is HTML-escaped for safety.
func TemporalStatusTagFromString(status string) string {
	return fmt.Sprintf(`<maestro-temporal-status-tag status="%s"></maestro-temporal-status-tag>`, html.EscapeString(status))
}
