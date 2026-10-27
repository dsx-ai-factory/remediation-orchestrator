// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"encoding/json"

	report "github.com/dsx-ai-factory/remediation-orchestrator/sdk/testreport"
)

func reportWire(r *report.Report) map[string]any {
	data, err := json.Marshal(r)
	if err != nil {
		panic(err)
	}
	var value map[string]any
	if err := json.Unmarshal(data, &value); err != nil {
		panic(err)
	}
	return value
}

func withReportMetadata(r *report.Report, metadata map[string]any) *report.Report {
	value := reportWire(r)
	for key, item := range metadata {
		value[key] = item
	}
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	// These fixtures replace historical producer structs, including their wire normalization.
	var parsed report.LegacyReport
	if err := json.Unmarshal(data, &parsed); err != nil {
		panic(err)
	}
	return (*report.Report)(&parsed)
}
