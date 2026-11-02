// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package claim

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

type durableClaimArgs struct {
	Identity    string
	Pool        string
	IncidentKey string
	Policy      claimPolicy
}

type claimOwner struct {
	WorkflowID string
	RunID      string
}

type claimPolicy struct {
	MaxAttempts   int
	AttemptWindow time.Duration
	Cooldown      time.Duration
}

type claimDecision string

const (
	claimAcquired          claimDecision = "acquired"
	claimBusy              claimDecision = "busy"
	claimCoolingDown       claimDecision = "cooldown"
	claimAttemptsExhausted claimDecision = "attempts_exhausted"
)

var (
	errClaimInvalid          = errors.New("invalid durable claim")
	errClaimOwnerMismatch    = errors.New("durable claim completion requires the current owner and incident")
	errClaimIdentityMismatch = errors.New("durable claim identity mismatch")
)

type claimStore struct {
	pool *pgxpool.Pool
}

func validateClaim(args durableClaimArgs, owner claimOwner, policy claimPolicy) error {
	if strings.TrimSpace(args.Identity) == "" || strings.TrimSpace(args.Pool) == "" || strings.TrimSpace(args.IncidentKey) == "" {
		return fmt.Errorf("%w: identity, pool, and incident key are required", errClaimInvalid)
	}
	if args.Identity != strings.TrimSpace(args.Identity) || args.Pool != strings.TrimSpace(args.Pool) || args.IncidentKey != strings.TrimSpace(args.IncidentKey) {
		return fmt.Errorf("%w: identifiers must not contain surrounding whitespace", errClaimInvalid)
	}
	if owner.WorkflowID == "" || owner.RunID == "" {
		return fmt.Errorf("%w: Temporal workflow ID and run ID are required", errClaimInvalid)
	}
	if policy.MaxAttempts <= 0 || policy.AttemptWindow < time.Microsecond || policy.Cooldown < time.Microsecond {
		return fmt.Errorf("%w: policy requires positive attempts, window, and cooldown", errClaimInvalid)
	}
	return nil
}

