// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package causalgraph

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

type store struct {
	pool *pgxpool.Pool
}

func newStore(pool *pgxpool.Pool) *store {
	return &store{pool: pool}
}

type cacheEntry struct {
	FunctionName string
	Subcommand   string
	CallPath     string
	Role         string
}

type graphSourceSnapshot struct {
	WorkflowStatus      string
	WorkflowCompletedAt *time.Time
	WorkflowComplete    bool
	MaxSequenceID       int
}

func (s graphSourceSnapshot) Complete() bool {
	return s.WorkflowComplete || s.WorkflowCompletedAt != nil || workflowStatusComplete(s.WorkflowStatus)
}

type storedGraphSnapshot struct {
	HasGraph            bool
	SourceStatus        string
	SourceCompletedAt   *time.Time
	SourceComplete      bool
	SourceMaxSequenceID int
}

type graphBuildState struct {
	WorkflowRunID int64

	WorkflowID           string
	RunID                string
	PreviousRunID        string
	ScriptID             string
	ScriptName           string
	WorkflowName         string
	ExecutionMetadata    json.RawMessage
	StartedAt            time.Time
	WorkflowStatus       string
	WorkflowCompletedAt  *time.Time
	CurrentMaxSequenceID int

	HasGraph                 bool
	BuiltWorkflowStatus      string
	BuiltWorkflowCompletedAt *time.Time
	BuiltWorkflowComplete    bool
	BuiltSourceMaxSequenceID int
}

func (s graphBuildState) CurrentWorkflowComplete() bool {
	return s.WorkflowCompletedAt != nil || workflowStatusComplete(s.WorkflowStatus)
}

func (s graphBuildState) CurrentSnapshot() graphSourceSnapshot {
	return graphSourceSnapshot{
		WorkflowStatus:      s.WorkflowStatus,
		WorkflowCompletedAt: s.WorkflowCompletedAt,
		WorkflowComplete:    s.CurrentWorkflowComplete(),
		MaxSequenceID:       s.CurrentMaxSequenceID,
	}
}

func (s graphBuildState) StoredSnapshot() storedGraphSnapshot {
	return storedGraphSnapshot{
		HasGraph:            s.HasGraph,
		SourceStatus:        s.BuiltWorkflowStatus,
		SourceCompletedAt:   s.BuiltWorkflowCompletedAt,
		SourceComplete:      s.BuiltWorkflowComplete,
		SourceMaxSequenceID: s.BuiltSourceMaxSequenceID,
	}
}

func (s graphBuildState) NeedsBuild() bool {
	return needsGraphBuild(s.CurrentSnapshot(), s.StoredSnapshot())
}

func needsGraphBuild(current graphSourceSnapshot, stored storedGraphSnapshot) bool {
	if !stored.HasGraph {
		return true
	}
	if stored.SourceMaxSequenceID != current.MaxSequenceID {
		return true
	}
	if stored.SourceStatus != current.WorkflowStatus {
		return true
	}
	if stored.SourceComplete != current.Complete() {
		return true
	}
	return !sameTime(stored.SourceCompletedAt, current.WorkflowCompletedAt)
}

func (s *store) loadEvents(ctx context.Context, workflowRunID int64) ([]WorkflowEvent, error) {
	args := workflowRunArgs(ctx, workflowRunID)
	args["event_function_call"] = EventFunctionCall
	args["event_function_return"] = EventFunctionReturn
	args["event_function_error"] = EventFunctionError
	rows, err := s.pool.Query(ctx, `
		SELECT e.sequence_id, e.event_type, e.function_name, e.parent_sequence_id, e.event_data, e.event_timestamp
		FROM script_workflow_events e
		INNER JOIN script_workflow_runs r ON r.id = e.workflow_run_id
		WHERE e.workflow_run_id = @workflow_run_id
		  AND r.tenant_uuid = @tenant_uuid
		  AND e.event_type IN (@event_function_call, @event_function_return, @event_function_error)
		  AND e.function_name IS NOT NULL
		ORDER BY e.sequence_id ASC
	`, args)
	if err != nil {
		return nil, fmt.Errorf("query events: %w", err)
	}
	defer rows.Close()

	var events []WorkflowEvent
	for rows.Next() {
		var e WorkflowEvent
		if err := rows.Scan(&e.SequenceID, &e.EventType, &e.FunctionName, &e.ParentSequenceID, &e.EventData, &e.EventTimestamp); err != nil {
			return nil, fmt.Errorf("scan event: %w", err)
		}
		events = append(events, e)
	}
	return events, rows.Err()
}

