// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package knowledge

import (
	"context"
	"fmt"
	"iter"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

const maxPropertyValueBytes = 2048

// truncateUTF8 truncates s to at most maxBytes without splitting a multi-byte rune.
func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	for maxBytes > 0 && !utf8.RuneStart(s[maxBytes]) {
		maxBytes--
	}
	return s[:maxBytes]
}

type graph struct {
	pool *pgxpool.Pool
}

// New returns a Graph implementation backed by PostgreSQL.
func New(pool *pgxpool.Pool) Graph {
	return &graph{
		pool: pool,
	}
}

func (g *graph) Insert(ctx context.Context, facts []*Fact, opts ...InsertOption) (*InsertStats, error) {
	start := time.Now()
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	stats := &InsertStats{
		NumFacts: len(facts),
	}

	// Apply options
	cfg := &InsertConfig{}
	for _, opt := range opts {
		opt(cfg)
	}

	// Use configured clock or default to time.Now
	clock := cfg.Clock
	if clock == nil {
		clock = time.Now
	}
	now := clock() // Single timestamp for entire batch

	for _, f := range facts {
		f.TenantUUID = tenantUUID
		// Truncate property values to avoid exceeding PostgreSQL's btree index row
		// size limit (8191 bytes). The knowledgegraph_properties table has indexes
		// on (prop_type, prop_value), so oversized values cause insert failures.
		for i := range f.Properties {
			if len(f.Properties[i].Value) > maxPropertyValueBytes {
				f.Properties[i].Value = truncateUTF8(f.Properties[i].Value, maxPropertyValueBytes)
			}
		}
		dedupeFactProperties(f)
	}

	if cfg.fullSnapshotSystem != "" {
		for _, f := range facts {
			if f.System != cfg.fullSnapshotSystem {
				stats.TotalDuration = time.Since(start)
				return stats, fmt.Errorf("full snapshot for system %q cannot include fact for system %q", cfg.fullSnapshotSystem, f.System)
			}
		}
	}

	if len(facts) == 0 {
		if cfg.FullSnapshot {
			if cfg.fullSnapshotSystem != "" {
				if err := g.closeFactsNotInSystem(ctx, tenantUUID, cfg.fullSnapshotSystem, nil, now); err != nil {
					return stats, fmt.Errorf("failed to close facts not in system batch: %w", err)
				}
			}
		}
		stats.TotalDuration = time.Since(start)
		return stats, nil
	}

	// Validate no duplicate (System, SystemKey) pairs in batch
	seen := make(map[string]bool, len(facts))
	for _, f := range facts {
		key := f.System + "\x00" + f.SystemKey
		if seen[key] {
			stats.TotalDuration = time.Since(start)
			return stats, fmt.Errorf("%w: system=%q systemKey=%q appears multiple times", ErrDuplicateKey, f.System, f.SystemKey)
		}
		seen[key] = true
	}

	// Process in chunks of 500 to avoid holding locks too long
	const chunkSize = 5000

	for i := 0; i < len(facts); i += chunkSize {
		end := i + chunkSize
		if end > len(facts) {
			end = len(facts)
		}
		chunk := facts[i:end]

		chunkStart := time.Now()
		if err := g.insertChunk(ctx, tenantUUID, chunk, now); err != nil {
			return stats, fmt.Errorf("failed to insert chunk at offset %d: %w", i, err)
		}
		stats.ChunkDurations = append(stats.ChunkDurations, time.Since(chunkStart))
		stats.NumChunks++
	}

	// Full snapshot closure runs after inserts so the batch defines the current set.
	if cfg.FullSnapshot {
		if cfg.fullSnapshotSystem != "" {
			keys := make([]string, 0, len(facts))
			for _, f := range facts {
				keys = append(keys, f.SystemKey)
			}
			if err := g.closeFactsNotInSystem(ctx, tenantUUID, cfg.fullSnapshotSystem, keys, now); err != nil {
				return stats, fmt.Errorf("failed to close facts not in system batch: %w", err)
			}
		} else {
			if err := g.closeFactsNotInBatch(ctx, tenantUUID, facts, now); err != nil {
				return stats, fmt.Errorf("failed to close facts not in batch: %w", err)
			}
		}
	}

	stats.TotalDuration = time.Since(start)

	// Run EXPLAIN if requested (sample queries from first chunk)
	if cfg.Explain && len(facts) > 0 {
		stats.Explain = make(map[string][]string)
		g.explainInsertQuery(ctx, facts[0], stats.Explain)
	}

	return stats, nil
}

// dedupeFactProperties removes exact duplicate property type/value pairs before
// comparing or inserting facts. The graph still preserves multiple values for
// the same type, such as several gpu_serial properties on one host.
func dedupeFactProperties(f *Fact) {
	if len(f.Properties) < 2 {
		return
	}
	seen := make(map[Property]struct{}, len(f.Properties))
	properties := f.Properties[:0]
	for _, prop := range f.Properties {
		if _, ok := seen[prop]; ok {
			continue
		}
		seen[prop] = struct{}{}
		properties = append(properties, prop)
	}
	f.Properties = properties
}

