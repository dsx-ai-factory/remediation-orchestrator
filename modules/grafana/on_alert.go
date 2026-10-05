// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package grafana

import (
	"fmt"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
)

// matchesFilter checks if an alert matches the filter options from an entrypoint.
// Empty filters match all alerts.
func matchesFilter(opts *onAlertOpts, alert *Alert) bool {
	if opts.AlertName != "" && opts.AlertName != alert.AlertName {
		return false
	}

	if opts.Severity != "" && opts.Severity != alert.Severity {
		return false
	}

	if opts.Status != "" && opts.Status != alert.Status {
		return false
	}

	if len(opts.Labels) > 0 {
		for key, value := range opts.Labels {
			if alertValue, ok := alert.Labels[key]; !ok || alertValue != value {
				return false
			}
		}
	}

	return true
}

// GetOnAlertWorkflowID generates a deterministic workflow ID using the alert fingerprint.
func GetOnAlertWorkflowID(scriptName, entrypointName, fingerprint string) string {
	return fmt.Sprintf("%s_%s-%s-%s", scriptrt.EntrypointTypeOnGrafanaAlert, scriptName, entrypointName, fingerprint)
}