func (s *store) loadGraphBuildState(ctx context.Context, workflowRunID int64) (graphBuildState, error) {
	var state graphBuildState
	state.WorkflowRunID = workflowRunID

	var previousRunID sql.NullString
	var scriptID sql.NullString
	var workflowName sql.NullString
	var executionMetadata []byte
	var workflowCompletedAt sql.NullTime
	var builtWorkflowStatus sql.NullString
	var builtWorkflowCompletedAt sql.NullTime
	var builtWorkflowComplete sql.NullBool
	var builtSourceMaxSequenceID sql.NullInt64
	args := scriptGraphArgs(ctx, workflowRunID)
	args["event_function_call"] = EventFunctionCall
	args["event_function_return"] = EventFunctionReturn
	args["event_function_error"] = EventFunctionError

	err := s.pool.QueryRow(ctx, `
		SELECT
			r.workflow_id,
			r.run_id,
			r.previous_run_id,
			r.script_id::text,
			r.script_name,
			r.workflow_name,
			r.execution_metadata,
			r.started_at,
			r.status,
			r.completed_at,
			COALESCE((
				SELECT MAX(e.sequence_id)
				FROM script_workflow_events e
				WHERE e.workflow_run_id = r.id
				  AND e.event_type IN (@event_function_call, @event_function_return, @event_function_error)
			), 0) AS current_max_sequence_id,
			cgr.source_status,
			cgr.source_completed_at,
			cgr.source_complete,
			cgr.source_max_sequence_id
		FROM script_workflow_runs r
		LEFT JOIN causal_graph_runs cgr
			ON cgr.workflow_run_id = r.id
			AND cgr.graph_type = @graph_type
			AND cgr.graph_run_id = r.id
		WHERE r.id = @workflow_run_id AND r.tenant_uuid = @tenant_uuid
	`, args).Scan(
		&state.WorkflowID,
		&state.RunID,
		&previousRunID,
		&scriptID,
		&state.ScriptName,
		&workflowName,
		&executionMetadata,
		&state.StartedAt,
		&state.WorkflowStatus,
		&workflowCompletedAt,
		&state.CurrentMaxSequenceID,
		&builtWorkflowStatus,
		&builtWorkflowCompletedAt,
		&builtWorkflowComplete,
		&builtSourceMaxSequenceID,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return state, fmt.Errorf("workflow run %d not found: %w", workflowRunID, err)
		}
		return state, fmt.Errorf("load causal graph build state: %w", err)
	}

	if previousRunID.Valid {
		state.PreviousRunID = previousRunID.String
	}
	if scriptID.Valid {
		state.ScriptID = scriptID.String
	}
	if workflowName.Valid {
		state.WorkflowName = workflowName.String
	}
	if len(executionMetadata) > 0 && string(executionMetadata) != "{}" {
		state.ExecutionMetadata = append(json.RawMessage(nil), executionMetadata...)
	}
	if workflowCompletedAt.Valid {
		state.WorkflowCompletedAt = &workflowCompletedAt.Time
	}
	state.HasGraph = builtWorkflowStatus.Valid
	if builtWorkflowStatus.Valid {
		state.BuiltWorkflowStatus = builtWorkflowStatus.String
	}
	if builtWorkflowCompletedAt.Valid {
		state.BuiltWorkflowCompletedAt = &builtWorkflowCompletedAt.Time
	}
	if builtWorkflowComplete.Valid {
		state.BuiltWorkflowComplete = builtWorkflowComplete.Bool
	}
	if builtSourceMaxSequenceID.Valid {
		state.BuiltSourceMaxSequenceID = int(builtSourceMaxSequenceID.Int64)
	}
	return state, nil
}

