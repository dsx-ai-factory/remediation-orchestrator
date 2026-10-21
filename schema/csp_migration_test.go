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
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/schema/schematest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

func TestMigrateTo169_AddsCSPTenantColumnsAndChecks(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 168)
	seedCSPDiscoveredDomainRows(t, pool)

	schematest.MigrateTo(t, pool, 169)

	assertCSPTenantRows(t, pool, 2, 2)
	assertTenantUUIDColumn(t, pool, "csp_discovered_domain_snapshots", false, true)
	assertTenantUUIDColumn(t, pool, "csp_discovered_domains", false, true)
	assertCSPTenantCheckNotValid(t, pool, "csp_discovered_domain_snapshots", "csp_discovered_domain_snapshots_tenant_uuid_not_null")
	assertCSPTenantCheckNotValid(t, pool, "csp_discovered_domains", "csp_discovered_domains_tenant_uuid_not_null")

	insertCSPDiscoveredDomainRowsWithoutTenant(t, pool)
	assertCSPTenantRows(t, pool, 3, 3)

	assertCSPExplicitNullTenantRejected(t, pool, `
		INSERT INTO csp_discovered_domain_snapshots (
			tenant_uuid, provider, account_id, total_domains, available_domains, in_use_domains
		) VALUES (
			NULL, 'aws', 'null-account', 1, 1, 0
		)
	`, "csp_discovered_domain_snapshots_tenant_uuid_not_null")
	assertCSPExplicitNullTenantRejected(t, pool, `
		INSERT INTO csp_discovered_domains (
			tenant_uuid, provider, resource_id, host_count, in_use_count
		) VALUES (
			NULL, 'aws', 'null-domain', 1, 0
		)
	`, "csp_discovered_domains_tenant_uuid_not_null")
}

func TestMigrateTo170_AddsCSPTenantIndexesAndUniqueConstraint(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 168)
	seedCSPDiscoveredDomainRows(t, pool)

	schematest.MigrateTo(t, pool, 170)

	assertCSPTenantRows(t, pool, 2, 2)
	assertCSPTenantIndexValid(t, pool, "idx_csp_discovered_domain_snapshots_tenant_time")
	assertCSPTenantIndexValid(t, pool, "idx_csp_discovered_domains_tenant_active")
	assertCSPTenantIndexValid(t, pool, "idx_csp_discovered_domains_tenant_available")
	assertCSPTenantIndexValid(t, pool, "csp_discovered_domains_tenant_provider_resource_id_key")
	assertUniqueConstraintColumns(t, pool, "csp_discovered_domains", "csp_discovered_domains_tenant_provider_resource_id_key", "tenant_uuid,provider,resource_id")
	assertUniqueConstraintColumns(t, pool, "csp_discovered_domains", "csp_discovered_domains_provider_resource_id_key", "provider,resource_id")
}

func TestMigrateTo171_FinalizesCSPTenantColumns(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 168)
	seedCSPDiscoveredDomainRows(t, pool)

	schematest.MigrateTo(t, pool, 171)

	assertCSPTenantRows(t, pool, 2, 2)
	assertTenantUUIDColumn(t, pool, "csp_discovered_domain_snapshots", true, true)
	assertTenantUUIDColumn(t, pool, "csp_discovered_domains", true, true)
	assertConstraintMissing(t, pool, "csp_discovered_domain_snapshots", "csp_discovered_domain_snapshots_tenant_uuid_not_null")
	assertConstraintMissing(t, pool, "csp_discovered_domains", "csp_discovered_domains_tenant_uuid_not_null")
	assertUniqueConstraintColumns(t, pool, "csp_discovered_domains", "csp_discovered_domains_tenant_provider_resource_id_key", "tenant_uuid,provider,resource_id")
	assertUniqueConstraintColumns(t, pool, "csp_discovered_domains", "csp_discovered_domains_provider_resource_id_key", "provider,resource_id")
}

