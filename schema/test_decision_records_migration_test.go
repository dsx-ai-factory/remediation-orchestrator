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

// Before 249, ingest kept a record that named no framework with NULL framework columns.
// The migration must carry such a row through the NOT NULL change instead of failing.
func TestMigrateTo249_KeepsARecordKeptWithoutAFramework(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 248)
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO test_decision_records
			(tenant_uuid, record_id, content_hash, schema_version, correlation_id, document, violations)
		VALUES
			('00000000-0000-0000-0000-000000000001', 'r', 'sha256:x', '3.0.0', 'c', '{"record_id":"r"}', '[]')`); err != nil {
		t.Fatalf("insert a record without a framework: %v", err)
	}

	schematest.MigrateTo(t, pool, 249)

	var name, version, document string
	if err := pool.QueryRow(t.Context(),
		`SELECT framework_name, framework_version, document::text FROM test_decision_records WHERE record_id = 'r'`,
	).Scan(&name, &version, &document); err != nil {
		t.Fatalf("read the record after the migration: %v", err)
	}
	if name != "" || version != "" || document != `{"record_id": "r"}` {
		t.Errorf("framework %q/%q, document %s; want empty framework and the document unchanged", name, version, document)
	}
}

// Before 249, correlation_id was nullable. A record kept without one must survive the NOT NULL
// change, taking the value from its document when the document has it.
func TestMigrateTo249_KeepsARecordKeptWithoutACorrelationID(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 248)
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO test_decision_records
			(tenant_uuid, record_id, content_hash, schema_version, framework_name, framework_version, document, violations)
		VALUES
			('00000000-0000-0000-0000-000000000001', 'in-doc', 'sha256:x', '3.0.0', 'f', '1', '{"correlation_id":"c1"}', '[]'),
			('00000000-0000-0000-0000-000000000001', 'absent', 'sha256:y', '3.0.0', 'f', '1', '{}', '[]')`); err != nil {
		t.Fatalf("insert records without a correlation_id: %v", err)
	}

	schematest.MigrateTo(t, pool, 249)

	got := map[string]string{}
	rows, err := pool.Query(t.Context(), `SELECT record_id, correlation_id FROM test_decision_records`)
	if err != nil {
		t.Fatalf("read the records after the migration: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, correlation string
		if err := rows.Scan(&id, &correlation); err != nil {
			t.Fatalf("scan: %v", err)
		}
		got[id] = correlation
	}
	if got["in-doc"] != "c1" || got["absent"] != "" {
		t.Errorf("correlation_id by record = %v; want in-doc=c1 and absent=\"\"", got)
	}
}