func (s *store) loadStoredGraphSnapshot(ctx context.Context, identity graphIdentity) (storedGraphSnapshot, error) {
	var snapshot storedGraphSnapshot
	var completedAt sql.NullTime
	err := s.pool.QueryRow(ctx, `
		SELECT cgr.source_status, cgr.source_completed_at, cgr.source_complete, cgr.source_max_sequence_id
		FROM causal_graph_runs cgr
		INNER JOIN script_workflow_runs r ON r.id = cgr.workflow_run_id
		WHERE cgr.workflow_run_id = @root_workflow_run_id
		  AND cgr.graph_type = @graph_type
		  AND cgr.graph_run_id = @graph_run_id
		  AND r.tenant_uuid = @tenant_uuid
	`, graphIdentityArgs(ctx, identity)).Scan(
		&snapshot.SourceStatus,
		&completedAt,
		&snapshot.SourceComplete,
		&snapshot.SourceMaxSequenceID,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return snapshot, nil
		}
		return snapshot, fmt.Errorf("load stored causal graph snapshot: %w", err)
	}
	snapshot.HasGraph = true
	if completedAt.Valid {
		snapshot.SourceCompletedAt = &completedAt.Time
	}
	return snapshot, nil
}

func (s *store) storeGraph(ctx context.Context, identity graphIdentity, graph CausalGraph, source graphSourceSnapshot) (int64, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin store causal graph: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	causalGraphRunID, err := s.storeGraphTx(ctx, tx, identity, graph, source)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit causal graph: %w", err)
	}
	return causalGraphRunID, nil
}

func (s *store) storeGraphTx(ctx context.Context, tx pgx.Tx, identity graphIdentity, graph CausalGraph, source graphSourceSnapshot) (int64, error) {
	args := graphIdentityArgs(ctx, identity)

	if verifyErr := verifyWorkflowRunForStore(ctx, tx, args, identity.rootWorkflowRunID); verifyErr != nil {
		return 0, verifyErr
	}

	nodes := filteredGraphNodes(graph.Nodes)
	causalGraphRunID, err := upsertGraphBuildSnapshot(ctx, tx, identity, source, len(nodes), len(graph.Edges))
	if err != nil {
		return 0, err
	}
	if err := deleteStoredGraphRows(ctx, tx, causalGraphRunID); err != nil {
		return 0, err
	}

	nodeRows := causalGraphNodeRows(causalGraphRunID, nodes)
	if err := copyStoredGraphNodes(ctx, tx, nodeRows); err != nil {
		return 0, err
	}

	edgeRows := causalGraphEdgeRows(causalGraphRunID, graph.Edges)
	if err := copyStoredGraphEdges(ctx, tx, edgeRows); err != nil {
		return 0, err
	}
	return causalGraphRunID, nil
}

func (s *store) loadGraphNodes(ctx context.Context, identity graphIdentity) ([]CausalGraphNode, error) {
	args := graphIdentityArgs(ctx, identity)
	rows, err := s.pool.Query(ctx, `
		SELECT cgn.call_sequence_id, cgn.return_sequence_id, cgn.function_name, cgn.role,
		       COALESCE(cgn.inferred_outcome, '')
		FROM causal_graph_nodes cgn
		INNER JOIN causal_graph_runs cgr ON cgr.id = cgn.causal_graph_run_id
		INNER JOIN script_workflow_runs r ON r.id = cgr.workflow_run_id
		WHERE cgr.workflow_run_id = @root_workflow_run_id
		  AND cgr.graph_type = @graph_type
		  AND cgr.graph_run_id = @graph_run_id
		  AND r.tenant_uuid = @tenant_uuid
		ORDER BY cgn.call_sequence_id
	`, args)
	if err != nil {
		return nil, fmt.Errorf("query causal graph nodes: %w", err)
	}
	defer rows.Close()

	var nodes []CausalGraphNode
	for rows.Next() {
		var c CausalGraphNode
		if err := rows.Scan(&c.SeqID, &c.ReturnSeqID, &c.Function, &c.Role, &c.InferredOutcome); err != nil {
			return nil, fmt.Errorf("scan causal graph node: %w", err)
		}
		nodes = append(nodes, c)
	}
	return nodes, rows.Err()
}