func TestMigrateTo172_DownRestoresCSPTenantlessSchema(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 168)
	seedCSPDiscoveredDomainRows(t, pool)
	schematest.MigrateTo(t, pool, 172)

	schematest.MigrateTo(t, pool, 168)

	assertCSPTenantColumnsMissing(t, pool)
	assertIndexMissing(t, pool, "idx_csp_discovered_domain_snapshots_tenant_time")
	assertIndexMissing(t, pool, "idx_csp_discovered_domains_tenant_active")
	assertIndexMissing(t, pool, "idx_csp_discovered_domains_tenant_available")
	assertIndexMissing(t, pool, "csp_discovered_domains_tenant_provider_resource_id_key")
	assertConstraintMissing(t, pool, "csp_discovered_domains", "csp_discovered_domains_tenant_provider_resource_id_key")
	assertUniqueConstraintColumns(t, pool, "csp_discovered_domains", "csp_discovered_domains_provider_resource_id_key", "provider,resource_id")
}

func TestMigrateTo176_DropsLegacyTenantBlindUniqueness(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 168)
	seedCSPDiscoveredDomainRows(t, pool)

	schematest.MigrateTo(t, pool, 176)

	assertUniqueConstraintColumns(t, pool, "csp_discovered_domains", "csp_discovered_domains_tenant_provider_resource_id_key", "tenant_uuid,provider,resource_id")
	assertConstraintMissing(t, pool, "csp_discovered_domains", "csp_discovered_domains_provider_resource_id_key")
}

func TestMigrateTo176_DownRestoresLegacyUniquenessWhenNoDuplicatesExist(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 168)
	seedCSPDiscoveredDomainRows(t, pool)
	schematest.MigrateTo(t, pool, 176)

	schematest.MigrateTo(t, pool, 175)

	assertUniqueConstraintColumns(t, pool, "csp_discovered_domains", "csp_discovered_domains_tenant_provider_resource_id_key", "tenant_uuid,provider,resource_id")
	assertUniqueConstraintColumns(t, pool, "csp_discovered_domains", "csp_discovered_domains_provider_resource_id_key", "provider,resource_id")
}

func TestMigrateTo176_DownNoopsWithCrossTenantDuplicates(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 168)
	seedCSPDiscoveredDomainRows(t, pool)
	schematest.MigrateTo(t, pool, 176)
	_, err := pool.Exec(t.Context(), `
		INSERT INTO csp_discovered_domains (
			tenant_uuid, provider, resource_id, host_count, in_use_count, health_status
		) VALUES (
			@tenant_uuid, 'oci', 'domain-1', 6, 0, 'HEALTHY'
		)
	`, pgx.NamedArgs{"tenant_uuid": "00000000-0000-0000-0000-000000000002"})
	if err != nil {
		t.Fatalf("insert cross-tenant CSP discovered domain duplicate: %v", err)
	}

	schematest.MigrateTo(t, pool, 175)

	assertUniqueConstraintColumns(t, pool, "csp_discovered_domains", "csp_discovered_domains_tenant_provider_resource_id_key", "tenant_uuid,provider,resource_id")
	assertConstraintMissing(t, pool, "csp_discovered_domains", "csp_discovered_domains_provider_resource_id_key")

	var rows int
	if err := pool.QueryRow(t.Context(), `
		SELECT COUNT(*)
		FROM csp_discovered_domains
		WHERE provider = 'oci'
		  AND resource_id = 'domain-1'
	`).Scan(&rows); err != nil {
		t.Fatalf("count cross-tenant CSP discovered domain duplicates: %v", err)
	}
	if rows != 2 {
		t.Fatalf("cross-tenant CSP discovered domain duplicates = %d, want 2", rows)
	}
}

func seedCSPDiscoveredDomainRows(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	_, err := pool.Exec(t.Context(), `
		INSERT INTO csp_discovered_domain_snapshots (
			provider, account_id, total_domains, available_domains, in_use_domains
		) VALUES
			('oci', 'tenancy-1', 3, 2, 1),
			('gcp', 'project-1', 4, 1, 3);

		INSERT INTO csp_discovered_domains (
			provider, resource_id, host_count, in_use_count, health_status
		) VALUES
			('oci', 'domain-1', 4, 1, 'HEALTHY'),
			('gcp', 'domain-2', 8, 0, 'UNKNOWN');
	`)
	if err != nil {
		t.Fatalf("seed CSP discovered domain rows: %v", err)
	}
}

