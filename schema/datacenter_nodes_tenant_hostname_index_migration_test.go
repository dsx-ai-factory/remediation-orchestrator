// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package schema_test

import (
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/schema/schematest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

const datacenterNodesTenantHostnameIndex = "idx_datacenter_nodes_tenant_hostname"

func TestMigrateTo261_AddsDatacenterNodesTenantHostnameIndex(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)

	schematest.MigrateTo(t, pool, 260)
	assertIndexMissing(t, pool, datacenterNodesTenantHostnameIndex)

	schematest.MigrateTo(t, pool, 261)
	assertScreentestIndexColumns(t, pool, datacenterNodesTenantHostnameIndex, "tenant_uuid, hostname")

	schematest.MigrateTo(t, pool, 260)
	assertIndexMissing(t, pool, datacenterNodesTenantHostnameIndex)
}