func (g *graph) insertChunk(ctx context.Context, tenantUUID uuid.UUID, facts []*Fact, now time.Time) error {
	if len(facts) == 0 {
		return nil
	}

	tx, err := g.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	// Fetch ALL current facts for this chunk in ONE query
	currentFacts, err := g.getCurrentFactsBulk(ctx, tx, tenantUUID, facts)
	if err != nil {
		return fmt.Errorf("failed to get current facts: %w", err)
	}

	// Classify facts into: new inserts, updates (changed), and no-ops (unchanged)
	var (
		toInsert       []*Fact
		toUpdate       []*Fact
		toCloseFactIDs []int64
	)

	for _, newFact := range facts {
		key := newFact.System + "\x00" + newFact.SystemKey
		currentFact, exists := currentFacts[key]

		if !exists {
			toInsert = append(toInsert, newFact)
		} else if g.factChanged(currentFact, newFact) {
			toCloseFactIDs = append(toCloseFactIDs, currentFact.ID)
			toUpdate = append(toUpdate, newFact)
		}
	}

	// Bulk close old facts (if any changed)
	if len(toCloseFactIDs) > 0 {
		if err := g.closeFactsBulk(ctx, tx, toCloseFactIDs, now); err != nil {
			return fmt.Errorf("failed to close facts: %w", err)
		}
	}

	// Bulk insert new/updated facts
	allNewFacts := append(toInsert, toUpdate...)
	if len(allNewFacts) > 0 {
		if err := g.insertFactsBulk(ctx, tx, allNewFacts, now); err != nil {
			return fmt.Errorf("failed to insert facts: %w", err)
		}
	}

	return tx.Commit(ctx)
}

// closeFactsNotInBatch closes facts for systems in the batch that aren't included.
// This implements "full snapshot" semantics: facts not in the snapshot are closed.
func (g *graph) closeFactsNotInBatch(ctx context.Context, tenantUUID uuid.UUID, facts []*Fact, closedAt time.Time) error {
	// Group system_keys by system
	systemKeys := make(map[string][]string)
	for _, f := range facts {
		systemKeys[f.System] = append(systemKeys[f.System], f.SystemKey)
	}

	// For each system in batch, close facts not in the batch
	for system, keys := range systemKeys {
		if err := g.closeFactsNotInSystem(ctx, tenantUUID, system, keys, closedAt); err != nil {
			return fmt.Errorf("failed to close facts for system %q: %w", system, err)
		}
	}

	return nil
}

func (g *graph) closeFactsNotInSystem(ctx context.Context, tenantUUID uuid.UUID, system string, keys []string, closedAt time.Time) error {
	if keys == nil {
		keys = []string{}
	}

	query := `
		UPDATE knowledgegraph_facts
		SET valid_at = tstzrange(lower(valid_at), @closed_at)
		WHERE tenant_uuid = @tenant_uuid
		  AND system = @system
		  AND upper(valid_at) IS NULL
		  AND system_key != ALL(@keys::text[])`

	args := pgx.NamedArgs{
		"tenant_uuid": tenantUUID,
		"closed_at":   closedAt,
		"system":      system,
		"keys":        keys,
	}

	_, err := g.pool.Exec(ctx, query, args)
	return err
}

func (g *graph) upsertFact(ctx context.Context, tx pgx.Tx, f *Fact, now time.Time) error {
	// Get current fact if exists with properties in single query
	current, err := g.getCurrentFact(ctx, tx, f.TenantUUID, f.System, f.SystemKey)
	if err != nil && err != pgx.ErrNoRows {
		return fmt.Errorf("failed to get current fact: %w", err)
	}

	// If no current fact, insert new
	if err == pgx.ErrNoRows {
		return g.insertFact(ctx, tx, f, now)
	}

	// Check if changed
	if !g.factChanged(current, f) {
		return nil // No-op
	}

	// Close current validity
	if err := g.closeFactValidity(ctx, tx, current.ID, now); err != nil {
		return fmt.Errorf("failed to close fact validity: %w", err)
	}

	// Insert new version
	return g.insertFact(ctx, tx, f, now)
}

