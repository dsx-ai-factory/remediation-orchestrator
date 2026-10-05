// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package causalgraph

import (
	"context"
	"encoding/json"
	"fmt"
)

const maxFunctionCallDetailBytes = 4096

func (s *store) loadCausalGraphFunctionCallDetails(ctx context.Context, workflowRunID int64) (map[int]CausalGraphNode, error) {
	args := scriptGraphArgs(ctx, workflowRunID)
	rows, err := s.pool.Query(ctx, `
		SELECT
			cgn.call_sequence_id,
			call_event.event_data,
			return_event.event_data
		FROM causal_graph_nodes cgn
		INNER JOIN causal_graph_runs cgr ON cgr.id = cgn.causal_graph_run_id
		INNER JOIN script_workflow_runs r ON r.id = cgr.workflow_run_id
		LEFT JOIN script_workflow_events call_event
			ON call_event.workflow_run_id = cgr.workflow_run_id
			AND call_event.sequence_id = cgn.call_sequence_id
		LEFT JOIN script_workflow_events return_event
			ON return_event.workflow_run_id = cgr.workflow_run_id
			AND return_event.sequence_id = cgn.return_sequence_id
		WHERE cgr.workflow_run_id = @root_workflow_run_id
		  AND cgr.graph_type = @graph_type
		  AND cgr.graph_run_id = @graph_run_id
		  AND r.tenant_uuid = @tenant_uuid
		ORDER BY cgn.call_sequence_id
	`, args)
	if err != nil {
		return nil, fmt.Errorf("query causal graph function call details: %w", err)
	}
	defer rows.Close()

	out := make(map[int]CausalGraphNode)
	for rows.Next() {
		var seq int
		var callData, returnData []byte
		if err := rows.Scan(&seq, &callData, &returnData); err != nil {
			return nil, fmt.Errorf("scan causal graph function call details: %w", err)
		}
		functionCallDetails := CausalGraphNode{
			SeqID:        seq,
			ArgsDetail:   detailFromEventField(callData, "args"),
			ReturnDetail: detailFromReturnEvent(returnData),
		}
		if functionCallDetails.ArgsDetail == "" && functionCallDetails.ReturnDetail == "" {
			continue
		}
		out[seq] = functionCallDetails
	}
	return out, rows.Err()
}

func detailFromReturnEvent(data json.RawMessage) string {
	if detail := detailFromEventField(data, "result"); detail != "" {
		return detail
	}
	return detailFromEventField(data, "error")
}

func detailFromEventField(data json.RawMessage, field string) string {
	if len(data) == 0 {
		return ""
	}
	var envelope struct {
		Details map[string]json.RawMessage `json:"details"`
	}
	if json.Unmarshal(data, &envelope) != nil {
		return ""
	}
	raw := envelope.Details[field]
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	return truncMiddleStr(string(raw), maxFunctionCallDetailBytes)
}
