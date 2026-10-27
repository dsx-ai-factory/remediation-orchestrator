// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

var errPipelineNotificationNotFound = errors.New("pipeline notification not found")

type pipelineNotificationStore interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, optionsAndArgs ...any) (pgx.Rows, error)
}

// pipelineNotificationState is the latest state for one stable notification
// key. It is a projection rather than an event log: state changes replace the
// prior payload while preserving when the condition last changed.
type pipelineNotificationState struct {
	Channel         string     `db:"channel" json:"channel"`
	Status          string     `db:"status" json:"status"`
	ScriptName      string     `db:"script_name" json:"script_name"`
	EntrypointName  string     `db:"entrypoint_name" json:"entrypoint_name"`
	NotificationKey string     `db:"notification_key" json:"notification_key"`
	PipelineRunID   int64      `db:"pipeline_run_id" json:"pipeline_run_id"`
	Phase           string     `db:"phase" json:"phase"`
	TestName        string     `db:"test_name" json:"test_name"`
	NodeHostnames   []string   `db:"node_hostnames" json:"node_hostnames"`
	Reason          string     `db:"reason" json:"reason"`
	Action          string     `db:"action" json:"action"`
	WorkflowID      string     `db:"workflow_id" json:"workflow_id"`
	DomainName      string     `db:"domain_name" json:"domain_name"`
	RackName        string     `db:"rack_name" json:"rack_name"`
	Active          bool       `db:"active" json:"active"`
	StateChangedAt  time.Time  `db:"state_changed_at" json:"state_changed_at"`
	DismissedAt     *time.Time `db:"dismissed_at" json:"dismissed_at,omitempty"`
	DismissedBy     *string    `db:"dismissed_by" json:"dismissed_by,omitempty"`
	ClearedAt       *time.Time `db:"cleared_at" json:"cleared_at,omitempty"`
}

type pipelineNotificationIdentity struct {
	Channel         string `json:"channel"`
	ScriptName      string `json:"script_name"`
	EntrypointName  string `json:"entrypoint_name"`
	NotificationKey string `json:"notification_key"`
}

func (notification *pipelineNotificationState) identity() pipelineNotificationIdentity {
	return pipelineNotificationIdentity{
		Channel:         notification.Channel,
		ScriptName:      notification.ScriptName,
		EntrypointName:  notification.EntrypointName,
		NotificationKey: notification.NotificationKey,
	}
}

func getPipelineNotificationsByTopologyScope(ctx context.Context, db pipelineNotificationStore, scope pipeline.PipelineScope, domainName, rackName string) ([]*pipelineNotificationState, error) {
	scopeDescription := fmt.Sprintf("domain %q", domainName)
	if rackName != "" {
		scopeDescription = fmt.Sprintf("rack %q in domain %q", rackName, domainName)
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := db.Query(ctx, `
		SELECT channel, status, script_name, entrypoint_name, notification_key,
			pipeline_run_id, phase, test_name, node_hostnames, reason, action,
			workflow_id, domain_name, rack_name,
			cleared_at IS NULL AS active,
			state_changed_at, dismissed_at, dismissed_by, cleared_at
		FROM screentest_pipeline_notification_state
		WHERE tenant_uuid = @tenant_uuid
			AND script_name = @script_name
			AND entrypoint_name = @entrypoint_name
			AND domain_name = @domain_name
			AND rack_name = @rack_name
		ORDER BY GREATEST(
			state_changed_at,
			COALESCE(dismissed_at, state_changed_at),
			COALESCE(cleared_at, state_changed_at)
		) DESC`,
		pgx.NamedArgs{
			"tenant_uuid":     tenantUUID,
			"script_name":     scope.ScriptName,
			"entrypoint_name": scope.EntrypointName,
			"domain_name":     domainName,
			"rack_name":       rackName,
		})
	if err != nil {
		return nil, fmt.Errorf("query pipeline notifications for %s: %w", scopeDescription, err)
	}
	notifications, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[pipelineNotificationState])
	if err != nil {
		return nil, fmt.Errorf("collect pipeline notifications for %s: %w", scopeDescription, err)
	}
	return notifications, nil
}