// buildGetCurrentFactSQL builds the SQL query for getCurrentFact.
func buildGetCurrentFactSQL(tenantUUID uuid.UUID, system, systemKey string) (string, pgx.NamedArgs) {
	query := `
		SELECT
			f.fact_id,
			f.tenant_uuid,
			f.system,
			f.system_key,
			f.valid_at,
			COALESCE(
				array_agg((ki.prop_type, ki.prop_value) ORDER BY ki.prop_type, ki.prop_value)
				FILTER (WHERE ki.prop_type IS NOT NULL),
				ARRAY[]::record[]
			) as properties
		FROM knowledgegraph_facts f
		LEFT JOIN knowledgegraph_properties ki ON f.fact_id = ki.fact_id
		WHERE f.tenant_uuid = @tenant_uuid
		  AND f.system = @system
		  AND f.system_key = @system_key
		  AND upper(f.valid_at) IS NULL
		GROUP BY f.fact_id, f.tenant_uuid, f.system, f.system_key, f.valid_at`

	args := pgx.NamedArgs{
		"tenant_uuid": tenantUUID,
		"system":      system,
		"system_key":  systemKey,
	}

	return query, args
}

func (g *graph) getCurrentFact(ctx context.Context, tx pgx.Tx, tenantUUID uuid.UUID, system, systemKey string) (*Fact, error) {
	// Single query with properties aggregated
	query, args := buildGetCurrentFactSQL(tenantUUID, system, systemKey)

	var f Fact
	var validAt pgtype.Range[pgtype.Timestamptz]
	var properties []struct {
		Type  string
		Value string
	}

	err := tx.QueryRow(ctx, query, args).Scan(
		&f.ID, &f.TenantUUID, &f.System, &f.SystemKey, &validAt, &properties,
	)
	if err != nil {
		return nil, err
	}

	// Parse validity range
	if validAt.Valid {
		if validAt.Lower.Valid {
			f.ValidFrom = validAt.Lower.Time
		}
		if validAt.Upper.Valid {
			f.ValidTo = &validAt.Upper.Time
		}
	}

	// Convert properties
	f.Properties = make([]Property, len(properties))
	for i, prop := range properties {
		f.Properties[i] = Property{Type: prop.Type, Value: prop.Value}
	}

	return &f, nil
}

func (g *graph) factChanged(current, new *Fact) bool {
	// Compare properties as sets (order-independent)
	if len(current.Properties) != len(new.Properties) {
		return true
	}

	// Sort both property slices to enable comparison
	// Clone to avoid modifying the original slices
	currentSorted := slices.Clone(current.Properties)
	newSorted := slices.Clone(new.Properties)

	slices.SortFunc(currentSorted, func(a, b Property) int {
		if a.Type != b.Type {
			if a.Type < b.Type {
				return -1
			}
			return 1
		}
		if a.Value < b.Value {
			return -1
		}
		if a.Value > b.Value {
			return 1
		}
		return 0
	})

	slices.SortFunc(newSorted, func(a, b Property) int {
		if a.Type != b.Type {
			if a.Type < b.Type {
				return -1
			}
			return 1
		}
		if a.Value < b.Value {
			return -1
		}
		if a.Value > b.Value {
			return 1
		}
		return 0
	})

	// Compare sorted properties
	for i := range currentSorted {
		if currentSorted[i] != newSorted[i] {
			return true
		}
	}

	return false
}

func (g *graph) closeFactValidity(ctx context.Context, tx pgx.Tx, factID int64, closedAt time.Time) error {
	query := `
		UPDATE knowledgegraph_facts
		SET valid_at = tstzrange(lower(valid_at), @closed_at)
		WHERE fact_id = @fact_id`

	args := pgx.NamedArgs{
		"fact_id":   factID,
		"closed_at": closedAt,
	}

	_, err := tx.Exec(ctx, query, args)
	return err
}

func (g *graph) insertFact(ctx context.Context, tx pgx.Tx, f *Fact, validFrom time.Time) error {
	// Insert fact
	query := `
		INSERT INTO knowledgegraph_facts (tenant_uuid, system, system_key, valid_at)
		VALUES (@tenant_uuid, @system, @system_key, tstzrange(@valid_from, NULL))
		RETURNING fact_id`

	args := pgx.NamedArgs{
		"tenant_uuid": f.TenantUUID,
		"system":      f.System,
		"system_key":  f.SystemKey,
		"valid_from":  validFrom,
	}

	var factID int64
	err := tx.QueryRow(ctx, query, args).Scan(&factID)
	if err != nil {
		return fmt.Errorf("failed to insert fact: %w", err)
	}

	// Insert properties using batch
	if len(f.Properties) > 0 {
		batch := &pgx.Batch{}
		for _, prop := range f.Properties {
			batch.Queue(
				`INSERT INTO knowledgegraph_properties (fact_id, prop_type, prop_value)
				 VALUES (@fact_id, @prop_type, @prop_value)`,
				pgx.NamedArgs{
					"fact_id":    factID,
					"prop_type":  prop.Type,
					"prop_value": prop.Value,
				},
			)
		}

		br := tx.SendBatch(ctx, batch)
		defer br.Close()

		for range f.Properties {
			if _, err := br.Exec(); err != nil {
				return fmt.Errorf("failed to insert property: %w", err)
			}
		}
	}

	f.ID = factID
	return nil
}