func (s *store) loadGraph(ctx context.Context, identity graphIdentity) (CausalGraph, error) {
	nodes, err := s.loadGraphNodes(ctx, identity)
	if err != nil {
		return CausalGraph{}, err
	}

	rows, err := s.pool.Query(ctx, `
		SELECT cge.from_sequence_id, cge.to_sequence_id, cge.edge_type
		FROM causal_graph_edges cge
		INNER JOIN causal_graph_runs cgr ON cgr.id = cge.causal_graph_run_id
		INNER JOIN script_workflow_runs r ON r.id = cgr.workflow_run_id
		WHERE cgr.workflow_run_id = @root_workflow_run_id
		  AND cgr.graph_type = @graph_type
		  AND cgr.graph_run_id = @graph_run_id
		  AND r.tenant_uuid = @tenant_uuid
		ORDER BY cge.from_sequence_id, cge.to_sequence_id, cge.edge_type
	`, graphIdentityArgs(ctx, identity))
	if err != nil {
		return CausalGraph{}, fmt.Errorf("query causal graph edges: %w", err)
	}
	defer rows.Close()

	graph := CausalGraph{Nodes: nodes}
	for rows.Next() {
		var edge CausalEdge
		if err := rows.Scan(&edge.FromSeq, &edge.ToSeq, &edge.EdgeType); err != nil {
			return CausalGraph{}, fmt.Errorf("scan causal graph edge: %w", err)
		}
		graph.Edges = append(graph.Edges, edge)
	}
	if err := rows.Err(); err != nil {
		return CausalGraph{}, err
	}
	return graph, nil
}

func (s *store) loadGraphRunID(ctx context.Context, identity graphIdentity) (int64, error) {
	return loadGraphRunID(ctx, s.pool, identity)
}

type graphRunIDQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func loadGraphRunID(ctx context.Context, q graphRunIDQuerier, identity graphIdentity) (int64, error) {
	var id int64
	if err := q.QueryRow(ctx, `
		SELECT cgr.id
		FROM causal_graph_runs cgr
		INNER JOIN script_workflow_runs r ON r.id = cgr.workflow_run_id
		WHERE cgr.workflow_run_id = @root_workflow_run_id
		  AND cgr.graph_type = @graph_type
		  AND cgr.graph_run_id = @graph_run_id
		  AND r.tenant_uuid = @tenant_uuid
	`, graphIdentityArgs(ctx, identity)).Scan(&id); err != nil {
		return 0, fmt.Errorf("load causal graph run id: %w", err)
	}
	return id, nil
}

