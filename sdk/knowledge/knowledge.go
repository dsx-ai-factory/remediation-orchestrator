// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package knowledge provides temporal graph storage for module facts.
//
// Facts are versioned data points emitted by modules (slurm, gcp, screening, etc.).
// Nodes are implicit entities formed by shared properties across facts at points in time.
//
// The knowledge graph tracks:
//   - Temporal validity: each fact has a validity range
//   - Implicit linkage: facts link via shared typed properties (hostname, serial, etc.)
//   - Transitive closure: QueryLinkedHistory follows all transitive links across time
package knowledge

import (
	"context"
	"errors"
	"iter"
	"slices"
	"time"

	"github.com/google/uuid"
)

// ErrTooManyResults is returned when a query would exceed configured limits.
// Users should narrow the time range or use fewer allowedJoinTypes.
var ErrTooManyResults = errors.New("query would return too many results")

// ErrDuplicateKey is returned when an Insert batch contains duplicate (System, SystemKey) pairs.
// Each fact in a batch must have a unique (System, SystemKey) combination.
var ErrDuplicateKey = errors.New("duplicate key in batch")

// Property is a typed, queryable attribute of a fact.
// Properties can be used for filtering (via Query) and linking (via QueryLinkedHistory).
// Examples: hostname, serial, gcp_instance_id, slurm_state, slurm_reservation, partition.
type Property struct {
	Type  string
	Value string
}

// Fact represents a versioned data point from a module.
// Each fact has temporal validity and may link to other facts via shared properties.
type Fact struct {
	ID         int64      // Auto-generated, 0 for new facts
	TenantUUID uuid.UUID  // Resolved from context on insert; populated by read APIs.
	System     string     // Module name (e.g., "slurm", "gcp")
	SystemKey  string     // System-specific unique key (e.g., "cluster1:node001", "instance-123")
	ValidFrom  time.Time  // Start of validity (output only, set by Query)
	ValidTo    *time.Time // End of validity (output only, nil = currently valid)
	Properties []Property // Queryable attributes for filtering and linkage
}

// LinkedPeriod represents a temporal period during which a stable set of facts were linked.
// Returned by QueryLinked to show how the graph of linked facts evolved over time.
type LinkedPeriod struct {
	Start time.Time  // Period begins (inclusive)
	End   *time.Time // Period ends (exclusive, nil = ongoing)
	Facts []*Fact    // All facts valid during this period
}

// Systems returns the unique list of systems represented in this period.
// The returned slice is sorted alphabetically.
func (p *LinkedPeriod) Systems() []string {
	seen := make(map[string]bool)
	systems := []string{}
	for _, f := range p.Facts {
		if !seen[f.System] {
			seen[f.System] = true
			systems = append(systems, f.System)
		}
	}
	slices.Sort(systems)
	return systems
}

// FindBySystem returns all facts from the specified system in this period.
func (p *LinkedPeriod) FindBySystem(system string) []*Fact {
	var result []*Fact
	for _, f := range p.Facts {
		if f.System == system {
			result = append(result, f)
		}
	}
	return result
}

// HasSystem returns true if this period contains facts from the specified system.
func (p *LinkedPeriod) HasSystem(system string) bool {
	for _, f := range p.Facts {
		if f.System == system {
			return true
		}
	}
	return false
}

// Duration returns the length of this period. Returns 0 if the period is ongoing (End is nil).
func (p *LinkedPeriod) Duration() time.Duration {
	if p.End == nil {
		return 0
	}
	return p.End.Sub(p.Start)
}

// IsOngoing returns true if this period has no end time (ongoing).
func (p *LinkedPeriod) IsOngoing() bool {
	return p.End == nil
}

// InsertStats provides performance and debugging information for Insert operations.
type InsertStats struct {
	TotalDuration  time.Duration       // Total time for entire operation
	NumChunks      int                 // Number of transaction chunks
	NumFacts       int                 // Total facts processed
	ChunkDurations []time.Duration     // Duration per chunk
	Explain        map[string][]string // Optional EXPLAIN output by query type
}

// QueryStats provides performance and debugging information for query operations.
type QueryStats struct {
	Duration     time.Duration       // Total query duration
	NumResults   int                 // Number of results returned
	LimitReached bool                // True if a limit was hit
	LimitType    string              // "facts" or "periods" - which limit was hit
	Explain      map[string][]string // Optional EXPLAIN output by query type
}

