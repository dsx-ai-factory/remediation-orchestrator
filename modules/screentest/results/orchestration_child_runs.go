// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package results

const childRunsStructuredPrefix = `
	WITH structured_child_runs AS MATERIALIZED (
		SELECT DISTINCT ngr.run_id
		FROM screentest_runs sr
		JOIN screentest_phase_runs pr
			ON pr.tenant_uuid = sr.tenant_uuid
			AND pr.screentest_run_id = sr.run_id
		JOIN screentest_node_group_runs ngr
			ON ngr.tenant_uuid = pr.tenant_uuid
			AND ngr.phase_run_id = pr.id
		WHERE sr.tenant_uuid = @tenant_uuid
		  AND sr.workflow_id = @orchestration_workflow_id`

const childRunsHistory = `
		  AND NULLIF(ngr.run_id, '') IS NOT NULL
	),
	child_runs AS NOT MATERIALIZED (
		SELECT run_id FROM structured_child_runs
		UNION
		SELECT DISTINCT h_child.run_id
		FROM screentest_history h_child
		JOIN screentest_history h_parent
			ON h_parent.tenant_uuid = h_child.tenant_uuid
			AND h_child.orchestration_id = h_parent.orchestration_id
			AND h_parent.entity_type = 'orchestration'
		JOIN screentest_runs sr
			ON sr.tenant_uuid = h_parent.tenant_uuid
			AND sr.run_id = h_parent.run_id
		WHERE sr.tenant_uuid = @tenant_uuid
		  AND sr.workflow_id = @orchestration_workflow_id`

const childRunsHistorySuffix = `
		  AND h_child.entity_type = 'group'
		  AND h_child.event_type != 'RUNNING'
	)`

const executionRunFilter = "\n\t\t  AND sr.run_id = @orchestration_run_id"

const (
	// orchestrationChildRunsCTE resolves the child (node group) run IDs of one
	// orchestration workflow into a child_runs CTE for the per-workflow read
	// paths to join against.
	//
	// Structured checkpoints are the durable source for current runs. History is
	// best-effort, but it also bridges legacy runs and individual checkpoint gaps.
	// UNION deduplicates children present in both sources, including per-node
	// history rows for the same child run.
	orchestrationChildRunsCTE = childRunsStructuredPrefix + childRunsHistory + childRunsHistorySuffix
	// Filter both membership sources so a sibling execution cannot contribute children.
	executionChildRunsCTE = childRunsStructuredPrefix + executionRunFilter + childRunsHistory + executionRunFilter + childRunsHistorySuffix
)