func (s *store) upsertGraphLink(ctx context.Context, parent, child graphIdentity, parentSeq int) error {
	parentID, err := s.loadGraphRunID(ctx, parent)
	if err != nil {
		return err
	}
	childID, err := s.loadGraphRunID(ctx, child)
	if err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO causal_graph_run_links (
			parent_causal_graph_run_id, child_causal_graph_run_id, parent_call_sequence_id
		)
		VALUES (
			@parent_causal_graph_run_id, @child_causal_graph_run_id, @parent_call_sequence_id
		)
		ON CONFLICT (parent_causal_graph_run_id, child_causal_graph_run_id) DO UPDATE SET
			parent_call_sequence_id = EXCLUDED.parent_call_sequence_id
	`, pgx.NamedArgs{
		"parent_causal_graph_run_id": parentID,
		"child_causal_graph_run_id":  childID,
		"parent_call_sequence_id":    parentSeq,
	}); err != nil {
		return fmt.Errorf("upsert causal graph link: %w", err)
	}
	return nil
}

func deleteGraphLinksForParentTx(ctx context.Context, tx pgx.Tx, parentID int64) error {
	if _, err := tx.Exec(ctx, `
		DELETE FROM causal_graph_run_links
		WHERE parent_causal_graph_run_id = @parent_causal_graph_run_id
	`, pgx.NamedArgs{"parent_causal_graph_run_id": parentID}); err != nil {
		return fmt.Errorf("delete causal graph links: %w", err)
	}
	return nil
}

func upsertGraphLinkTx(ctx context.Context, tx pgx.Tx, parentID, childID int64, parentSeq int) error {
	if _, err := tx.Exec(ctx, `
		INSERT INTO causal_graph_run_links (
			parent_causal_graph_run_id, child_causal_graph_run_id, parent_call_sequence_id
		)
		VALUES (
			@parent_causal_graph_run_id, @child_causal_graph_run_id, @parent_call_sequence_id
		)
		ON CONFLICT (parent_causal_graph_run_id, child_causal_graph_run_id) DO UPDATE SET
			parent_call_sequence_id = EXCLUDED.parent_call_sequence_id
	`, pgx.NamedArgs{
		"parent_causal_graph_run_id": parentID,
		"child_causal_graph_run_id":  childID,
		"parent_call_sequence_id":    parentSeq,
	}); err != nil {
		return fmt.Errorf("upsert causal graph link: %w", err)
	}
	return nil
}

// loadTrustedRoleCache returns learned roles that have been observed
// consistently enough to reuse without an LLM call.
func (s *store) loadTrustedRoleCache(ctx context.Context, minHits int) (map[roleIdentity]string, error) {
	out := make(map[roleIdentity]string)
	if s == nil || s.pool == nil {
		return nil, fmt.Errorf("causal graph store is not configured")
	}
	if minHits <= 0 {
		minHits = defaultRoleCacheMinHits
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT function_name, subcommand, call_path, role
		FROM function_role_cache
		WHERE tenant_uuid = @tenant_uuid
		  AND hit_count >= @min_hits
	`, pgx.NamedArgs{
		"tenant_uuid": tenantUUID,
		"min_hits":    minHits,
	})
	if err != nil {
		return nil, fmt.Errorf("query trusted function role cache: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var identity roleIdentity
		var role string
		if err := rows.Scan(&identity.FunctionName, &identity.Subcommand, &identity.CallPath, &role); err != nil {
			return nil, fmt.Errorf("scan trusted function role cache: %w", err)
		}
		out[identity] = role
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate trusted function role cache: %w", err)
	}
	return out, nil
}

func (s *store) cachePutBatch(ctx context.Context, entries []cacheEntry) error {
	if len(entries) == 0 {
		return nil
	}
	if s == nil || s.pool == nil {
		return fmt.Errorf("causal graph store is not configured")
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	entries = dedupeCacheEntries(entries)
	if len(entries) == 0 {
		return nil
	}

	batch := &pgx.Batch{}
	for _, e := range entries {
		batch.Queue(upsertRoleCacheSQL, pgx.NamedArgs{
			"tenant_uuid":   tenantUUID,
			"function_name": e.FunctionName,
			"subcommand":    e.Subcommand,
			"call_path":     e.CallPath,
			"role":          e.Role,
		})
	}

	results := s.pool.SendBatch(ctx, batch)
	defer results.Close()
	for range entries {
		if _, err := results.Exec(); err != nil {
			return fmt.Errorf("upsert function role cache: %w", err)
		}
	}
	return nil
}

func workflowStatusComplete(status string) bool {
	switch status {
	case "COMPLETED", "FAILED", "TERMINATED", "CANCELED", "TIMED_OUT", "CONTINUED_AS_NEW", "EXPIRED":
		return true
	default:
		return false
	}
}

func sameTime(a, b *time.Time) bool {
	switch {
	case a == nil && b == nil:
		return true
	case a == nil || b == nil:
		return false
	default:
		return a.Equal(*b)
	}
}

func workflowRunArgs(ctx context.Context, workflowRunID int64) pgx.NamedArgs {
	return pgx.NamedArgs{
		"workflow_run_id": workflowRunID,
		"tenant_uuid":     tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
	}
}

func scriptGraphIdentity(workflowRunID int64) graphIdentity {
	return graphIdentity{
		rootWorkflowRunID: workflowRunID,
		graphType:         graphTypeScript,
		graphRunID:        workflowRunID,
	}
}

func agentGraphIdentity(rootWorkflowRunID, agentRunID int64) graphIdentity {
	return graphIdentity{
		rootWorkflowRunID: rootWorkflowRunID,
		graphType:         graphTypeAgent,
		graphRunID:        agentRunID,
	}
}

func scriptGraphArgs(ctx context.Context, workflowRunID int64) pgx.NamedArgs {
	return graphIdentityArgs(ctx, scriptGraphIdentity(workflowRunID))
}

func graphIdentityArgs(ctx context.Context, identity graphIdentity) pgx.NamedArgs {
	return pgx.NamedArgs{
		"root_workflow_run_id": identity.rootWorkflowRunID,
		"workflow_run_id":      identity.rootWorkflowRunID,
		"graph_type":           string(identity.graphType),
		"graph_run_id":         identity.graphRunID,
		"tenant_uuid":          tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
	}
}

func verifyWorkflowRunForStore(ctx context.Context, tx pgx.Tx, args pgx.NamedArgs, workflowRunID int64) error {
	var verifiedWorkflowRunID int64
	if err := tx.QueryRow(ctx, `
		SELECT id
		FROM script_workflow_runs
		WHERE id = @root_workflow_run_id AND tenant_uuid = @tenant_uuid
	`, args).Scan(&verifiedWorkflowRunID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("workflow run %d not found: %w", workflowRunID, err)
		}
		return fmt.Errorf("verify workflow run before storing causal graph: %w", err)
	}
	return nil
}