// buildQuerySQL builds the SQL query and args for Query.
func (g *graph) buildQuerySQL(q *Query, tenantUUID uuid.UUID) (string, pgx.NamedArgs) {
	// Build WHERE clause
	where := []string{"f.tenant_uuid = @tenant_uuid"}
	args := pgx.NamedArgs{"tenant_uuid": tenantUUID}

	if q.System != "" {
		where = append(where, "f.system = @system")
		args["system"] = q.System
	}

	if len(q.SystemKeys) > 0 {
		where = append(where, "f.system_key = ANY(@system_keys)")
		args["system_keys"] = q.SystemKeys
	}

	validAt := time.Now()
	if q.ValidAt != nil {
		validAt = *q.ValidAt
	}
	where = append(where, "f.valid_at @> @valid_at::timestamptz")
	args["valid_at"] = validAt

	whereClause := ""
	if len(where) > 0 {
		whereClause = "WHERE " + where[0]
		for i := 1; i < len(where); i++ {
			whereClause += " AND " + where[i]
		}
	}

	// Single query with properties aggregated - no N+1
	var query string
	if len(q.Properties) > 0 {
		// Filter by properties with JOIN
		// Use unnest to properly match (type, value) pairs (not Cartesian product)
		query = `
			SELECT
				f.fact_id,
				f.tenant_uuid,
				f.system,
				f.system_key,
				f.valid_at,
				COALESCE(
					array_agg((ki.prop_type, ki.prop_value) ORDER BY ki.prop_type, ki.prop_value),
					ARRAY[]::record[]
				) as properties
			FROM knowledgegraph_facts f
			JOIN knowledgegraph_properties ki_filter
				ON f.fact_id = ki_filter.fact_id
				AND (ki_filter.prop_type, ki_filter.prop_value) IN (
					SELECT * FROM unnest(@prop_types::text[], @prop_values::text[])
				)
			LEFT JOIN knowledgegraph_properties ki ON f.fact_id = ki.fact_id
			%s
			GROUP BY f.fact_id, f.tenant_uuid, f.system, f.system_key, f.valid_at
			ORDER BY f.system, f.system_key`
		query = fmt.Sprintf(query, whereClause)

		propTypes := make([]string, len(q.Properties))
		propValues := make([]string, len(q.Properties))
		for i, prop := range q.Properties {
			propTypes[i] = prop.Type
			propValues[i] = prop.Value
		}
		args["prop_types"] = propTypes
		args["prop_values"] = propValues
	} else {
		// Query without property filter
		query = fmt.Sprintf(`
			SELECT
				f.fact_id,
				f.tenant_uuid,
				f.system,
				f.system_key,
				f.valid_at,
				COALESCE(
					array_agg((ki.prop_type, ki.prop_value) ORDER BY ki.prop_type, ki.prop_value)
					FILTER (WHERE ki.prop_type IS NOT NULL),
					ARRAY[]::record[]
				) as properties
			FROM knowledgegraph_facts f
			LEFT JOIN knowledgegraph_properties ki ON f.fact_id = ki.fact_id
			%s
			GROUP BY f.fact_id, f.tenant_uuid, f.system, f.system_key, f.valid_at
			ORDER BY f.system, f.system_key`, whereClause)
	}

	return query, args
}

func (g *graph) Query(ctx context.Context, q *Query, opts ...QueryOption) (iter.Seq2[*Fact, error], *QueryStats, error) {
	start := time.Now()
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	// Apply options
	cfg := &QueryConfig{}
	for _, opt := range opts {
		opt(cfg)
	}

	stats := &QueryStats{}

	// Build query once for both execution and EXPLAIN
	query, args := g.buildQuerySQL(q, tenantUUID)

	seq := func(yield func(*Fact, error) bool) {
		rows, err := g.pool.Query(ctx, query, args)
		if err != nil {
			yield(nil, fmt.Errorf("failed to query facts: %w", err))
			stats.Duration = time.Since(start)
			return
		}
		defer rows.Close()

		for rows.Next() {
			f, err := scanFactWithProperties(rows)
			if err != nil {
				yield(nil, err)
				stats.Duration = time.Since(start)
				return
			}

			stats.NumResults++
			if !yield(f, nil) {
				stats.Duration = time.Since(start)
				return
			}
		}

		if err := rows.Err(); err != nil {
			yield(nil, fmt.Errorf("error iterating rows: %w", err))
		}

		stats.Duration = time.Since(start)
	}

	// Run EXPLAIN if requested (uses same query as execution)
	if cfg.Explain {
		stats.Explain = make(map[string][]string)
		explainQuery := "EXPLAIN (ANALYZE, BUFFERS) " + query
		rows, err := g.pool.Query(ctx, explainQuery, args)
		if err == nil {
			var lines []string
			for rows.Next() {
				var line string
				rows.Scan(&line)
				lines = append(lines, line)
			}
			rows.Close()
			stats.Explain["query"] = lines
		}
	}

	return seq, stats, nil
}

