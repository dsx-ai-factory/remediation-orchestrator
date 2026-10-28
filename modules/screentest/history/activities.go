// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/log"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// DatacenterNodeIDResolver maps hostnames to their current datacenter_node_id.
// Unresolved hostnames are omitted from the returned map (not an error).
type DatacenterNodeIDResolver func(ctx context.Context, hostnames []string) (map[string]string, error)

// HistoryActivities contains the activities for recording screentest history
type HistoryActivities struct {
	pool     *pgxpool.Pool
	resolver DatacenterNodeIDResolver
}

// NewHistoryActivities creates a new HistoryActivities instance. The resolver is
// required for any hostname-bearing event write: if it fails, the event write errors
// out so the caller can retry or surface the failure. Pass a nil resolver only in
// tests that do not record hostname-bearing events.
func NewHistoryActivities(pool *pgxpool.Pool, resolver DatacenterNodeIDResolver) *HistoryActivities {
	return &HistoryActivities{
		pool:     pool,
		resolver: resolver,
	}
}

func (ha *HistoryActivities) resolveDatacenterNodeIDs(ctx context.Context, hostnames []string, logger log.Logger) (map[string]string, error) {
	if ha.resolver == nil || len(hostnames) == 0 {
		return nil, nil
	}
	resolved, err := ha.resolver(ctx, hostnames)
	if err != nil {
		if logger != nil {
			logger.Error("resolve datacenter_node_id failed", "error", err, "hostnames", hostnames)
		}
		return nil, fmt.Errorf("resolve datacenter_node_id: %w", err)
	}
	return resolved, nil
}

// RecordEventArgs contains the arguments for recording a screentest event
type RecordEventArgs struct {
	OrchestrationID int64
	PhaseNumber     *int
	PhaseName       *string
	GroupID         *string
	Hostname        *string
	TestKind        string
	EventType       EventType
	Tags            map[string]string
}

// RecordEventResult contains the result of recording an event
type RecordEventResult struct {
	Success bool
	ID      int64
}

// RecordEvent records a single screentest history event
func (ha *HistoryActivities) RecordEvent(ctx context.Context, args RecordEventArgs) (*RecordEventResult, error) {
	// Get workflow info if available
	var workflowID, runID string
	if activity.IsActivity(ctx) {
		info := activity.GetInfo(ctx)
		workflowID = info.WorkflowExecution.ID
		runID = info.WorkflowExecution.RunID
	}

	result, err := ha.RecordEventForWorkflow(ctx, RecordEventForWorkflowArgs{
		RecordEventArgs: args,
		WorkflowID:      workflowID,
		RunID:           runID,
	})
	if err != nil {
		return nil, err
	}
	return &result.RecordEventResult, nil
}

// RecordEventForWorkflowArgs contains the arguments for recording a screentest event for a specific workflow
type RecordEventForWorkflowArgs struct {
	RecordEventArgs
	WorkflowID string
	RunID      string
}

// RecordEventForWorkflowResult contains the result of recording a screentest event for a specific workflow
type RecordEventForWorkflowResult struct {
	RecordEventResult
}