func deleteStoredGraphRows(ctx context.Context, tx pgx.Tx, causalGraphRunID int64) error {
	if _, err := tx.Exec(ctx, `
		DELETE FROM causal_graph_edges
		WHERE causal_graph_run_id = @causal_graph_run_id
	`, pgx.NamedArgs{"causal_graph_run_id": causalGraphRunID}); err != nil {
		return fmt.Errorf("delete stale graph edges: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM causal_graph_nodes
		WHERE causal_graph_run_id = @causal_graph_run_id
	`, pgx.NamedArgs{"causal_graph_run_id": causalGraphRunID}); err != nil {
		return fmt.Errorf("delete stale causal graph nodes: %w", err)
	}
	return nil
}

func filteredGraphNodes(nodes []CausalGraphNode) []CausalGraphNode {
	out := make([]CausalGraphNode, 0, len(nodes))
	for _, node := range nodes {
		if node.Role == RoleNoise {
			continue
		}
		out = append(out, node)
	}
	return out
}

func causalGraphNodeRows(causalGraphRunID int64, nodes []CausalGraphNode) [][]any {
	rows := make([][]any, 0, len(nodes))
	for _, node := range nodes {
		rows = append(rows, []any{
			causalGraphRunID,
			node.SeqID,
			optionalInt(node.ReturnSeqID),
			node.Function,
			node.Role,
			optionalString(node.InferredOutcome),
			classifiedByForStore(node),
		})
	}
	return rows
}

func copyStoredGraphNodes(ctx context.Context, tx pgx.Tx, rows [][]any) error {
	if len(rows) == 0 {
		return nil
	}
	if _, err := tx.CopyFrom(ctx,
		pgx.Identifier{"causal_graph_nodes"},
		[]string{
			"causal_graph_run_id", "call_sequence_id", "return_sequence_id",
			"function_name", "role",
			"inferred_outcome", "classified_by",
		},
		pgx.CopyFromRows(rows),
	); err != nil {
		return fmt.Errorf("insert causal graph nodes: %w", err)
	}
	return nil
}

func causalGraphEdgeRows(causalGraphRunID int64, edges []CausalEdge) [][]any {
	rows := make([][]any, 0, len(edges))
	for _, edge := range edges {
		rows = append(rows, []any{causalGraphRunID, edge.FromSeq, edge.ToSeq, edge.EdgeType})
	}
	return rows
}

func copyStoredGraphEdges(ctx context.Context, tx pgx.Tx, rows [][]any) error {
	if len(rows) == 0 {
		return nil
	}
	if _, err := tx.CopyFrom(ctx,
		pgx.Identifier{"causal_graph_edges"},
		[]string{"causal_graph_run_id", "from_sequence_id", "to_sequence_id", "edge_type"},
		pgx.CopyFromRows(rows),
	); err != nil {
		return fmt.Errorf("insert graph edges: %w", err)
	}
	return nil
}

func upsertGraphBuildSnapshot(
	ctx context.Context,
	tx pgx.Tx,
	identity graphIdentity,
	source graphSourceSnapshot,
	nodeCount int,
	edgeCount int,
) (int64, error) {
	var causalGraphRunID int64
	if err := tx.QueryRow(ctx, `
		INSERT INTO causal_graph_runs (
			workflow_run_id, graph_type, graph_run_id,
			source_status, source_completed_at, source_complete,
			source_max_sequence_id, node_count, edge_count
		)
		VALUES (
			@root_workflow_run_id, @graph_type, @graph_run_id,
			@source_status, @source_completed_at, @source_complete,
			@source_max_sequence_id, @node_count, @edge_count
		)
		ON CONFLICT (workflow_run_id, graph_type, graph_run_id) DO UPDATE SET
			source_status = EXCLUDED.source_status,
			source_completed_at = EXCLUDED.source_completed_at,
			source_complete = EXCLUDED.source_complete,
			source_max_sequence_id = EXCLUDED.source_max_sequence_id,
			node_count = EXCLUDED.node_count,
			edge_count = EXCLUDED.edge_count,
			built_at = NOW(),
			updated_at = NOW()
		RETURNING id
	`, pgx.NamedArgs{
		"root_workflow_run_id":   identity.rootWorkflowRunID,
		"graph_type":             string(identity.graphType),
		"graph_run_id":           identity.graphRunID,
		"source_status":          source.WorkflowStatus,
		"source_completed_at":    source.WorkflowCompletedAt,
		"source_complete":        source.Complete(),
		"source_max_sequence_id": source.MaxSequenceID,
		"node_count":             nodeCount,
		"edge_count":             edgeCount,
	}).Scan(&causalGraphRunID); err != nil {
		return 0, fmt.Errorf("upsert causal graph build metadata: %w", err)
	}
	return causalGraphRunID, nil
}

func optionalInt(value *int) any {
	if value == nil {
		return nil
	}
	return *value
}

func optionalString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func classifiedByForStore(node CausalGraphNode) string {
	if node.ClassifiedBy != "" {
		return node.ClassifiedBy
	}
	if node.Role == RoleTrigger {
		return "deterministic"
	}
	return "llm"
}

const upsertRoleCacheSQL = `
	INSERT INTO function_role_cache (
		tenant_uuid, function_name, subcommand, call_path, role, hit_count, last_seen_at
	)
	VALUES (
		@tenant_uuid, @function_name, @subcommand, @call_path, @role, 1, NOW()
	)
	ON CONFLICT (tenant_uuid, function_name, subcommand, call_path) DO UPDATE SET
		role = EXCLUDED.role,
		hit_count = CASE
			WHEN function_role_cache.role = EXCLUDED.role THEN function_role_cache.hit_count + 1
			ELSE 1
		END,
		last_seen_at = NOW()
`

func dedupeCacheEntries(entries []cacheEntry) []cacheEntry {
	latest := make(map[roleIdentity]cacheEntry, len(entries))
	order := make([]roleIdentity, 0, len(entries))
	for _, entry := range entries {
		identity := roleIdentity{
			FunctionName: entry.FunctionName,
			Subcommand:   entry.Subcommand,
			CallPath:     entry.CallPath,
		}
		if !identity.cacheable() {
			continue
		}
		if _, seen := latest[identity]; !seen {
			order = append(order, identity)
		}
		latest[identity] = entry
	}

	out := make([]cacheEntry, 0, len(order))
	for _, identity := range order {
		out = append(out, latest[identity])
	}
	return out
}