// buildQueryLinkedHistorySQL builds the SQL query and args for QueryLinkedHistory.
//
// Performance note: The recursive CTE can do seq scans on large tables when
// the query planner underestimates result set sizes. Mitigation strategies:
//
//  1. Run ANALYZE regularly (updates statistics, helps planner)
//  2. Consider covering index: CREATE INDEX ON knowledgegraph_properties (prop_type, prop_value) INCLUDE (fact_id)
//  3. For very large datasets (100k+ facts), consider limiting depth or using materialized results
//
// Current depth limit: 3 (intentionally shallow - graphs shouldn't rely on deep transitive links).
func (g *graph) buildQueryLinkedHistorySQL(tenantUUID uuid.UUID, identType, identValue string, allowedJoinTypes []string, cfg *QueryLinkedHistoryConfig) (string, pgx.NamedArgs) {
	args := pgx.NamedArgs{
		"tenant_uuid": tenantUUID,
		"prop_type":   identType,
		"prop_value":  identValue,
		"start":       cfg.TimeStart,
		"end":         cfg.TimeEnd,
		"max_facts":   cfg.MaxFacts + 1, // Fetch one extra to detect limit
	}

	// Add allowed join types to args if specified
	allowedTypesFilter := ""
	if len(allowedJoinTypes) > 0 {
		args["allowed_types"] = allowedJoinTypes
		allowedTypesFilter = "AND ki1.prop_type = ANY(@allowed_types)"
	}

	query := fmt.Sprintf(`
		WITH RECURSIVE source_facts AS (
			-- Get all facts (across all versions/systems) with this property
			SELECT f.fact_id, f.valid_at
			FROM knowledgegraph_facts f
			JOIN knowledgegraph_properties ki ON f.fact_id = ki.fact_id
			WHERE ki.prop_type = @prop_type AND ki.prop_value = @prop_value
			  AND f.tenant_uuid = @tenant_uuid
			  AND f.valid_at && tstzrange(@start, @end)
		),
		linked AS (
			-- Base case: all source fact versions
			SELECT sf.fact_id, sf.valid_at, 0 AS depth
			FROM source_facts sf

			UNION

			-- Recursive: find temporally overlapping linked facts
			SELECT DISTINCT
				f.fact_id,
				f.valid_at,
				l.depth + 1
			FROM linked l
			JOIN knowledgegraph_properties ki1 ON l.fact_id = ki1.fact_id
			JOIN knowledgegraph_properties ki2
				ON ki1.prop_type = ki2.prop_type
				AND ki1.prop_value = ki2.prop_value
				%s
			JOIN knowledgegraph_facts f ON ki2.fact_id = f.fact_id
			WHERE f.tenant_uuid = @tenant_uuid
			  AND f.valid_at && l.valid_at
			  AND f.valid_at && tstzrange(@start, @end)
			  AND l.depth < 3
		)
		-- Final select with properties aggregated (no N+1)
		SELECT
			f.fact_id,
			f.tenant_uuid,
			f.system,
			f.system_key,
			f.valid_at,
			COALESCE(
				array_agg((ki.prop_type, ki.prop_value) ORDER BY ki.prop_type, ki.prop_value),
				ARRAY[]::record[]
			) as properties
		FROM linked l
		JOIN knowledgegraph_facts f ON l.fact_id = f.fact_id
		LEFT JOIN knowledgegraph_properties ki ON f.fact_id = ki.fact_id
		WHERE f.fact_id NOT IN (SELECT fact_id FROM source_facts)
		GROUP BY f.fact_id, f.tenant_uuid, f.system, f.system_key, f.valid_at
		ORDER BY lower(f.valid_at), f.system, f.system_key
		LIMIT @max_facts`, allowedTypesFilter)

	return query, args
}