// getRaisedPipelineNotifications returns the channel's not-yet-cleared
// notification state for one pipeline scope, in key order so workflow readers
// see a deterministic list. Dismissed rows stay in: a dismissal mutes the
// message, the condition still stands until its clear
func getRaisedPipelineNotifications(ctx context.Context, db pipelineNotificationStore, channel, scriptName, entrypointName string) ([]*pipelineNotificationState, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := db.Query(ctx, `
		SELECT channel, status, script_name, entrypoint_name, notification_key,
			pipeline_run_id, phase, test_name, node_hostnames, reason, action,
			workflow_id, domain_name, rack_name,
			cleared_at IS NULL AS active,
			state_changed_at, dismissed_at, dismissed_by, cleared_at
		FROM screentest_pipeline_notification_state
		WHERE tenant_uuid = @tenant_uuid
			AND channel = @channel
			AND script_name = @script_name
			AND entrypoint_name = @entrypoint_name
			AND cleared_at IS NULL
		ORDER BY notification_key`,
		pgx.NamedArgs{
			"tenant_uuid":     tenantUUID,
			"channel":         channel,
			"script_name":     scriptName,
			"entrypoint_name": entrypointName,
		})
	if err != nil {
		return nil, fmt.Errorf("query raised pipeline notifications for %s/%s: %w", scriptName, entrypointName, err)
	}
	notifications, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[pipelineNotificationState])
	if err != nil {
		return nil, fmt.Errorf("collect raised pipeline notifications for %s/%s: %w", scriptName, entrypointName, err)
	}
	return notifications, nil
}

type pipelineNotificationSummary struct {
	DomainActions int
	RackActions   int
}

func (s pipelineNotificationSummary) totalOpen() int {
	return s.DomainActions + s.RackActions
}

func getActivePipelineNotificationSummariesByDomains(ctx context.Context, db pipelineNotificationStore, scope pipeline.PipelineScope, rackNamesByDomain map[string][]string) (map[string]pipelineNotificationSummary, error) {
	counts := make(map[string]pipelineNotificationSummary, len(rackNamesByDomain))
	if len(rackNamesByDomain) == 0 {
		return counts, nil
	}
	domainNames := make([]string, 0, len(rackNamesByDomain))
	var rackDomains, rackNames []string
	for domain, racks := range rackNamesByDomain {
		domainNames = append(domainNames, domain)
		for _, rack := range racks {
			rackDomains = append(rackDomains, domain)
			rackNames = append(rackNames, rack)
		}
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	// Rack counts must be reachable through the current topology's rack table.
	// Match pairs so a rack in another domain cannot admit an orphan notice.
	rows, err := db.Query(ctx, `
		SELECT domain_name,
			COUNT(*) FILTER (WHERE rack_name = '') AS domain_actions,
			COUNT(*) FILTER (WHERE rack_name <> '') AS rack_actions
		FROM screentest_pipeline_notification_state
		WHERE tenant_uuid = @tenant_uuid
			AND script_name = @script_name
			AND entrypoint_name = @entrypoint_name
			AND domain_name = ANY(@domain_names)
			AND (rack_name = '' OR (domain_name, rack_name) IN (
				SELECT * FROM unnest(@rack_domains::text[], @rack_names::text[])
			))
			AND cleared_at IS NULL
			AND dismissed_at IS NULL
		GROUP BY domain_name`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID, "domain_names": domainNames,
			"rack_domains": rackDomains, "rack_names": rackNames,
			"script_name": scope.ScriptName, "entrypoint_name": scope.EntrypointName,
		})
	if err != nil {
		return nil, fmt.Errorf("query active pipeline notification counts: %w", err)
	}
	type domainSummaryRow struct {
		DomainName    string `db:"domain_name"`
		DomainActions int    `db:"domain_actions"`
		RackActions   int    `db:"rack_actions"`
	}
	summaries, err := pgx.CollectRows(rows, pgx.RowToStructByName[domainSummaryRow])
	if err != nil {
		return nil, fmt.Errorf("collect active pipeline notification summaries: %w", err)
	}
	for _, summary := range summaries {
		counts[summary.DomainName] = pipelineNotificationSummary{
			DomainActions: summary.DomainActions,
			RackActions:   summary.RackActions,
		}
	}
	return counts, nil
}

