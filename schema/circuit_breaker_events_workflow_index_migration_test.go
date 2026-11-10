// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package schema_test

import (
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/schema/schematest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

const (
	circuitBreakerEventsWorkflowIndex  = "idx_circuit_breaker_events_workflow_created_at"
	circuitBreakerEventsCreatedAtIndex = "idx_circuit_breaker_events_created_at"
	circuitBreakerEventsTenantIndex    = "idx_circuit_breaker_events_tenant_uuid"
)

func TestMigrateTo268_ReplacesCircuitBreakerEventsIndexes(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)

	schematest.MigrateTo(t, pool, 267)
	assertIndexMissing(t, pool, circuitBreakerEventsWorkflowIndex)
	assertScreentestIndexColumns(t, pool, circuitBreakerEventsCreatedAtIndex, "created_at")
	assertScreentestIndexColumns(t, pool, circuitBreakerEventsTenantIndex, "tenant_uuid")

	schematest.MigrateTo(t, pool, 268)
	assertScreentestIndexColumns(t, pool, circuitBreakerEventsWorkflowIndex, "tenant_uuid, script_name, workflow_name, created_at")
	assertIndexMissing(t, pool, circuitBreakerEventsCreatedAtIndex)
	assertIndexMissing(t, pool, circuitBreakerEventsTenantIndex)

	schematest.MigrateTo(t, pool, 267)
	assertIndexMissing(t, pool, circuitBreakerEventsWorkflowIndex)
	assertScreentestIndexColumns(t, pool, circuitBreakerEventsCreatedAtIndex, "created_at")
	assertScreentestIndexColumns(t, pool, circuitBreakerEventsTenantIndex, "tenant_uuid")
}
