// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package schema_test

import (
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/schema/schematest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

const domainThresholdOverrideLatestIndex = "idx_screentest_pipeline_domain_threshold_overrides_domain_latest"

func TestMigrateTo220_AddsDomainThresholdOverrideLatestIndex(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)

	schematest.MigrateTo(t, pool, 219)
	assertIndexMissing(t, pool, domainThresholdOverrideLatestIndex)

	schematest.MigrateTo(t, pool, 220)
	assertScreentestIndexColumns(
		t,
		pool,
		domainThresholdOverrideLatestIndex,
		"tenant_uuid, script_name, entrypoint_name, domain_name, phase, id DESC",
	)
}

func TestMigrateTo220_DownDropsDomainThresholdOverrideLatestIndex(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)

	schematest.MigrateTo(t, pool, 220)
	assertScreentestIndexExists(t, pool, domainThresholdOverrideLatestIndex)

	schematest.MigrateTo(t, pool, 219)
	assertIndexMissing(t, pool, domainThresholdOverrideLatestIndex)
}