func (g *graph) QueryLinkedHistory(ctx context.Context, identType, identValue string, allowedJoinTypes []string, opts ...QueryLinkedHistoryOption) ([]*LinkedPeriod, *QueryStats, error) {
	start := time.Now()
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	stats := &QueryStats{}

	// Validate allowedJoinTypes is not empty
	if len(allowedJoinTypes) == 0 {
		stats.Duration = time.Since(start)
		return nil, stats, fmt.Errorf("allowedJoinTypes cannot be empty (specify which property types can create links, e.g., [\"hostname\", \"serial\"])")
	}

	// Apply options with defaults
	now := time.Now()
	cfg := &QueryLinkedHistoryConfig{
		TimeStart:  now.Add(-14 * 24 * time.Hour), // Default: 14 days ago
		TimeEnd:    now,
		MaxFacts:   1_000, // Default: 1k facts
		MaxPeriods: 100,   // Default: 100 periods
		Explain:    false,
	}
	for _, opt := range opts {
		opt(cfg)
	}

	// Build query with time range and join type filters
	query, args := g.buildQueryLinkedHistorySQL(tenantUUID, identType, identValue, allowedJoinTypes, cfg)

	// Execute query and materialize results
	rows, err := g.pool.Query(ctx, query, args)
	if err != nil {
		stats.Duration = time.Since(start)
		return nil, stats, fmt.Errorf("failed to query linked facts: %w", err)
	}
	defer rows.Close()

	facts := []*Fact{}
	for rows.Next() {
		f, err := scanFactWithProperties(rows)
		if err != nil {
			stats.Duration = time.Since(start)
			return nil, stats, fmt.Errorf("failed to scan fact: %w", err)
		}
		facts = append(facts, f)
	}

	if err := rows.Err(); err != nil {
		stats.Duration = time.Since(start)
		return nil, stats, fmt.Errorf("error iterating rows: %w", err)
	}

	// Check if we hit the fact limit (we fetched MaxFacts+1 to detect this)
	if len(facts) > cfg.MaxFacts {
		stats.Duration = time.Since(start)
		stats.LimitReached = true
		stats.LimitType = "facts"
		return nil, stats, fmt.Errorf("%w: found >%d facts (try narrowing time range from %s to %s, or reducing allowedJoinTypes %v)",
			ErrTooManyResults, cfg.MaxFacts, cfg.TimeStart.Format(time.RFC3339), cfg.TimeEnd.Format(time.RFC3339), allowedJoinTypes)
	}

	// Group facts into temporal periods
	periods := buildLinkedPeriods(facts)

	// Check if we exceeded period limit
	if len(periods) > cfg.MaxPeriods {
		stats.Duration = time.Since(start)
		stats.LimitReached = true
		stats.LimitType = "periods"
		return nil, stats, fmt.Errorf("%w: computed >%d periods from %d facts (try narrowing time range from %s to %s)",
			ErrTooManyResults, cfg.MaxPeriods, len(facts), cfg.TimeStart.Format(time.RFC3339), cfg.TimeEnd.Format(time.RFC3339))
	}

	stats.NumResults = len(periods)

	// Run EXPLAIN if requested
	if cfg.Explain {
		stats.Explain = make(map[string][]string)
		explainQuery := "EXPLAIN (ANALYZE, BUFFERS) " + query
		explainRows, err := g.pool.Query(ctx, explainQuery, args)
		if err == nil {
			var lines []string
			for explainRows.Next() {
				var line string
				explainRows.Scan(&line)
				lines = append(lines, line)
			}
			explainRows.Close()
			stats.Explain["query_linked"] = lines
		}
	}

	stats.Duration = time.Since(start)
	return periods, stats, nil
}

// scanFactWithProperties scans a fact row with properties already aggregated.
// No additional queries - all data comes from the initial JOIN with array_agg.
func scanFactWithProperties(rows pgx.Rows) (*Fact, error) {
	var f Fact
	var validAt pgtype.Range[pgtype.Timestamptz]
	var properties []struct {
		Type  string
		Value string
	}

	if err := rows.Scan(&f.ID, &f.TenantUUID, &f.System, &f.SystemKey, &validAt, &properties); err != nil {
		return nil, fmt.Errorf("failed to scan fact: %w", err)
	}

	// Parse validity range
	if validAt.Valid {
		if validAt.Lower.Valid {
			f.ValidFrom = validAt.Lower.Time
		}
		if validAt.Upper.Valid {
			f.ValidTo = &validAt.Upper.Time
		}
	}

	// Convert properties from aggregated array
	f.Properties = make([]Property, len(properties))
	for i, prop := range properties {
		f.Properties[i] = Property{Type: prop.Type, Value: prop.Value}
	}

	return &f, nil
}

// explainInsertQuery runs EXPLAIN ANALYZE on sample insert query for debugging.
func (g *graph) explainInsertQuery(ctx context.Context, sampleFact *Fact, explain map[string][]string) {
	// EXPLAIN getCurrentFact query (same query used in upsertFact)
	query, args := buildGetCurrentFactSQL(sampleFact.TenantUUID, sampleFact.System, sampleFact.SystemKey)
	explainQuery := "EXPLAIN (ANALYZE, BUFFERS) " + query

	rows, err := g.pool.Query(ctx, explainQuery, args)
	if err == nil {
		var lines []string
		for rows.Next() {
			var line string
			rows.Scan(&line)
			lines = append(lines, line)
		}
		rows.Close()
		explain["getCurrentFact"] = lines
	}
}

