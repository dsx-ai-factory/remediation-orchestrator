// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package domainnotes stores the shared, editable free-text note that the
// Screen Test Domains Summary page keeps against each topology domain. A note is
// keyed on (tenant_uuid, domain_name) and overwritten in place; there is one
// note per domain, visible to and editable by the whole tenant.
package domainnotes

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// pgConn is satisfied by *pgx.Conn, *pgxpool.Pool or pgx.Tx.
type pgConn interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, optionsAndArgs ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, optionsAndArgs ...any) pgx.Row
}

// DomainNote is the single shared note for one screen-test domain.
type DomainNote struct {
	DomainName string    `db:"domain_name" json:"domain"`
	Note       string    `db:"note" json:"note"`
	UpdatedBy  string    `db:"updated_by" json:"updated_by"`
	UpdatedAt  time.Time `db:"updated_at" json:"updated_at"`
}

// GetForDomains returns the notes for the given domains keyed by domain name.
// Domains without a note are absent from the map.
func GetForDomains(ctx context.Context, db pgConn, domainNames []string) (map[string]*DomainNote, error) {
	if len(domainNames) == 0 {
		return map[string]*DomainNote{}, nil
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := db.Query(ctx, `
		SELECT domain_name, note, updated_by, updated_at
		FROM screentest_domains_notes
		WHERE tenant_uuid = @tenant_uuid AND domain_name = ANY(@domain_names)`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "domain_names": domainNames})
	if err != nil {
		return nil, fmt.Errorf("failed to query domain notes: %w", err)
	}
	notes, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[DomainNote])
	if err != nil {
		return nil, fmt.Errorf("failed to collect domain notes: %w", err)
	}
	byDomain := make(map[string]*DomainNote, len(notes))
	for _, n := range notes {
		byDomain[n.DomainName] = n
	}
	return byDomain, nil
}

// Upsert writes the shared note for a domain, overwriting any existing text and
// recording who last edited it.
func Upsert(ctx context.Context, db pgConn, domainName, note, updatedBy string) error {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	if _, err := db.Exec(ctx, `
		INSERT INTO screentest_domains_notes (tenant_uuid, domain_name, note, updated_by)
		VALUES (@tenant_uuid, @domain_name, @note, @updated_by)
		ON CONFLICT (tenant_uuid, domain_name) DO UPDATE SET
			note       = EXCLUDED.note,
			updated_by = EXCLUDED.updated_by,
			updated_at = now()`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"domain_name": domainName,
			"note":        note,
			"updated_by":  updatedBy,
		}); err != nil {
		return fmt.Errorf("failed to upsert domain note for %q: %w", domainName, err)
	}
	return nil
}

// Delete removes a domain's note. Deleting a domain that has no note is a no-op.
func Delete(ctx context.Context, db pgConn, domainName string) error {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	if _, err := db.Exec(ctx, `
		DELETE FROM screentest_domains_notes
		WHERE tenant_uuid = @tenant_uuid AND domain_name = @domain_name`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "domain_name": domainName}); err != nil {
		return fmt.Errorf("failed to delete domain note for %q: %w", domainName, err)
	}
	return nil
}