func getActivePipelineNotificationCountsByRacks(ctx context.Context, db pipelineNotificationStore, scope pipeline.PipelineScope, domainName string, rackNames []string) (map[string]int, error) {
	counts := make(map[string]int, len(rackNames))
	if len(rackNames) == 0 {
		return counts, nil
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := db.Query(ctx, `
		SELECT rack_name, COUNT(*)
		FROM screentest_pipeline_notification_state
		WHERE tenant_uuid = @tenant_uuid
			AND script_name = @script_name
			AND entrypoint_name = @entrypoint_name
			AND domain_name = @domain_name
			AND rack_name = ANY(@rack_names)
			AND rack_name <> ''
			AND cleared_at IS NULL
			AND dismissed_at IS NULL
		GROUP BY rack_name`,
		pgx.NamedArgs{
			"tenant_uuid":     tenantUUID,
			"domain_name":     domainName,
			"rack_names":      rackNames,
			"script_name":     scope.ScriptName,
			"entrypoint_name": scope.EntrypointName,
		})
	if err != nil {
		return nil, fmt.Errorf("query active pipeline notification counts for racks in domain %q: %w", domainName, err)
	}
	defer rows.Close()
	for rows.Next() {
		var rackName string
		var count int
		if err := rows.Scan(&rackName, &count); err != nil {
			return nil, fmt.Errorf("scan active pipeline notification count for rack: %w", err)
		}
		counts[rackName] = count
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate active pipeline notification counts for racks: %w", err)
	}
	return counts, nil
}

func dismissPipelineNotification(
	ctx context.Context,
	db pipelineNotificationStore,
	identity pipelineNotificationIdentity,
	dismissedBy string,
) error {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	result, err := db.Exec(ctx, `
		UPDATE screentest_pipeline_notification_state
		SET dismissed_at = COALESCE(dismissed_at, NOW()),
			dismissed_by = COALESCE(dismissed_by, @dismissed_by),
			updated_at = NOW()
		WHERE tenant_uuid = @tenant_uuid
			AND channel = @channel
			AND script_name = @script_name
			AND entrypoint_name = @entrypoint_name
			AND notification_key = @notification_key
			AND cleared_at IS NULL`,
		pgx.NamedArgs{
			"tenant_uuid":      tenantUUID,
			"channel":          identity.Channel,
			"script_name":      identity.ScriptName,
			"entrypoint_name":  identity.EntrypointName,
			"notification_key": identity.NotificationKey,
			"dismissed_by":     dismissedBy,
		})
	if err != nil {
		return fmt.Errorf("dismiss pipeline notification %q: %w", identity.NotificationKey, err)
	}
	if result.RowsAffected() == 0 {
		return errPipelineNotificationNotFound
	}
	return nil
}

func reopenPipelineNotification(ctx context.Context, db pipelineNotificationStore, identity pipelineNotificationIdentity) error {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	result, err := db.Exec(ctx, `
		UPDATE screentest_pipeline_notification_state
		SET dismissed_at = NULL,
			dismissed_by = NULL,
			state_changed_at = NOW(),
			updated_at = NOW()
		WHERE tenant_uuid = @tenant_uuid
			AND channel = @channel
			AND script_name = @script_name
			AND entrypoint_name = @entrypoint_name
			AND notification_key = @notification_key
			AND dismissed_at IS NOT NULL
			AND cleared_at IS NULL`,
		pgx.NamedArgs{
			"tenant_uuid":      tenantUUID,
			"channel":          identity.Channel,
			"script_name":      identity.ScriptName,
			"entrypoint_name":  identity.EntrypointName,
			"notification_key": identity.NotificationKey,
		})
	if err != nil {
		return fmt.Errorf("reopen pipeline notification %q: %w", identity.NotificationKey, err)
	}
	if result.RowsAffected() == 0 {
		return errPipelineNotificationNotFound
	}
	return nil
}