func insertCSPDiscoveredDomainRowsWithoutTenant(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	_, err := pool.Exec(t.Context(), `
		INSERT INTO csp_discovered_domain_snapshots (
			provider, account_id, total_domains, available_domains, in_use_domains
		) VALUES (
			'aws', 'account-1', 2, 2, 0
		);

		INSERT INTO csp_discovered_domains (
			provider, resource_id, host_count, in_use_count, health_status
		) VALUES (
			'aws', 'domain-3', 2, 0, 'HEALTHY'
		);
	`)
	if err != nil {
		t.Fatalf("insert CSP discovered domain rows without tenant_uuid: %v", err)
	}
}

func assertCSPTenantRows(t *testing.T, pool *pgxpool.Pool, wantSnapshots, wantDomains int) {
	t.Helper()
	var snapshotRows int
	if err := pool.QueryRow(t.Context(), `
		SELECT COUNT(*)
		FROM csp_discovered_domain_snapshots
		WHERE tenant_uuid = @tenant_uuid
	`, pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID.String()}).Scan(&snapshotRows); err != nil {
		t.Fatalf("count CSP discovered domain snapshot tenant rows: %v", err)
	}
	if snapshotRows != wantSnapshots {
		t.Fatalf("CSP discovered domain snapshot tenant rows = %d, want %d", snapshotRows, wantSnapshots)
	}

	var domainRows int
	if err := pool.QueryRow(t.Context(), `
		SELECT COUNT(*)
		FROM csp_discovered_domains
		WHERE tenant_uuid = @tenant_uuid
	`, pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID.String()}).Scan(&domainRows); err != nil {
		t.Fatalf("count CSP discovered domain tenant rows: %v", err)
	}
	if domainRows != wantDomains {
		t.Fatalf("CSP discovered domain tenant rows = %d, want %d", domainRows, wantDomains)
	}
}

func assertCSPTenantCheckNotValid(t *testing.T, pool *pgxpool.Pool, tableName, constraintName string) {
	t.Helper()
	exists, validated := schematest.QueryConstraint(t, pool, tableName, constraintName)
	if !exists {
		t.Fatalf("%s missing", constraintName)
	}
	if validated {
		t.Fatalf("%s convalidated = true, want false", constraintName)
	}
}

func assertCSPExplicitNullTenantRejected(t *testing.T, pool *pgxpool.Pool, sql, constraintName string) {
	t.Helper()
	_, err := pool.Exec(t.Context(), sql)
	if err == nil {
		t.Fatalf("inserted explicit NULL tenant_uuid, want %s failure", constraintName)
	}
	if !strings.Contains(err.Error(), constraintName) {
		t.Fatalf("explicit NULL tenant_uuid failed with %v, want %s failure", err, constraintName)
	}
}

func assertCSPTenantIndexValid(t *testing.T, pool *pgxpool.Pool, indexName string) {
	t.Helper()
	var valid bool
	if err := pool.QueryRow(t.Context(), `
		SELECT COALESCE((
			SELECT i.indisvalid
			FROM pg_index i
			JOIN pg_class c ON c.oid = i.indexrelid
			WHERE c.relname = @index_name
		), false)
	`, pgx.NamedArgs{"index_name": indexName}).Scan(&valid); err != nil {
		t.Fatalf("query %s index validity: %v", indexName, err)
	}
	if !valid {
		t.Fatalf("%s valid = false, want true", indexName)
	}
}

func assertCSPTenantColumnsMissing(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	var columns int
	if err := pool.QueryRow(t.Context(), `
		SELECT COUNT(*)
		FROM pg_attribute
		WHERE attrelid IN (
			'csp_discovered_domain_snapshots'::regclass,
			'csp_discovered_domains'::regclass
		)
		  AND attname = 'tenant_uuid'
		  AND NOT attisdropped
	`).Scan(&columns); err != nil {
		t.Fatalf("query CSP tenant_uuid columns: %v", err)
	}
	if columns != 0 {
		t.Fatalf("CSP tenant_uuid column count = %d, want 0", columns)
	}
}
