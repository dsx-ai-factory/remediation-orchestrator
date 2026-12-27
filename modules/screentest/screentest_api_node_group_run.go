// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/httpresponse"
)

// nodeGroupRunResponse is the minimal workflow_id/child_run_id projection for
// resolving a screentest child-workflow's Temporal run ID to its workflow ID.
// ChildRunID matches the json:"child_run_id" naming every sibling endpoint
// uses for this same concept (screentest_api_run_summaries.go,
// screentest_api_run_failures.go, screentest_api_test_results.go) — plain
// run_id is reserved for the orchestration-level ID in screentest_api_runs.go.
// The other NodeGroupRun fields (status, error, hostnames, timestamps, raw
// validator output) are omitted deliberately: there is no named consumer for
// them yet.
type nodeGroupRunResponse struct {
	WorkflowID string `json:"workflow_id"`
	ChildRunID string `json:"child_run_id"`
}

// @Summary Resolve a screentest node-group run's Temporal workflow ID
// @Description Looks up the node-group (child/group) run for the given Temporal run ID and returns its workflow_id. Used to build the (workflow_id, run_id) pair maestro_workflow_timeline requires, since the existing screentest read endpoints only ever surface child_run_id for a child run.
// @Tags screen-test
// @Produce json
// @Param runID path string true "Node-group run's Temporal run ID"
// @Success 200 {object} nodeGroupRunResponse
// @Failure 400 {string} string "Bad Request"
// @Failure 404 {string} string "Not Found"
// @Failure 500 {string} string "Internal Server Error"
// @Router /api/v1/screen-test/node-group-runs/{runID} [get]
func (m *Module) apiNodeGroupRun(w http.ResponseWriter, r *http.Request) {
	run, err := m.NodeGroupRun(r.Context(), r.PathValue("runID"))
	if err != nil {
		httpresponse.WriteError(w, r, m.logger, err)
		return
	}
	m.writeJSON(w, r, run)
}

// NodeGroupRunIDs is the workflow ID and run ID of one node group run.
type NodeGroupRunIDs = nodeGroupRunResponse

// NodeGroupRun returns the workflow ID of the node group run with the given
// Temporal run ID. The errors are those of
// GET /api/v1/screen-test/node-group-runs/{runID}.
func (m *Module) NodeGroupRun(ctx context.Context, runID string) (NodeGroupRunIDs, error) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return NodeGroupRunIDs{}, badRequest(errors.New("runID path segment is required"))
	}

	run, err := GetNodeGroupRunByRunID(ctx, m.pool, runID)
	switch {
	case errors.Is(err, ErrNotFound):
		return NodeGroupRunIDs{}, &httpresponse.Error{Status: http.StatusNotFound, Message: "no such node group run"}
	case err != nil:
		m.logger.Error("failed to look up screen test node group run", "error", err, "run_id", runID)
		return NodeGroupRunIDs{}, internalError("failed to look up screen test node group run")
	}

	return NodeGroupRunIDs{
		WorkflowID: run.WorkflowID,
		ChildRunID: run.RunID,
	}, nil
}