func (s *claimStore) tryAcquire(ctx context.Context, args upToArgs, owner claimOwner) (claimDecision, error) {
	if s.pool == nil {
		return "", errors.New("durable claim database is unavailable")
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("begin durable claim transaction: %w", err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(@lock)", pgx.NamedArgs{"lock": hashPoolName(tenantUUID.String() + "/" + args.Pool)}); err != nil {
		return "", fmt.Errorf("lock claim pool: %w", err)
	}
	if args.Durable == nil {
		return s.acquireCounter(ctx, tx, tenantUUID, args, owner)
	}
	claim := *args.Durable
	policy := claim.Policy
	claim.Pool = args.Pool
	if args.Limit != 1 {
		return "", fmt.Errorf("%w: durable claims require limit=1", errClaimInvalid)
	}
	if err = validateClaim(claim, owner, policy); err != nil {
		return "", err
	}
	rows, err := tx.Query(ctx, "SELECT count(*) FROM allocations WHERE tenant_uuid = @tenant AND pool_name = @pool", pgx.NamedArgs{"tenant": tenantUUID, "pool": args.Pool})
	if err != nil {
		return "", fmt.Errorf("count pool allocations: %w", err)
	}
	count, err := pgx.CollectExactlyOneRow(rows, pgx.RowTo[int])
	if err != nil {
		return "", fmt.Errorf("read pool allocations: %w", err)
	}
	if count > 0 {
		return claimBusy, nil
	}
	argsClaim := claim

	inserted, err := tx.Exec(ctx, `
		INSERT INTO durable_claims (
			tenant_uuid, pool_name, identity, workflow_id, run_id, incident_key,
			attempts, attempt_window_started_at, max_attempts, attempt_window_us, cooldown_us
		) VALUES (
			@tenant, @pool, @identity, @workflow, @run, @incident,
			1, clock_timestamp(), @max_attempts, @window_us, @cooldown_us
		) ON CONFLICT (tenant_uuid, pool_name) DO NOTHING`, pgx.NamedArgs{
		"tenant": tenantUUID, "pool": args.Pool, "identity": argsClaim.Identity,
		"workflow": owner.WorkflowID, "run": owner.RunID, "incident": argsClaim.IncidentKey,
		"max_attempts": policy.MaxAttempts, "window_us": policy.AttemptWindow.Microseconds(),
		"cooldown_us": policy.Cooldown.Microseconds(),
	})
	if err != nil {
		return "", fmt.Errorf("insert durable claim: %w", err)
	}
	if inserted.RowsAffected() == 1 {
		err = tx.Commit(ctx)
		if err != nil {
			return "", fmt.Errorf("commit durable claim: %w", err)
		}
		return claimAcquired, nil
	}

	var now, windowStarted time.Time
	var cooldownUntil sql.NullTime
	var identity, workflowID, runID, incidentKey string
	var attempts, maxAttempts int
	var windowUS, cooldownUS int64
	rows, err = tx.Query(ctx, `
		SELECT clock_timestamp(), identity, workflow_id, run_id, incident_key,
			attempts, attempt_window_started_at, max_attempts, attempt_window_us,
			cooldown_us, cooldown_until
		FROM durable_claims
		WHERE tenant_uuid = @tenant AND pool_name = @pool FOR UPDATE`, pgx.NamedArgs{"tenant": tenantUUID, "pool": args.Pool})
	if err != nil {
		return "", fmt.Errorf("query durable claim: %w", err)
	}
	_, err = pgx.CollectExactlyOneRow(rows, func(row pgx.CollectableRow) (struct{}, error) {
		return struct{}{}, row.Scan(&now, &identity, &workflowID, &runID, &incidentKey,
			&attempts, &windowStarted, &maxAttempts, &windowUS, &cooldownUS, &cooldownUntil)
	})
	if err != nil {
		return "", fmt.Errorf("lock durable claim: %w", err)
	}
	if identity != argsClaim.Identity {
		return "", fmt.Errorf("%w: identity differs from the recorded resource identity", errClaimIdentityMismatch)
	}
	if policy.MaxAttempts != maxAttempts || policy.AttemptWindow.Microseconds() != windowUS || policy.Cooldown.Microseconds() != cooldownUS {
		return "", fmt.Errorf("%w: policy differs from the recorded pool policy", errClaimInvalid)
	}
	if workflowID == owner.WorkflowID && runID == owner.RunID {
		if incidentKey != argsClaim.IncidentKey {
			return "", fmt.Errorf("%w: current owner attempted a different incident", errClaimInvalid)
		}
		return claimAcquired, nil
	}
	if workflowID != "" {
		return claimBusy, nil
	}
	if cooldownUntil.Valid && now.Before(cooldownUntil.Time) {
		return claimCoolingDown, nil
	}

	// A fixed window preserves the already-reserved attempt budget across restarts.
	window := policy.AttemptWindow
	limit := policy.MaxAttempts
	cooldown := policy.Cooldown
	if !now.Before(windowStarted.Add(window)) {
		attempts = 0
		windowStarted = now
		window = policy.AttemptWindow
		limit = policy.MaxAttempts
		cooldown = policy.Cooldown
	}
	if attempts >= limit {
		return claimAttemptsExhausted, nil
	}
	_, err = tx.Exec(ctx, `
		UPDATE durable_claims
		SET workflow_id = @workflow, run_id = @run, incident_key = @incident,
			attempts = @attempts, attempt_window_started_at = @window_start,
			max_attempts = @max_attempts, attempt_window_us = @window_us,
			cooldown_us = @cooldown_us, updated_at = clock_timestamp()
		WHERE tenant_uuid = @tenant AND pool_name = @pool`, pgx.NamedArgs{
		"tenant": tenantUUID, "pool": args.Pool, "workflow": owner.WorkflowID, "run": owner.RunID,
		"incident": argsClaim.IncidentKey, "attempts": attempts + 1, "window_start": windowStarted,
		"max_attempts": limit, "window_us": window.Microseconds(), "cooldown_us": cooldown.Microseconds(),
	})
	if err != nil {
		return "", fmt.Errorf("update durable claim: %w", err)
	}
	err = tx.Commit(ctx)
	if err != nil {
		return "", fmt.Errorf("commit durable claim: %w", err)
	}
	return claimAcquired, nil
}

// Completion remains internal; scripts reach it only through verified recovery evidence.
func (s *claimStore) complete(ctx context.Context, args durableClaimArgs, owner claimOwner, validFrom, validUntil time.Time) error {
	if args.Pool == "" || args.Identity == "" || args.IncidentKey == "" ||
		owner.WorkflowID == "" || owner.RunID == "" || validFrom.IsZero() || !validUntil.After(validFrom) {
		return fmt.Errorf("%w: completion requires pool, identity, incident, workflow, and run IDs", errClaimInvalid)
	}
	if s.pool == nil {
		return errors.New("durable claim database is unavailable")
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin durable claim completion: %w", err)
	}
	defer tx.Rollback(ctx)
	var identity, workflowID, runID, incidentKey, completedWorkflowID, completedRunID, completedIncidentKey string
	var cooldownUS int64
	rows, err := tx.Query(ctx, `
		SELECT identity, workflow_id, run_id, incident_key,
			last_completed_workflow_id, last_completed_run_id, last_completed_incident_key, cooldown_us
		FROM durable_claims
		WHERE tenant_uuid = @tenant AND pool_name = @pool FOR UPDATE`, pgx.NamedArgs{"tenant": tenantUUID, "pool": args.Pool})
	if err != nil {
		return fmt.Errorf("query durable claim for completion: %w", err)
	}
	_, err = pgx.CollectExactlyOneRow(rows, func(row pgx.CollectableRow) (struct{}, error) {
		return struct{}{}, row.Scan(&identity, &workflowID, &runID, &incidentKey,
			&completedWorkflowID, &completedRunID, &completedIncidentKey, &cooldownUS)
	})
	if err != nil {
		return fmt.Errorf("lock durable claim for completion: %w", err)
	}
	if identity != args.Identity {
		return fmt.Errorf("%w: identity differs from the recorded resource identity", errClaimIdentityMismatch)
	}
	if workflowID == "" && completedWorkflowID == owner.WorkflowID && completedRunID == owner.RunID && completedIncidentKey == args.IncidentKey {
		return nil
	}
	if workflowID != owner.WorkflowID || runID != owner.RunID || incidentKey != args.IncidentKey {
		return errClaimOwnerMismatch
	}
	completed, err := tx.Exec(ctx, `
		UPDATE durable_claims
		SET workflow_id = '', run_id = '', incident_key = '',
			last_completed_workflow_id = @workflow, last_completed_run_id = @run,
			last_completed_incident_key = @incident,
			cooldown_until = clock_timestamp() + @cooldown_us * interval '1 microsecond', updated_at = clock_timestamp()
		WHERE tenant_uuid = @tenant AND pool_name = @pool AND clock_timestamp() >= @valid_from AND clock_timestamp() < @valid_until`, pgx.NamedArgs{
		"tenant": tenantUUID, "pool": args.Pool, "workflow": owner.WorkflowID, "run": owner.RunID, "incident": args.IncidentKey,
		"cooldown_us": cooldownUS, "valid_from": validFrom, "valid_until": validUntil,
	})
	if err != nil {
		return fmt.Errorf("complete durable claim: %w", err)
	}
	if completed.RowsAffected() != 1 {
		return fmt.Errorf("%w: recovery evidence expired before claim completion", errClaimInvalid)
	}
	err = tx.Commit(ctx)
	if err != nil {
		return fmt.Errorf("commit durable claim completion: %w", err)
	}
	return nil
}

// acquireCounter shares the transaction and pool lock with durable acquisitions.
func (s *claimStore) acquireCounter(ctx context.Context, tx pgx.Tx, tenantUUID uuid.UUID, args upToArgs, owner claimOwner) (claimDecision, error) {
	rows, err := tx.Query(ctx, `SELECT
  (SELECT count(*) FROM allocations WHERE tenant_uuid = @tenant AND pool_name = @pool),
  EXISTS (SELECT 1 FROM durable_claims WHERE tenant_uuid = @tenant AND pool_name = @pool AND (
    workflow_id <> '' OR cooldown_until > clock_timestamp() OR
    (attempts >= max_attempts AND attempt_window_started_at + attempt_window_us * interval '1 microsecond' > clock_timestamp())
  ))`, pgx.NamedArgs{"tenant": tenantUUID, "pool": args.Pool})
	if err != nil {
		return "", fmt.Errorf("count claim pool: %w", err)
	}
	var currentCount int
	var durableHold bool
	_, err = pgx.CollectExactlyOneRow(rows, func(row pgx.CollectableRow) (struct{}, error) {
		return struct{}{}, row.Scan(&currentCount, &durableHold)
	})
	if err != nil {
		return "", fmt.Errorf("read claim pool: %w", err)
	}
	// A durable reservation is exclusive even when a caller supplies a larger limit.
	if durableHold || currentCount >= args.Limit {
		return claimBusy, nil
	}
	_, err = tx.Exec(ctx, `INSERT INTO allocations (tenant_uuid, pool_name, workflow_id, run_id, count, created_at)
 VALUES (@tenant, @pool, @workflow, @run, 1, now())`, pgx.NamedArgs{"tenant": tenantUUID, "pool": args.Pool, "workflow": owner.WorkflowID, "run": owner.RunID})
	if err != nil {
		return "", fmt.Errorf("insert allocation: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("commit allocation: %w", err)
	}
	return claimAcquired, nil
}

func parseClaimPolicy(maxAttempts int, attemptWindow, cooldown string) (claimPolicy, error) {
	window, err := time.ParseDuration(attemptWindow)
	if err != nil {
		return claimPolicy{}, fmt.Errorf("attempt_window: %w", err)
	}
	delay, err := time.ParseDuration(cooldown)
	if err != nil {
		return claimPolicy{}, fmt.Errorf("cooldown: %w", err)
	}
	policy := claimPolicy{MaxAttempts: maxAttempts, AttemptWindow: window, Cooldown: delay}
	if maxAttempts <= 0 || window < time.Microsecond || delay < time.Microsecond {
		return claimPolicy{}, errors.New("durable policy requires positive attempts, window, and cooldown of at least one microsecond")
	}
	return policy, nil
}