// RecordEventForWorkflow records a single screentest history event for a specific workflow
func (ha *HistoryActivities) RecordEventForWorkflow(ctx context.Context, args RecordEventForWorkflowArgs) (*RecordEventForWorkflowResult, error) {
	// Try to get activity logger if in activity context
	var logger log.Logger
	if activity.IsActivity(ctx) {
		logger = activity.GetLogger(ctx)
	}

	record := &ScreenTestHistory{
		OccurredAt:      time.Now().UTC(),
		OrchestrationID: args.OrchestrationID,
		PhaseNumber:     args.PhaseNumber,
		PhaseName:       args.PhaseName,
		GroupID:         args.GroupID,
		Hostname:        args.Hostname,
		TestKind:        args.TestKind,
		EventType:       args.EventType,
		WorkflowID:      args.WorkflowID,
		RunID:           args.RunID,
		Tags:            args.Tags,
	}

	if args.Hostname != nil && *args.Hostname != "" {
		hostnameToDatacenterNodeIDsMap, err := ha.resolveDatacenterNodeIDs(ctx, []string{*args.Hostname}, logger)
		if err != nil {
			return nil, err
		}
		if id, ok := hostnameToDatacenterNodeIDsMap[*args.Hostname]; ok && id != "" {
			record.DatacenterNodeID = &id
		}
	}

	err := Insert(ctx, ha.pool, record)
	if err != nil {
		if logger != nil {
			logger.Error("Failed to record screentest event",
				"error", err,
				"orchestration_id", args.OrchestrationID,
				"event_type", args.EventType)
		}
		return nil, err
	}

	if logger != nil {
		logger.Debug("Recorded screentest event",
			"orchestration_id", args.OrchestrationID,
			"phase_number", args.PhaseNumber,
			"group_id", args.GroupID,
			"hostname", args.Hostname,
			"event_type", args.EventType)
	}

	return &RecordEventForWorkflowResult{
		RecordEventResult: RecordEventResult{
			Success: true,
			ID:      record.ID,
		},
	}, nil
}

// BatchRecordEventArgs contains arguments for recording multiple events
type BatchRecordEventArgs struct {
	Events []RecordEventArgs
}

// BatchRecordEvent records multiple screentest history events
// Automatically uses COPY protocol for large batches (>100 records) for optimal performance
func (ha *HistoryActivities) BatchRecordEvent(ctx context.Context, args BatchRecordEventArgs) (*RecordEventResult, error) {
	// Get workflow info if available
	var ctxWorkflowID, ctxRunID string
	if activity.IsActivity(ctx) {
		info := activity.GetInfo(ctx)
		ctxWorkflowID = info.WorkflowExecution.ID
		ctxRunID = info.WorkflowExecution.RunID
	}

	return ha.BatchRecordEventForWorkflow(ctx, BatchRecordEventForWorkflowArgs{
		BatchRecordEventArgs: args,
		WorkflowID:           ctxWorkflowID,
		RunID:                ctxRunID,
	})
}

type BatchRecordEventForWorkflowArgs struct {
	BatchRecordEventArgs
	WorkflowID string
	RunID      string
}

func (ha *HistoryActivities) BatchRecordEventForWorkflow(ctx context.Context, args BatchRecordEventForWorkflowArgs) (*RecordEventResult, error) {
	if len(args.Events) == 0 {
		return &RecordEventResult{Success: true}, nil
	}

	// Use COPY protocol for large batches, transaction-based inserts for small ones
	const copyThreshold = 100

	if len(args.Events) >= copyThreshold {
		return ha.batchRecordEventCopy(ctx, args.WorkflowID, args.RunID, args.BatchRecordEventArgs)
	}

	return ha.batchRecordEventTransaction(ctx, args.WorkflowID, args.RunID, args.BatchRecordEventArgs)
}