// InsertConfig holds configuration for Insert operations.
type InsertConfig struct {
	Explain      bool
	FullSnapshot bool             // If true, close facts not in batch (per system)
	Clock        func() time.Time // Override clock for testing (default: time.Now)

	fullSnapshotSystem string
}

// QueryConfig holds configuration for Query operations.
type QueryConfig struct {
	Explain bool
}

// QueryLinkedHistoryConfig holds configuration for QueryLinkedHistory operations.
type QueryLinkedHistoryConfig struct {
	TimeStart  time.Time
	TimeEnd    time.Time
	MaxFacts   int // Maximum facts to return (default: 1,000)
	MaxPeriods int // Maximum periods to return (default: 100)
	Explain    bool
}

// InsertOption configures Insert behavior.
type InsertOption func(*InsertConfig)

// QueryOption configures Query behavior.
type QueryOption func(*QueryConfig)

// QueryLinkedHistoryOption configures QueryLinkedHistory behavior.
type QueryLinkedHistoryOption func(*QueryLinkedHistoryConfig)

// WithExplainInsert enables EXPLAIN ANALYZE for all queries during insert.
// Useful for debugging performance issues.
func WithExplainInsert() InsertOption {
	return func(c *InsertConfig) {
		c.Explain = true
	}
}

// WithFullSnapshot treats the insert batch as a complete snapshot of current state.
// Any facts for the same system(s) that are NOT in the batch will be closed.
// Use this for polling-based modules that send full state dumps (e.g., scontrol show nodes).
//
// Example:
//
//	Insert([node-1, node-2], WithFullSnapshot())
//	→ node-3 (from same system, not in batch) will be closed at insert time
//
// Only affects systems present in the batch. Other systems remain untouched.
func WithFullSnapshot() InsertOption {
	return func(c *InsertConfig) {
		c.FullSnapshot = true
	}
}

// WithFullSnapshotSystem treats the insert batch as the complete current state for one system.
func WithFullSnapshotSystem(system string) InsertOption {
	return func(c *InsertConfig) {
		c.FullSnapshot = true
		c.fullSnapshotSystem = system
	}
}

// WithClock overrides the clock used for timestamp generation.
// Useful for testing to avoid time.Sleep() and ensure deterministic timestamps.
// Default: time.Now
func WithClock(clock func() time.Time) InsertOption {
	return func(c *InsertConfig) {
		c.Clock = clock
	}
}

// WithExplainQuery enables EXPLAIN ANALYZE for the query.
// Useful for debugging performance issues.
func WithExplainQuery() QueryOption {
	return func(c *QueryConfig) {
		c.Explain = true
	}
}

// WithTimeRange limits QueryLinkedHistory to facts within the specified time range.
// Both start and end are required. Defaults to past 14 days if not specified.
func WithTimeRange(start, end time.Time) QueryLinkedHistoryOption {
	return func(c *QueryLinkedHistoryConfig) {
		c.TimeStart = start
		c.TimeEnd = end
	}
}

// WithMaxFacts sets the maximum number of facts QueryLinkedHistory will return.
// Returns ErrTooManyResults if exceeded. Default: 1,000.
func WithMaxFacts(max int) QueryLinkedHistoryOption {
	return func(c *QueryLinkedHistoryConfig) {
		c.MaxFacts = max
	}
}

// WithMaxPeriods sets the maximum number of periods QueryLinkedHistory will return.
// Returns ErrTooManyResults if exceeded. Default: 100.
func WithMaxPeriods(max int) QueryLinkedHistoryOption {
	return func(c *QueryLinkedHistoryConfig) {
		c.MaxPeriods = max
	}
}

// WithExplainLinkedHistory enables EXPLAIN ANALYZE for QueryLinkedHistory.
// Useful for debugging performance issues.
func WithExplainLinkedHistory() QueryLinkedHistoryOption {
	return func(c *QueryLinkedHistoryConfig) {
		c.Explain = true
	}
}

