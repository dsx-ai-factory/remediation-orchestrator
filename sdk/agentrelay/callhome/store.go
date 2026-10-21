// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package callhome

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrSessionNotFound lets routing distinguish an unavailable Agent from a
// storage failure without parsing database-specific errors.
var ErrSessionNotFound = errors.New("agent session not found")

// SessionLease identifies the Remediation Orchestrator replica that currently owns an Agent
// stream. The stream itself remains only in that replica's memory.
type SessionLease struct {
	TenantUUID        uuid.UUID `db:"tenant_uuid"`
	SiteID            string    `db:"site_id"`
	AgentInstanceID   string    `db:"agent_instance_id"`
	SessionID         uuid.UUID `db:"session_id"`
	OwnerReplica      string    `db:"owner_replica"`
	SessionGeneration int64     `db:"session_generation"`
	LeaseExpiresAt    time.Time `db:"lease_expires_at"`
	ConnectedAt       time.Time `db:"connected_at"`
}

// ClaimSessionParams groups the authenticated identity and ownership token that
// must be committed atomically when a stream is accepted.
type ClaimSessionParams struct {
	TenantUUID      uuid.UUID
	SiteID          string
	AgentInstanceID string
	SessionID       uuid.UUID
	OwnerReplica    string
	LeaseDuration   time.Duration
}

// PGSessionStore persists only routing ownership because a live gRPC stream is
// meaningful solely inside the replica that accepted it.
type PGSessionStore struct {
	pool *pgxpool.Pool
}

// NewPGSessionStore leaves pool lifetime with the caller so the store follows
// Remediation Orchestrator's existing database shutdown ordering.
func NewPGSessionStore(pool *pgxpool.Pool) *PGSessionStore {
	return &PGSessionStore{pool: pool}
}

// Claim atomically makes the new stream the owner of a tenant's site. Replacing
// an existing owner increments the generation so stale streams cannot renew it.
func (s *PGSessionStore) Claim(ctx context.Context, params ClaimSessionParams) (SessionLease, error) {
	rows, err := s.pool.Query(ctx, `
		INSERT INTO maestro_agent_sessions (
			tenant_uuid,
			site_id,
			agent_instance_id,
			session_id,
			owner_replica,
			session_generation,
			lease_expires_at
		) VALUES (
			@tenant_uuid,
			@site_id,
			@agent_instance_id,
			@session_id,
			@owner_replica,
			1,
			NOW() + make_interval(secs => @lease_seconds)
		)
		ON CONFLICT (tenant_uuid, site_id) DO UPDATE SET
			agent_instance_id = EXCLUDED.agent_instance_id,
			session_id = EXCLUDED.session_id,
			owner_replica = EXCLUDED.owner_replica,
			session_generation = maestro_agent_sessions.session_generation + 1,
			lease_expires_at = EXCLUDED.lease_expires_at,
			connected_at = NOW(),
			updated_at = NOW()
		RETURNING
			tenant_uuid,
			site_id,
			agent_instance_id,
			session_id,
			owner_replica,
			session_generation,
			lease_expires_at,
			connected_at
	`, pgx.NamedArgs{
		"tenant_uuid":       params.TenantUUID,
		"site_id":           params.SiteID,
		"agent_instance_id": params.AgentInstanceID,
		"session_id":        params.SessionID,
		"owner_replica":     params.OwnerReplica,
		"lease_seconds":     params.LeaseDuration.Seconds(),
	})
	if err != nil {
		return SessionLease{}, fmt.Errorf("claim agent session: %w", err)
	}
	lease, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[SessionLease])
	if err != nil {
		return SessionLease{}, fmt.Errorf("read claimed agent session: %w", err)
	}
	return lease, nil
}

// Renew extends a lease only while the caller still owns its current session.
func (s *PGSessionStore) Renew(
	ctx context.Context,
	tenantUUID uuid.UUID,
	siteID string,
	sessionID uuid.UUID,
	ownerReplica string,
	leaseDuration time.Duration,
) (time.Time, error) {
	rows, err := s.pool.Query(ctx, `
		UPDATE maestro_agent_sessions
		SET
			lease_expires_at = NOW() + make_interval(secs => @lease_seconds),
			updated_at = NOW()
		WHERE tenant_uuid = @tenant_uuid
		  AND site_id = @site_id
		  AND session_id = @session_id
		  AND owner_replica = @owner_replica
		  AND lease_expires_at > NOW()
		RETURNING lease_expires_at
	`, pgx.NamedArgs{
		"tenant_uuid":   tenantUUID,
		"site_id":       siteID,
		"session_id":    sessionID,
		"owner_replica": ownerReplica,
		"lease_seconds": leaseDuration.Seconds(),
	})
	if err != nil {
		return time.Time{}, fmt.Errorf("renew agent session: %w", err)
	}
	expiresAt, err := pgx.CollectExactlyOneRow(rows, pgx.RowTo[time.Time])
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, ErrSessionNotFound
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("read renewed agent session: %w", err)
	}
	return expiresAt, nil
}

// Release expires a lease only if it still belongs to the disconnecting stream.
func (s *PGSessionStore) Release(
	ctx context.Context,
	tenantUUID uuid.UUID,
	siteID string,
	sessionID uuid.UUID,
	ownerReplica string,
) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE maestro_agent_sessions
		SET
			lease_expires_at = NOW(),
			updated_at = NOW()
		WHERE tenant_uuid = @tenant_uuid
		  AND site_id = @site_id
		  AND session_id = @session_id
		  AND owner_replica = @owner_replica
	`, pgx.NamedArgs{
		"tenant_uuid":   tenantUUID,
		"site_id":       siteID,
		"session_id":    sessionID,
		"owner_replica": ownerReplica,
	})
	if err != nil {
		return fmt.Errorf("release agent session: %w", err)
	}
	return nil
}

// Lookup excludes expired leases so routing cannot select a replica after its
// Agent stopped renewing the session.
func (s *PGSessionStore) Lookup(ctx context.Context, tenantUUID uuid.UUID, siteID string) (SessionLease, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT
			tenant_uuid,
			site_id,
			agent_instance_id,
			session_id,
			owner_replica,
			session_generation,
			lease_expires_at,
			connected_at
		FROM maestro_agent_sessions
		WHERE tenant_uuid = @tenant_uuid
		  AND site_id = @site_id
		  AND lease_expires_at > NOW()
	`, pgx.NamedArgs{
		"tenant_uuid": tenantUUID,
		"site_id":     siteID,
	})
	if err != nil {
		return SessionLease{}, fmt.Errorf("look up agent session: %w", err)
	}
	lease, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[SessionLease])
	if errors.Is(err, pgx.ErrNoRows) {
		return SessionLease{}, ErrSessionNotFound
	}
	if err != nil {
		return SessionLease{}, fmt.Errorf("read agent session: %w", err)
	}
	return lease, nil
}