// batchRecordEventTransaction uses the existing transaction-based approach
// Good for small batches where COPY overhead isn't worth it
func (ha *HistoryActivities) batchRecordEventTransaction(ctx context.Context, workflowID, runID string, args BatchRecordEventArgs) (*RecordEventResult, error) {
	var logger log.Logger
	if activity.IsActivity(ctx) {
		logger = activity.GetLogger(ctx)
	}

	hostnameToDatacenterNodeIDsMap, err := ha.resolveDatacenterNodeIDs(ctx, collectEventHostnames(args.Events), logger)
	if err != nil {
		return &RecordEventResult{Success: false}, err
	}

	tx, err := ha.pool.Begin(ctx)
	if err != nil {
		return &RecordEventResult{Success: false}, err
	}
	defer tx.Rollback(ctx)

	for i, event := range args.Events {
		record := &ScreenTestHistory{
			OccurredAt:       time.Now().UTC(),
			OrchestrationID:  event.OrchestrationID,
			PhaseNumber:      event.PhaseNumber,
			PhaseName:        event.PhaseName,
			GroupID:          event.GroupID,
			Hostname:         event.Hostname,
			DatacenterNodeID: lookupPtr(event.Hostname, hostnameToDatacenterNodeIDsMap),
			TestKind:         event.TestKind,
			EventType:        event.EventType,
			WorkflowID:       workflowID,
			RunID:            runID,
			Tags:             event.Tags,
		}

		if record.Tags == nil {
			record.Tags = make(map[string]string)
		}

		// Determine entity type
		entityType, determineErr := determineEntityType(record.PhaseNumber, record.GroupID)
		if determineErr != nil {
			return nil, fmt.Errorf("failed to determine entity type for event %d: %w", i, determineErr)
		}
		record.EntityType = entityType

		if err := Insert(ctx, tx, record); err != nil {
			return &RecordEventResult{Success: false}, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return &RecordEventResult{Success: false}, err
	}

	return &RecordEventResult{Success: true}, nil
}

// collectEventHostnames returns the unique, non-empty hostnames referenced by a batch.
func collectEventHostnames(events []RecordEventArgs) []string {
	seen := make(map[string]struct{})
	hostnames := make([]string, 0)
	for _, e := range events {
		if e.Hostname == nil || *e.Hostname == "" {
			continue
		}
		if _, ok := seen[*e.Hostname]; ok {
			continue
		}
		seen[*e.Hostname] = struct{}{}
		hostnames = append(hostnames, *e.Hostname)
	}
	return hostnames
}

// lookupPtr returns a pointer to the value for key in targetMap, or nil when key is
// nil/empty, the map is nil, or the value is empty. Used to populate nullable pointer
// DB columns from a resolved string map.
func lookupPtr(key *string, targetMap map[string]string) *string {
	if key == nil || *key == "" || targetMap == nil {
		return nil
	}
	v, ok := targetMap[*key]
	if !ok || v == "" {
		return nil
	}
	return &v
}

// batchRecordEventCopy uses PostgreSQL COPY protocol for efficient bulk inserts
func (ha *HistoryActivities) batchRecordEventCopy(ctx context.Context, workflowID, runID string, args BatchRecordEventArgs) (*RecordEventResult, error) {
	// Prepare data for COPY
	now := time.Now().UTC()
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	var logger log.Logger
	if activity.IsActivity(ctx) {
		logger = activity.GetLogger(ctx)
	}
	hostnameToDatacenterNodeIDsMap, err := ha.resolveDatacenterNodeIDs(ctx, collectEventHostnames(args.Events), logger)
	if err != nil {
		return &RecordEventResult{Success: false}, err
	}

	// Start COPY
	conn, err := ha.pool.Acquire(ctx)
	if err != nil {
		return &RecordEventResult{Success: false}, err
	}
	defer conn.Release()

	_, err = conn.CopyFrom(
		ctx,
		pgx.Identifier{"screentest_history"},
		[]string{
			"tenant_uuid",
			"occurred_at",
			"orchestration_id",
			"phase_number",
			"phase_name",
			"group_id",
			"hostname",
			"datacenter_node_id",
			"entity_type",
			"test_kind",
			"event_type",
			"workflow_id",
			"run_id",
			"tags",
		},
		pgx.CopyFromSlice(len(args.Events), func(i int) ([]interface{}, error) {
			event := args.Events[i]

			entityType, determineErr := determineEntityType(event.PhaseNumber, event.GroupID)
			if determineErr != nil {
				return nil, fmt.Errorf("failed to determine entity type for event %d: %w", i, determineErr)
			}

			tags := event.Tags
			if tags == nil {
				tags = make(map[string]string)
			}

			return []interface{}{
				tenantUUID,
				now,
				event.OrchestrationID,
				event.PhaseNumber,
				event.PhaseName,
				event.GroupID,
				event.Hostname,
				lookupPtr(event.Hostname, hostnameToDatacenterNodeIDsMap),
				entityType,
				event.TestKind,
				event.EventType,
				workflowID,
				runID,
				tags,
			}, nil
		}),
	)
	if err != nil {
		return &RecordEventResult{Success: false}, err
	}

	return &RecordEventResult{Success: true}, nil
}

type (
	GetLatestEventsArgs struct {
		ScriptName   string
		WorkflowName string
		Nodes        []string
		Tags         []string
	}

	GetLatestEventsResult struct {
		Statuses map[string]*ScreenTestHistory
	}
)

func (ha *HistoryActivities) GetLatestEvents(ctx context.Context, args GetLatestEventsArgs) (*GetLatestEventsResult, error) {
	// Try to get activity logger if in activity context
	var logger log.Logger
	if activity.IsActivity(ctx) {
		logger = activity.GetLogger(ctx)
		logger = log.With(logger, "script_name", args.ScriptName, "workflow_name", args.WorkflowName, "nodes", args.Nodes, "tags", args.Tags)
	}

	history, err := GetLatestHistoryEvents(ctx, ha.pool, args.ScriptName, args.WorkflowName, args.Nodes, args.Tags)
	if err != nil {
		logger.Error("failed to get latest screen test event for nodes", "error", err)
		return nil, fmt.Errorf("failed to get latest screen test event for nodes: %w", err)
	}

	return &GetLatestEventsResult{
		Statuses: history,
	}, nil
}

type (
	GetLatestEventForAllScreenTestRunsArgs struct {
		ScriptName   string
		WorkflowName string
		Nodes        []string
		Tags         []string
	}

	GetLatestEventForAllScreenTestRunsResult struct {
		Statuses map[string][]*ScreenTestHistory
	}

	GetHistoryEventsByDatacenterNodeIDsArgs struct {
		ScriptName             string
		WorkflowName           string
		DatacenterNodeIDs      []string
		Tags                   []string
		Lookback               time.Duration
		ApplyResets            bool
		PipelineScriptName     string
		PipelineEntrypointName string
	}

	GetHistoryEventsByDatacenterNodeIDsResult struct {
		Statuses map[string][]*ScreenTestHistory
	}

	GetScreenTestStatusesByDatacenterNodeIDsArgs struct {
		ScriptName             string
		WorkflowName           string
		DatacenterNodeIDs      []string
		Tags                   []string
		Lookback               time.Duration
		ApplyResets            bool
		PipelineScriptName     string
		PipelineEntrypointName string
		// VerdictEventTypes, when non-empty, populates VerdictEventType/VerdictOccurredAt
		// on the result with the latest event of one of these types (e.g. the latest
		// verdict), computed alongside the raw latest event in the same query.
		VerdictEventTypes []string
		PhaseName         string `json:",omitempty"`
	}

	GetScreenTestStatusesByDatacenterNodeIDsResult struct {
		Statuses map[string]*NodeScreenTestStatus
	}

	GetLatestHistoryEventsByRunArgs struct {
		RunID string
	}

	GetLatestHistoryEventsByRunResult struct {
		Statuses map[string]*ScreenTestHistory
	}
)

func (ha *HistoryActivities) GetLatestEventForAllScreenTestRuns(ctx context.Context, args GetLatestEventForAllScreenTestRunsArgs) (*GetLatestEventForAllScreenTestRunsResult, error) {
	// Try to get activity logger if in activity context
	var logger log.Logger
	if activity.IsActivity(ctx) {
		logger = activity.GetLogger(ctx)
		logger = log.With(logger, "script_name", args.ScriptName, "workflow_name", args.WorkflowName, "nodes", args.Nodes, "tags", args.Tags)
	}

	history, err := GetAllHistoryEvents(ctx, ha.pool, args.ScriptName, args.WorkflowName, args.Nodes, args.Tags)
	if err != nil {
		logger.Error("failed to get latest event for all screen test runs for nodes", "error", err)
		return nil, fmt.Errorf("failed to get latest event for all screen test runs for nodes: %w", err)
	}

	return &GetLatestEventForAllScreenTestRunsResult{
		Statuses: history,
	}, nil
}

func (ha *HistoryActivities) GetHistoryEventsByDatacenterNodeIDs(ctx context.Context, args GetHistoryEventsByDatacenterNodeIDsArgs) (*GetHistoryEventsByDatacenterNodeIDsResult, error) {
	var logger log.Logger
	if activity.IsActivity(ctx) {
		logger = activity.GetLogger(ctx)
		logger = log.With(logger, "script_name", args.ScriptName, "workflow_name", args.WorkflowName, "datacenter_node_id_count", len(args.DatacenterNodeIDs), "lookback", args.Lookback)
	}

	events, err := GetHistoryEventsByDatacenterNodeIDs(ctx, ha.pool, args.ScriptName, args.WorkflowName, args.DatacenterNodeIDs, args.Tags, args.Lookback, args.ApplyResets, args.PipelineScriptName, args.PipelineEntrypointName)
	if err != nil {
		if logger != nil {
			logger.Error("failed to get screen test events by datacenter_node_id", "error", err)
		}
		return nil, fmt.Errorf("failed to get screen test events by datacenter_node_id: %w", err)
	}

	return &GetHistoryEventsByDatacenterNodeIDsResult{Statuses: events}, nil
}

type (
	GetRunParticipantsArgs struct {
		ScriptName             string
		WorkflowName           string
		Tags                   []string
		PipelineScriptName     string
		PipelineEntrypointName string
		PhaseName              string `json:",omitempty"`
	}

	GetRunParticipantsResult struct {
		Participants []RunParticipant
	}
)

// GetRunParticipants reads each hostname a test's runs have touched, with
// reset epochs applied, from activity code
func (ha *HistoryActivities) GetRunParticipants(ctx context.Context, args GetRunParticipantsArgs) (*GetRunParticipantsResult, error) {
	participants, err := GetRunParticipants(ctx, ha.pool, args.ScriptName, args.WorkflowName, args.Tags, args.PipelineScriptName, args.PipelineEntrypointName, args.PhaseName)
	if err != nil {
		return nil, err
	}
	return &GetRunParticipantsResult{Participants: participants}, nil
}

func (ha *HistoryActivities) GetScreenTestStatusesByDatacenterNodeIDs(ctx context.Context, args GetScreenTestStatusesByDatacenterNodeIDsArgs) (*GetScreenTestStatusesByDatacenterNodeIDsResult, error) {
	var logger log.Logger
	if activity.IsActivity(ctx) {
		logger = activity.GetLogger(ctx)
		logger = log.With(logger, "script_name", args.ScriptName, "workflow_name", args.WorkflowName, "datacenter_node_id_count", len(args.DatacenterNodeIDs), "lookback", args.Lookback)
	}

	statuses, err := GetScreenTestStatusesByDatacenterNodeIDs(ctx, ha.pool, args.ScriptName, args.WorkflowName, args.DatacenterNodeIDs, args.Tags, args.Lookback, args.ApplyResets, args.PipelineScriptName, args.PipelineEntrypointName, args.VerdictEventTypes, args.PhaseName)
	if err != nil {
		if logger != nil {
			logger.Error("failed to get compact screen test statuses by datacenter_node_id", "error", err)
		}
		return nil, fmt.Errorf("failed to get compact screen test statuses by datacenter_node_id: %w", err)
	}

	return &GetScreenTestStatusesByDatacenterNodeIDsResult{Statuses: statuses}, nil
}

func (ha *HistoryActivities) GetLatestHistoryEventsByRun(ctx context.Context, args GetLatestHistoryEventsByRunArgs) (*GetLatestHistoryEventsByRunResult, error) {
	var logger log.Logger
	if activity.IsActivity(ctx) {
		logger = activity.GetLogger(ctx)
		logger = log.With(logger, "run_id", args.RunID)
	}

	events, err := GetLatestHistoryEventsByRun(ctx, ha.pool, args.RunID)
	if err != nil {
		if logger != nil {
			logger.Error("failed to get latest screen test events by run", "error", err)
		}
		return nil, fmt.Errorf("failed to get latest screen test events by run: %w", err)
	}

	return &GetLatestHistoryEventsByRunResult{Statuses: events}, nil
}