// buildLinkedPeriods groups facts into temporal periods showing when the set of linked facts changed.
// Each period represents a stable time range during which the same set of facts were linked.
// Uses a sweep line algorithm for O(n log n + m) complexity where n=facts, m=boundaries.
func buildLinkedPeriods(facts []*Fact) []*LinkedPeriod {
	if len(facts) == 0 {
		return []*LinkedPeriod{}
	}

	// Collect all temporal boundaries (ValidFrom and ValidTo from all facts)
	// Estimate capacity: each fact has 1-2 boundaries
	boundaries := make([]time.Time, 0, len(facts)*2)
	for _, f := range facts {
		boundaries = append(boundaries, f.ValidFrom)
		if f.ValidTo != nil {
			boundaries = append(boundaries, *f.ValidTo)
		}
	}

	// Sort and deduplicate boundaries in single pass
	slices.SortFunc(boundaries, func(a, b time.Time) int {
		if a.Before(b) {
			return -1
		}
		if a.After(b) {
			return 1
		}
		return 0
	})

	// Deduplicate: keep only unique timestamps
	if len(boundaries) > 0 {
		j := 0
		for i := 1; i < len(boundaries); i++ {
			if !boundaries[i].Equal(boundaries[j]) {
				j++
				boundaries[j] = boundaries[i]
			}
		}
		boundaries = boundaries[:j+1]
	}

	// Sort facts by ValidFrom for sweep line algorithm
	sortedFacts := make([]*Fact, len(facts))
	copy(sortedFacts, facts)
	slices.SortFunc(sortedFacts, func(a, b *Fact) int {
		if a.ValidFrom.Before(b.ValidFrom) {
			return -1
		}
		if a.ValidFrom.After(b.ValidFrom) {
			return 1
		}
		return 0
	})

	// Sweep line algorithm: maintain active facts at each boundary
	periods := make([]*LinkedPeriod, 0, len(boundaries))
	active := make([]*Fact, 0, len(facts)) // Pre-allocate max capacity
	factIdx := 0

	for i := 0; i < len(boundaries); i++ {
		t := boundaries[i]

		// Remove facts that ended before or at this boundary
		// Use manual filtering to avoid allocation from slices.DeleteFunc
		n := 0
		for _, f := range active {
			if f.ValidTo == nil || t.Before(*f.ValidTo) {
				active[n] = f
				n++
			}
		}
		active = active[:n]

		// Add facts that start at or before this boundary
		for factIdx < len(sortedFacts) && !sortedFacts[factIdx].ValidFrom.After(t) {
			active = append(active, sortedFacts[factIdx])
			factIdx++
		}

		// Create period if there are active facts
		if len(active) > 0 {
			// Copy active facts to new slice
			periodFacts := make([]*Fact, len(active))
			copy(periodFacts, active)

			period := &LinkedPeriod{
				Start: t,
				Facts: periodFacts,
			}

			// Set end time (nil if this is the last boundary)
			if i < len(boundaries)-1 {
				end := boundaries[i+1]
				period.End = &end
			}

			periods = append(periods, period)
		}
	}

	return periods
}

// factOverlapsPeriod checks if a fact's validity overlaps with the given period [start, end).
func factOverlapsPeriod(f *Fact, periodStart time.Time, periodEnd *time.Time) bool {
	// Fact's validity: [f.ValidFrom, f.ValidTo)
	// Period: [periodStart, periodEnd)

	// Fact starts before period ends (or period has no end)
	if periodEnd != nil && !f.ValidFrom.Before(*periodEnd) {
		return false
	}

	// Fact ends after period starts (or fact has no end)
	if f.ValidTo != nil && !periodStart.Before(*f.ValidTo) {
		return false
	}

	return true
}

// getCurrentFactsBulk fetches all current facts for the given batch in a single query.
// This is significantly more efficient than fetching facts one-by-one (N queries).
// Returns a map keyed by "system\x00system_key" for O(1) lookup.
func (g *graph) getCurrentFactsBulk(ctx context.Context, tx pgx.Tx, tenantUUID uuid.UUID, facts []*Fact) (map[string]*Fact, error) {
	if len(facts) == 0 {
		return make(map[string]*Fact), nil
	}

	// Build lists of systems and system_keys for the query
	systemKeys := make([]string, len(facts))
	for i, f := range facts {
		systemKeys[i] = f.SystemKey
	}

	// Fetch all current facts in ONE query using ANY operator
	query := `
		SELECT
			f.fact_id,
			f.tenant_uuid,
			f.system,
			f.system_key,
			f.valid_at,
			COALESCE(
				array_agg((ki.prop_type, ki.prop_value) ORDER BY ki.prop_type, ki.prop_value)
				FILTER (WHERE ki.prop_type IS NOT NULL),
				ARRAY[]::record[]
			) as properties
		FROM knowledgegraph_facts f
		LEFT JOIN knowledgegraph_properties ki ON f.fact_id = ki.fact_id
		WHERE f.tenant_uuid = @tenant_uuid
		  AND f.system = @system
		  AND f.system_key = ANY(@system_keys)
		  AND upper(f.valid_at) IS NULL
		GROUP BY f.fact_id, f.tenant_uuid, f.system, f.system_key, f.valid_at`

	args := pgx.NamedArgs{
		"tenant_uuid": tenantUUID,
		"system":      facts[0].System, // Assume all facts are same system (slurm)
		"system_keys": systemKeys,
	}

	rows, err := tx.Query(ctx, query, args)
	if err != nil {
		return nil, fmt.Errorf("failed to query current facts: %w", err)
	}
	defer rows.Close()

	result := make(map[string]*Fact)
	for rows.Next() {
		var f Fact
		var validAt pgtype.Range[pgtype.Timestamptz]
		var properties []struct {
			Type  string
			Value string
		}

		err := rows.Scan(&f.ID, &f.TenantUUID, &f.System, &f.SystemKey, &validAt, &properties)
		if err != nil {
			return nil, fmt.Errorf("failed to scan fact: %w", err)
		}

		// Parse validity range
		if validAt.Valid {
			if validAt.Lower.Valid {
				f.ValidFrom = validAt.Lower.Time
			}
			if validAt.Upper.Valid {
				f.ValidTo = &validAt.Upper.Time
			}
		}

		// Convert properties
		f.Properties = make([]Property, len(properties))
		for i, prop := range properties {
			f.Properties[i] = Property{Type: prop.Type, Value: prop.Value}
		}

		key := f.System + "\x00" + f.SystemKey
		result[key] = &f
	}

	return result, rows.Err()
}