// Graph provides temporal graph storage and querying for module facts.
type Graph interface {
	// Insert adds or updates facts in the knowledge graph.
	//
	// This is the only way to add facts to the graph. The graph internally manages:
	//   - Change detection: Compares properties to detect actual changes
	//   - Temporal versioning: Closes validity on changed facts, inserts new versions
	//   - Run-length encoding: Unchanged facts preserve their validity range (no-op)
	//   - Transaction chunking: Processes 500 facts per transaction to avoid long-held locks
	//
	// Callers provide the current state of their facts. ValidFrom/ValidTo are ignored.
	// Each fact must have a unique (System, SystemKey) pair within the batch.
	//
	// Returns statistics about the operation including timing and optional EXPLAIN output.
	Insert(ctx context.Context, facts []*Fact, opts ...InsertOption) (*InsertStats, error)

	// Query returns facts matching the given criteria, with their complete properties.
	// Property pairs use MatchAny (OR) by default; set Query.PropertyMatch to
	// MatchAll (AND) to require every pair on the same fact. Empty property filters
	// impose no property restriction in either mode.
	// Results are returned as an iterator for memory efficiency.
	//
	// Returns an iterator and statistics about the query including optional EXPLAIN output.
	Query(ctx context.Context, q *Query, opts ...QueryOption) (iter.Seq2[*Fact, error], *QueryStats, error)

	// QueryLinkedHistory returns temporal periods showing how linked facts evolved over time.
	//
	// USE CASES:
	//   - Debugging: "What systems have been linked to this hostname?"
	//   - Investigation: "When did this node's linkage change?"
	//   - Small-scale exploratory queries (< 1k facts expected)
	//
	// NOT INTENDED FOR:
	//   - Batch processing entire datacenter
	//   - Continuous monitoring
	//   - Production data pipelines
	//   - Queries expecting > 1k facts
	//
	// For each fact that has the specified property:
	//   - Finds all facts sharing properties during overlapping time ranges
	//   - Follows transitive links (facts linked to linked facts, etc.)
	//   - Groups results into LinkedPeriods representing stable time ranges
	//
	// Example: QueryLinkedHistory(ctx, "hostname", "dgx-001", []string{"hostname", "serial"}) returns
	// periods showing which systems (slurm, gcp, bmc, screening) were linked to that hostname
	// via hostname or serial properties, and when linkage changed.
	//
	// The allowedJoinTypes parameter restricts which property types can create links.
	// This is required to prevent graph explosion from broad properties like "rack_id",
	// "partition", or "project_id". Be explicit about which property types should form valid links.
	//
	// Source facts (those with the queried property) are excluded from results.
	//
	// LIMITS:
	//   - MaxFacts: 1,000 (configurable via WithMaxFacts)
	//   - MaxPeriods: 100 (configurable via WithMaxPeriods)
	//   - Returns ErrTooManyResults if limits exceeded
	//   - To handle large results: narrow time range or paginate by adjusting WithTimeRange
	//
	// Options:
	//   - WithTimeRange: Limit to specific time window (default: past 14 days)
	//   - WithMaxFacts: Override default fact limit (default: 1,000)
	//   - WithMaxPeriods: Override default period limit (default: 100)
	//   - WithExplainLinkedHistory: Enable EXPLAIN ANALYZE for debugging
	//
	// Returns periods sorted by Start time, and query statistics.
	QueryLinkedHistory(ctx context.Context, identType, identValue string, allowedJoinTypes []string, opts ...QueryLinkedHistoryOption) ([]*LinkedPeriod, *QueryStats, error)
}

// PropertyMatchMode controls how Query combines property type/value pairs.
type PropertyMatchMode int

const (
	// MatchAny matches at least one supplied property pair (OR). It is the default.
	MatchAny PropertyMatchMode = iota
	// MatchAll requires every supplied property pair on the same fact (AND).
	MatchAll
)

// Query specifies search criteria for facts. System, SystemKeys, property
// filtering, and ValidAt are combined with AND logic. PropertyMatch controls
// how the individual property pairs are combined; its zero value preserves OR.
//
// For example, a query with state=DOWN and state=DRAIN in Properties matches
// either state with MatchAny, or requires both on the same fact with MatchAll.
// Repeated types with different values are supported. Repeating an identical
// pair has no additional effect. Empty Properties imposes no restriction in
// either mode, including facts with no properties.
type Query struct {
	System        string            // Filter by system (empty = all)
	SystemKeys    []string          // Filter by system keys (empty = all)
	Properties    []Property        // Exact type/value pairs (empty = all)
	PropertyMatch PropertyMatchMode // MatchAny (default) or MatchAll
	ValidAt       *time.Time        // Point in time (nil = now)
}