// closeFactsBulk closes multiple facts in a single UPDATE query.
// This is significantly more efficient than closing facts one-by-one (N queries).
func (g *graph) closeFactsBulk(ctx context.Context, tx pgx.Tx, factIDs []int64, closedAt time.Time) error {
	if len(factIDs) == 0 {
		return nil
	}

	query := `
		UPDATE knowledgegraph_facts
		SET valid_at = tstzrange(lower(valid_at), @closed_at)
		WHERE fact_id = ANY(@fact_ids)`

	args := pgx.NamedArgs{
		"fact_ids":  factIDs,
		"closed_at": closedAt,
	}

	_, err := tx.Exec(ctx, query, args)
	return err
}

// insertFactsBulk inserts multiple facts using batched queries and properties using COPY.
// This provides optimal performance for bulk inserts.
func (g *graph) insertFactsBulk(ctx context.Context, tx pgx.Tx, facts []*Fact, validFrom time.Time) error {
	if len(facts) == 0 {
		return nil
	}

	// Use a batch for all fact inserts
	batch := &pgx.Batch{}
	for _, f := range facts {
		batch.Queue(
			`INSERT INTO knowledgegraph_facts (tenant_uuid, system, system_key, valid_at)
			 VALUES (@tenant_uuid, @system, @system_key, tstzrange(@valid_from, NULL))
			 RETURNING fact_id`,
			pgx.NamedArgs{
				"tenant_uuid": f.TenantUUID,
				"system":      f.System,
				"system_key":  f.SystemKey,
				"valid_from":  validFrom,
			},
		)
	}

	// Execute fact inserts and collect IDs
	br := tx.SendBatch(ctx, batch)
	defer br.Close()

	factIDs := make([]int64, len(facts))
	for i := range facts {
		var factID int64
		if err := br.QueryRow().Scan(&factID); err != nil {
			return fmt.Errorf("failed to insert fact %d: %w", i, err)
		}
		factIDs[i] = factID
		facts[i].ID = factID
	}

	if err := br.Close(); err != nil {
		return fmt.Errorf("failed to close batch: %w", err)
	}

	// Now insert all properties in bulk using CopyFrom (most efficient)
	return g.insertPropertiesBulkCopy(ctx, tx, facts, factIDs)
}

// insertPropertiesBulkCopy uses PostgreSQL's COPY protocol for maximum insert performance.
// COPY is 2-5x faster than batched INSERTs for bulk data loading.
func (g *graph) insertPropertiesBulkCopy(ctx context.Context, tx pgx.Tx, facts []*Fact, factIDs []int64) error {
	// Count total properties
	totalProps := 0
	for _, f := range facts {
		totalProps += len(f.Properties)
	}

	if totalProps == 0 {
		return nil
	}

	// Build rows for COPY
	rows := make([][]interface{}, 0, totalProps)
	for i, f := range facts {
		for _, prop := range f.Properties {
			rows = append(rows, []interface{}{factIDs[i], prop.Type, prop.Value})
		}
	}

	// Use CopyFrom for bulk insert (fastest method in PostgreSQL)
	copyCount, err := tx.CopyFrom(
		ctx,
		pgx.Identifier{"knowledgegraph_properties"},
		[]string{"fact_id", "prop_type", "prop_value"},
		pgx.CopyFromRows(rows),
	)
	if err != nil {
		return fmt.Errorf("failed to copy properties: %w", err)
	}

	if int(copyCount) != totalProps {
		return fmt.Errorf("expected to copy %d properties but copied %d", totalProps, copyCount)
	}

	return nil
}
