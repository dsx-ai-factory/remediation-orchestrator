// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package noderegistry

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/metrics"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm/slurmutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

type NodeRegistryStore struct {
	pool           *pgxpool.Pool
	metrics        *metrics.Module
	syncRunBuffers *SyncRunBuffers
}

// SyncRunBuffers owns worker-local session state for atomic Node Registry syncs.
// Dynamic module instances on the same Temporal worker share one owner so
// session-pinned activities can exchange buffered pages.
type SyncRunBuffers struct {
	buffers sync.Map // syncRunBufferKey -> *syncRunBuffer
}

type syncRunBufferKey struct {
	tenantUUID string
	syncRunID  string
}

// syncRunBuffer holds per-batch node slices for one workflow run. Batches are keyed by
// index so Temporal activity retries replace rather than duplicate a batch.
type syncRunBuffer struct {
	mu      sync.Mutex
	batches map[int][]*DatacenterNode
}

// NewSyncRunBuffers creates an empty owner for worker-local atomic-sync buffers.
func NewSyncRunBuffers() *SyncRunBuffers {
	return &SyncRunBuffers{}
}

func NewNodeRegistryStore(pool *pgxpool.Pool, metrics *metrics.Module) *NodeRegistryStore {
	return newNodeRegistryStore(pool, metrics, nil)
}

func newNodeRegistryStore(pool *pgxpool.Pool, metrics *metrics.Module, syncRunBuffers *SyncRunBuffers) *NodeRegistryStore {
	if syncRunBuffers == nil {
		syncRunBuffers = NewSyncRunBuffers()
	}
	return &NodeRegistryStore{
		pool:           pool,
		metrics:        metrics,
		syncRunBuffers: syncRunBuffers,
	}
}

// rowToDatacenterNode converts a pgx.CollectableRow to a DatacenterNode. It is used by all of the functions below.
func (nrs *NodeRegistryStore) rowToDatacenterNode(row pgx.CollectableRow) (*DatacenterNode, error) {
	node := &DatacenterNode{
		Identifiers: make(map[string]*SystemNodeIdentifier),
	}

	var identifiersJson []byte
	var syncStatusStr *string
	var lastSyncedAt *time.Time
	var syncedBy *string

	err := row.Scan(
		&node.TenantUUID,
		&node.DatacenterNodeID,
		&node.ClusterID,
		&node.Hostname,
		&node.IP,
		&node.UpdatedAt,
		&node.Version,
		&identifiersJson,
		&node.Tags,
		&syncStatusStr,   // New sync status field
		&lastSyncedAt,    // New last synced at field
		&syncedBy,        // New synced by field
		&node.Categories, // New categories field
	)
	if err == nil {
		// Handle sync status fields
		if syncStatusStr != nil {
			node.Sync.Status = SyncStatus(*syncStatusStr)
		} else {
			node.Sync.Status = SyncStatusUnknown
		}

		node.Sync.LastSyncedAt = lastSyncedAt

		if syncedBy != nil {
			node.Sync.SyncedBy = *syncedBy
		}

		// Handle identifiers JSON
		var identifiers map[string]struct {
			DatacenterNodeID string           `json:"datacenter_node_id"`
			SystemName       string           `json:"system_name"`
			SystemNodeID     string           `json:"system_node_id"`
			UpdatedAt        pgtype.Timestamp `json:"updated_at"`
			Version          int              `json:"version"`
		}
		if err = json.Unmarshal(identifiersJson, &identifiers); err == nil {
			for _, identifier := range identifiers {
				node.Identifiers[identifier.SystemName] = &SystemNodeIdentifier{
					DatacenterNodeID: identifier.DatacenterNodeID,
					SystemName:       identifier.SystemName,
					SystemNodeID:     identifier.SystemNodeID,
					UpdatedAt:        identifier.UpdatedAt.Time,
					Version:          identifier.Version,
				}
			}
		}
	}
	if err != nil {
		return nil, fmt.Errorf("failed to scan row: %w", err)
	}

	return node, nil
}

type SetNodeIdentifiersArgs struct {
	Nodes      []*DatacenterNode
	SyncSource string // Source of the sync operation (syncnoderegistry, dangerous_insert etc.)
}

type SetNodeIdentifiersResult struct{}

// TODO (@ichiles, @rajkumars, @mvernikovski, @bwillis): collaborate on a more db-query-efficient way of doing all of this,
// instead of making 2 queries minimum per node to insert/update.
func (nrs *NodeRegistryStore) SetNodeIdentifiers(ctx context.Context, args SetNodeIdentifiersArgs) (*SetNodeIdentifiersResult, error) {
	if args.SyncSource == "" {
		args.SyncSource = SyncSourceNodeRegistry
	}

	tx, err := nrs.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to start transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	if err := nrs.processNodesInTx(ctx, tx, args.Nodes, args.SyncSource); err != nil {
		return nil, err
	}

	return &SetNodeIdentifiersResult{}, tx.Commit(ctx)
}

// processNodesInTx handles the per-node insert/update logic within an existing transaction.
// Shared by SetNodeIdentifiers (tests and direct store callers) and CommitBufferedNodes (workflow session sync).
func (nrs *NodeRegistryStore) processNodesInTx(ctx context.Context, tx pgx.Tx, nodes []*DatacenterNode, syncSource string) error {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	for _, node := range nodes {
		node.Sync.Status = SyncStatusCurrent
		node.Sync.SyncedBy = syncSource
	}

	for _, node := range nodes {
		if validateErr := validateTags(node.Tags); validateErr != nil {
			return fmt.Errorf("invalid tags for node %s: %w", node.DatacenterNodeID, validateErr)
		}
		node.Categories = validateCategories(node.Categories)

		insertRequired, version, versionErr := nrs.getNodeVersionToInsert(ctx, tx, node)
		if versionErr != nil {
			return fmt.Errorf("failed to get node version to insert: %w", versionErr)
		}

		if insertRequired {
			tags := node.Tags
			if tags == nil {
				tags = []string{}
			}

			_, err := tx.Exec(ctx, `
	INSERT INTO datacenter_nodes (tenant_uuid, datacenter_node_id, hostname, cluster_id, ip, updated_at, version, tags, sync_status, last_synced_at, synced_by, categories)
	VALUES (@tenant_uuid, @datacenter_node_id, @hostname, @cluster_id, @ip, now(), @version, @tags, @sync_status, now(), @synced_by, @categories)`,
				pgx.NamedArgs{
					"tenant_uuid":        tenantUUID,
					"datacenter_node_id": node.DatacenterNodeID,
					"hostname":           node.Hostname,
					"cluster_id":         node.ClusterID,
					"ip":                 node.IP,
					"version":            version,
					"tags":               tags,
					"sync_status":        node.Sync.Status.String(),
					"synced_by":          node.Sync.SyncedBy,
					"categories":         node.Categories,
				})
			if err != nil {
				return fmt.Errorf("failed to upsert node %s: %w", node.DatacenterNodeID, err)
			}
		} else {
			_, err := tx.Exec(ctx, `
				UPDATE datacenter_nodes
				SET sync_status = @sync_status, last_synced_at = now(), synced_by = @synced_by
				WHERE tenant_uuid = @tenant_uuid
				AND datacenter_node_id = @datacenter_node_id
				AND version = (SELECT MAX(version) FROM datacenter_nodes WHERE tenant_uuid = @tenant_uuid AND datacenter_node_id = @datacenter_node_id)`,
				pgx.NamedArgs{
					"tenant_uuid":        tenantUUID,
					"datacenter_node_id": node.DatacenterNodeID,
					"sync_status":        node.Sync.Status.String(),
					"synced_by":          node.Sync.SyncedBy,
				})
			if err != nil {
				return fmt.Errorf("failed to update sync status for node %s: %w", node.DatacenterNodeID, err)
			}
		}

		_, err := tx.Exec(ctx, `
			UPDATE datacenter_nodes
			SET sync_status = @sync_status_stale
			WHERE tenant_uuid = @tenant_uuid
			AND datacenter_node_id = @datacenter_node_id
			AND version < (SELECT MAX(version) FROM datacenter_nodes WHERE tenant_uuid = @tenant_uuid AND datacenter_node_id = @datacenter_node_id)`,
			pgx.NamedArgs{
				"tenant_uuid":        tenantUUID,
				"datacenter_node_id": node.DatacenterNodeID,
				"sync_status_stale":  SyncStatusStale.String(),
			})
		if err != nil {
			return fmt.Errorf("failed to mark old versions as stale for node %s: %w", node.DatacenterNodeID, err)
		}

		for systemName, identifier := range node.Identifiers {
			if identifier.SystemNodeID == "" {
				nrs.metrics.IncrementIntCounter(ctx, metrics.IncrementIntCounterArgs{
					CounterName:    MetricNodeRegistryEmptySystemNodeIDTotal,
					IncrementValue: 1,
				})
				continue
			}

			insertRequired, version, sysErr := nrs.getSystemNodeIdentifierVersionToInsert(ctx, tx, node, systemName)
			if sysErr != nil {
				return fmt.Errorf("failed to get system node identifier version to insert: %w", sysErr)
			}
			if insertRequired {
				_, err := tx.Exec(ctx, `
					INSERT INTO datacenter_node_identifiers (tenant_uuid, datacenter_node_id, system_name, system_node_id, updated_at, version)
					VALUES (@tenant_uuid, @datacenter_node_id, @system_name, @system_node_id, now(), @version)`,
					pgx.NamedArgs{
						"tenant_uuid":        tenantUUID,
						"datacenter_node_id": node.DatacenterNodeID,
						"system_name":        systemName,
						"system_node_id":     identifier.SystemNodeID,
						"version":            version,
					})
				if err != nil {
					return fmt.Errorf("failed to upsert system identifier for node %s in system %s: %w",
						node.DatacenterNodeID, systemName, err)
				}
			}
		}
	}

	return nil
}

// --- Session-based buffering for atomic sync ---

type (
	BufferNodesArgs struct {
		SyncRunID  string
		BatchIndex int
		Nodes      []*DatacenterNode
	}
	BufferNodesResult struct{}
)

// BufferNodes stores one batch under SyncRunID and BatchIndex in worker-local memory.
// Used within a Temporal session so all batches accumulate on the same worker.
// BatchIndex makes retries idempotent: the same index is replaced, not appended twice.
func (nrs *NodeRegistryStore) BufferNodes(ctx context.Context, args BufferNodesArgs) (*BufferNodesResult, error) {
	if args.BatchIndex < 0 {
		return nil, fmt.Errorf("invalid batch index %d", args.BatchIndex)
	}
	key := syncRunBufferKey{
		tenantUUID: tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID).String(),
		syncRunID:  args.SyncRunID,
	}
	bufAny, _ := nrs.syncRunBuffers.buffers.LoadOrStore(key, &syncRunBuffer{
		batches: make(map[int][]*DatacenterNode),
	})
	buf := bufAny.(*syncRunBuffer)
	buf.mu.Lock()
	defer buf.mu.Unlock()
	// Copy so later mutations to args.Nodes do not affect the committed snapshot.
	buf.batches[args.BatchIndex] = append([]*DatacenterNode(nil), args.Nodes...)
	return &BufferNodesResult{}, nil
}

type (
	CommitBufferedNodesArgs struct {
		SyncRunID  string
		SyncSource string
	}
	CommitBufferedNodesResult struct{}
)

// CommitBufferedNodes merges all buffered batches for SyncRunID (ordered by BatchIndex) and
// writes them in one transaction: mark stale (when applicable) + per-node upserts + commit.
// If the buffer is missing (e.g. activity retried on a different worker after session failure),
// returns a non-retryable error so the next scheduled sync picks it up cleanly.
// The buffer is removed only after a successful commit so retryable failures can retry.
func (nrs *NodeRegistryStore) CommitBufferedNodes(ctx context.Context, args CommitBufferedNodesArgs) (*CommitBufferedNodesResult, error) {
	key := syncRunBufferKey{
		tenantUUID: tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID).String(),
		syncRunID:  args.SyncRunID,
	}
	existing, ok := nrs.syncRunBuffers.buffers.Load(key)
	if !ok {
		return nil, temporal.NewNonRetryableApplicationError(
			"no buffered nodes found for sync run (likely retried on a different worker after session failure)",
			"BufferNotFound", nil)
	}
	buf := existing.(*syncRunBuffer)
	buf.mu.Lock()
	keys := make([]int, 0, len(buf.batches))
	for k := range buf.batches {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	var nodes []*DatacenterNode
	for _, k := range keys {
		nodes = append(nodes, buf.batches[k]...)
	}
	buf.mu.Unlock()

	if len(nodes) == 0 {
		nrs.syncRunBuffers.buffers.Delete(key)
		return nil, temporal.NewNonRetryableApplicationError(
			"buffered node list is empty for sync run",
			"BufferEmpty", nil)
	}

	tx, err := nrs.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to start transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	if args.SyncSource == SyncSourceNodeRegistry {
		_, err = tx.Exec(ctx, `
			UPDATE datacenter_nodes
			SET sync_status = @sync_status_stale
			WHERE tenant_uuid = @tenant_uuid
			AND sync_status != @sync_status_stale`,
			pgx.NamedArgs{
				"tenant_uuid":       tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
				"sync_status_stale": SyncStatusStale.String(),
			})
		if err != nil {
			return nil, fmt.Errorf("failed to mark all current nodes as stale: %w", err)
		}
	}

	if err := nrs.processNodesInTx(ctx, tx, nodes, args.SyncSource); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("failed to commit transaction: %w", err)
	}

	nrs.syncRunBuffers.buffers.Delete(key)
	return &CommitBufferedNodesResult{}, nil
}

type markAllCurrentNodesStaleArgs struct{}

type markAllCurrentNodesStaleResult struct{}

func (nrs *NodeRegistryStore) markAllCurrentNodesStale(ctx context.Context, args markAllCurrentNodesStaleArgs) (*markAllCurrentNodesStaleResult, error) {
	_, err := nrs.pool.Exec(ctx, `
		UPDATE datacenter_nodes
		SET sync_status = @sync_status_stale
		WHERE tenant_uuid = @tenant_uuid
		AND sync_status != @sync_status_stale`,
		pgx.NamedArgs{
			"tenant_uuid":       tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
			"sync_status_stale": SyncStatusStale.String(),
		})
	if err != nil {
		return nil, fmt.Errorf("failed to mark all current nodes as stale: %w", err)
	}

	return &markAllCurrentNodesStaleResult{}, nil
}

func (nrs *NodeRegistryStore) getNodeVersionToInsert(ctx context.Context, tx pgx.Tx, node *DatacenterNode) (bool, int, error) {
	// Single query to get all matching rows and find the one with max version
	// Uses UNION to find rows matching datacenter_node_id OR (cluster_id, hostname) OR (cluster_id, ip)
	// Then uses window functions to get the row with maximum version
	var currentVersion int
	var currentDatacenterNodeID, currentClusterID, currentHostname string
	var currentIP netip.Addr
	var currentTags []string
	var currentCategories []string
	var matchType string // 'datacenter_node_id', 'cluster_hostname', or 'cluster_ip'

	err := tx.QueryRow(ctx, `
		WITH matching_rows AS (
			-- Find rows matching datacenter_node_id
			SELECT
				datacenter_node_id, cluster_id, hostname, ip, tags, version, categories,
				'datacenter_node_id' as match_type
			FROM datacenter_nodes
			WHERE tenant_uuid = @tenant_uuid AND datacenter_node_id = @datacenter_node_id

			UNION ALL

			-- Find rows matching cluster_id + hostname
			SELECT
				datacenter_node_id, cluster_id, hostname, ip, tags, version, categories,
				'cluster_hostname' as match_type
			FROM datacenter_nodes
			WHERE tenant_uuid = @tenant_uuid AND cluster_id = @cluster_id AND hostname = @hostname

			UNION ALL

			-- Find rows matching cluster_id + ip (only if ip is not null)
			SELECT
				datacenter_node_id, cluster_id, hostname, ip, tags, version, categories,
				'cluster_ip' as match_type
			FROM datacenter_nodes
			WHERE tenant_uuid = @tenant_uuid AND @ip::inet IS NOT NULL AND cluster_id = @cluster_id AND ip = @ip::inet
		),
		max_version_row AS (
			SELECT *,
				ROW_NUMBER() OVER (ORDER BY version DESC,
					CASE
						WHEN match_type = 'datacenter_node_id' THEN 1
						WHEN match_type = 'cluster_hostname' THEN 2
						WHEN match_type = 'cluster_ip' THEN 3
					END) as rn
			FROM matching_rows
		)
		SELECT
			datacenter_node_id, cluster_id, hostname, ip, tags, version, categories, match_type
		FROM max_version_row
		WHERE rn = 1`,
		pgx.NamedArgs{
			"tenant_uuid":        tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
			"datacenter_node_id": node.DatacenterNodeID,
			"cluster_id":         node.ClusterID,
			"hostname":           node.Hostname,
			"ip":                 node.IP,
		}).Scan(&currentDatacenterNodeID, &currentClusterID, &currentHostname, &currentIP, &currentTags, &currentVersion, &currentCategories, &matchType)

	if err == pgx.ErrNoRows {
		// No matching records found - insert with version 0
		return true, 0, nil
	}
	if err != nil {
		return false, -1, fmt.Errorf("failed to get existing node data: %w", err)
	}

	// Determine the scenario based on what we found
	if matchType == "datacenter_node_id" && currentDatacenterNodeID == node.DatacenterNodeID {
		// Found exact match by datacenter_node_id - check if data changed

		currentNode := &DatacenterNode{
			DatacenterNodeID: currentDatacenterNodeID,
			ClusterID:        currentClusterID,
			Hostname:         currentHostname,
			IP:               currentIP,
			Tags:             currentTags,
			Categories:       currentCategories,
		}

		if !node.Equal(currentNode) {
			// Data changed - need to insert with incremented version
			return true, currentVersion + 1, nil
		}

		// Data unchanged - no insert needed
		return false, -1, nil
	} else {
		// Found match by cluster_id + hostname, or cluster_id + ip, but different datacenter_node_id
		// Insert with incremented version to avoid conflicts
		return true, currentVersion + 1, nil
	}
}

// validateTags checks for duplicate tags
func validateTags(tags []string) error {
	seen := make(map[string]bool)
	for _, tag := range tags {
		if seen[tag] {
			return fmt.Errorf("duplicate key value violates unique constraint")
		}
		seen[tag] = true
	}
	return nil
}

// validateCategories deduplicates categories, duplicates should never arrive from a
// well-behaved populator, but we deduplicate defensively
func validateCategories(categories []string) []string {
	seen := make(map[string]bool)
	result := make([]string, 0, len(categories))
	for _, c := range categories {
		if !seen[c] {
			seen[c] = true
			result = append(result, c)
		}
	}
	return result
}

func (nrs *NodeRegistryStore) getSystemNodeIdentifierVersionToInsert(ctx context.Context, tx pgx.Tx, node *DatacenterNode, systemName string) (bool, int, error) {
	// Check if we need to bump version by comparing with latest version
	var currentVersion int
	var currentSystemNodeID string
	err := tx.QueryRow(ctx, `
		SELECT version, system_node_id
		FROM datacenter_node_identifiers
		WHERE tenant_uuid = @tenant_uuid AND datacenter_node_id = @datacenter_node_id AND system_name = @system_name
		ORDER BY version DESC LIMIT 1`,
		pgx.NamedArgs{
			"tenant_uuid":        tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
			"datacenter_node_id": node.DatacenterNodeID,
			"system_name":        systemName,
		}).Scan(&currentVersion, &currentSystemNodeID)

	if err == pgx.ErrNoRows {
		currentVersion = -1
	} else if err != nil {
		return false, -1, fmt.Errorf("failed to get current version: %w", err)
	}

	// If no existing record found, start at version 0
	// or if the system node ID has changed, we need to bump the version
	if currentVersion == -1 || currentSystemNodeID != node.Identifiers[systemName].SystemNodeID {
		return true, currentVersion + 1, nil
	}

	return false, -1, nil
}

type getNodeByIDArgs struct {
	DatacenterNodeID string
}

type getNodeByIDResult struct {
	DatacenterNode *DatacenterNode
}

func (nrs *NodeRegistryStore) getNodeByID(ctx context.Context, args getNodeByIDArgs) (*getNodeByIDResult, error) {
	rows, err := nrs.pool.Query(ctx, `
		WITH latest_node AS (
			-- Get the latest version of the node
			SELECT
				tenant_uuid,
				datacenter_node_id,
				cluster_id,
				hostname,
				ip,
				updated_at AT TIME ZONE 'UTC' as updated_at,
				version,
				tags,
				sync_status,
				last_synced_at AT TIME ZONE 'UTC' as last_synced_at,
				synced_by,
				categories
			FROM datacenter_nodes
			WHERE tenant_uuid = @tenant_uuid AND datacenter_node_id = @datacenter_node_id
			ORDER BY version DESC
			LIMIT 1
		),
		latest_identifiers AS (
			-- Get the latest version of each system identifier
			SELECT
				dni.datacenter_node_id,
				dni.system_name,
				dni.system_node_id,
				dni.updated_at AT TIME ZONE 'UTC' as updated_at,
				dni.version
			FROM (
				SELECT
					datacenter_node_id,
					system_name,
					system_node_id,
					updated_at,
					version,
					ROW_NUMBER() OVER (
						PARTITION BY datacenter_node_id, system_name
						ORDER BY version DESC
					) as row_num
				FROM datacenter_node_identifiers
				WHERE tenant_uuid = @tenant_uuid AND datacenter_node_id = @datacenter_node_id
			) dni
			WHERE dni.row_num = 1
		),
		aggregated_identifiers AS (
			-- Aggregate system identifiers into a JSONB object
			SELECT
				datacenter_node_id,
				jsonb_object_agg(
					system_name,
					jsonb_build_object(
						'datacenter_node_id', datacenter_node_id,
						'system_name', system_name,
						'system_node_id', system_node_id,
						'updated_at', updated_at,
						'version', version
					)
				) as identifiers
			FROM latest_identifiers
			GROUP BY datacenter_node_id
		)
		SELECT
			n.tenant_uuid,
			n.datacenter_node_id,
			n.cluster_id,
			n.hostname,
			n.ip,
			n.updated_at,
			n.version,
			COALESCE(i.identifiers, '{}'::jsonb) as identifiers,
			n.tags,
			n.sync_status,
			n.last_synced_at,
			n.synced_by,
			n.categories
		FROM latest_node n
		LEFT JOIN aggregated_identifiers i ON n.datacenter_node_id = i.datacenter_node_id`,
		pgx.NamedArgs{
			"tenant_uuid":        tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
			"datacenter_node_id": args.DatacenterNodeID,
		})
	if err != nil {
		return nil, fmt.Errorf("failed to query node and identifiers: %w", err)
	}
	defer rows.Close()

	node, err := pgx.CollectOneRow(rows, nrs.rowToDatacenterNode)
	if err != nil {
		return nil, err
	}

	return &getNodeByIDResult{DatacenterNode: node}, nil
}

type listNodesWithPaginationArgs struct {
	Page     int
	PageSize int

	// Partial/fuzzy filters (ILIKE matching)
	PartialDatacenterNodeIDFilter string // Supports SLURM node list syntax eg. cpu[00-05]
	PartialClusterIDFilter        string
	PartialHostnameFilter         string // Supports SLURM node list syntax
	PartialIPFilter               string
	PartialSystemNodeIDFilter     string
	PartialTagsFilter             string

	// Exact filters (from GetNodes functionality)
	ExactDatacenterNodeIDsFilter []string
	ExactHostnamesFilter         []string
	// ExactTags is a slice of tags to filter by. If empty, no tag filtering is applied.
	// Nodes must have ALL specified tags to match (AND logic).
	ExactTags []string
	// ExactClusterIDs is a slice of cluster IDs to filter by (exact match). If empty, no cluster filtering is applied.
	// Note: This is different from PartialClusterIDFilter which does fuzzy matching.
	ExactClusterIDs []string
	// ExactCategories is a slice of categories to filter by. If empty, no category filtering is applied.
	// Nodes must have AT LEAST ONE of the specified categories to match (OR logic).
	ExactCategories []string

	// SyncStatus filters nodes by their sync status. If empty, no sync status filtering is applied.
	SyncStatus SyncStatus
	// Randomize determines whether to return nodes in random order instead of ordered by datacenter_node_id
	Randomize bool
}

type listNodesWithPaginationResult struct {
	Nodes []*DatacenterNode
	Total int
}

// nodeListFilterClause builds the WHERE clause every node listing shares, over
// a relation aliased n that exposes the filtered columns
func nodeListFilterClause(ctx context.Context, args listNodesWithPaginationArgs) (string, pgx.NamedArgs, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	whereConditions := []string{"n.tenant_uuid = @tenant_uuid"}
	namedArgs := pgx.NamedArgs{"tenant_uuid": tenantUUID}

	// Add partial filters if provided
	if args.PartialClusterIDFilter != "" {
		whereConditions = append(whereConditions, "n.cluster_id ~* @partial_cluster_id")
		namedArgs["partial_cluster_id"] = args.PartialClusterIDFilter
	}

	if args.PartialDatacenterNodeIDFilter != "" {
		nodeIDFilter, err := slurmutil.NewNodeListFilter(args.PartialDatacenterNodeIDFilter)
		if err != nil {
			return "", nil, fmt.Errorf("invalid datacenter node ID filter: %w", err)
		}
		cond, sqlArgs := nodeIDFilter.SQLCondition("n.datacenter_node_id", "dcnid_filter")
		whereConditions = append(whereConditions, cond)
		maps.Copy(namedArgs, sqlArgs)
	}

	if args.PartialHostnameFilter != "" {
		hostnameFilter, err := slurmutil.NewNodeListFilter(args.PartialHostnameFilter)
		if err != nil {
			return "", nil, fmt.Errorf("invalid hostname filter: %w", err)
		}
		cond, sqlArgs := hostnameFilter.SQLCondition("n.hostname", "hostname_filter")
		whereConditions = append(whereConditions, cond)
		maps.Copy(namedArgs, sqlArgs)
	}

	if args.PartialIPFilter != "" {
		whereConditions = append(whereConditions, "n.ip::text ~* @partial_ip")
		namedArgs["partial_ip"] = args.PartialIPFilter
	}

	if args.PartialSystemNodeIDFilter != "" {
		whereConditions = append(whereConditions, `EXISTS (
			SELECT 1
			FROM datacenter_node_identifiers
			WHERE tenant_uuid = @tenant_uuid
			AND datacenter_node_id = n.datacenter_node_id
			AND system_node_id ~* @partial_system_node_id
		)`)
		namedArgs["partial_system_node_id"] = args.PartialSystemNodeIDFilter
	}

	// Add exact filters if provided
	if len(args.ExactDatacenterNodeIDsFilter) > 0 {
		whereConditions = append(whereConditions, "n.datacenter_node_id = ANY(@exact_datacenter_node_ids)")
		namedArgs["exact_datacenter_node_ids"] = args.ExactDatacenterNodeIDsFilter
	}

	if len(args.ExactHostnamesFilter) > 0 {
		whereConditions = append(whereConditions, "n.hostname = ANY(@exact_hostnames)")
		namedArgs["exact_hostnames"] = args.ExactHostnamesFilter
	}

	if args.PartialTagsFilter != "" {
		whereConditions = append(whereConditions, "EXISTS (SELECT 1 FROM unnest(n.tags) AS tag WHERE tag ~* @partial_tags)")
		namedArgs["partial_tags"] = args.PartialTagsFilter
	}

	if len(args.ExactTags) > 0 {
		whereConditions = append(whereConditions, "n.tags @> @exact_tags")
		namedArgs["exact_tags"] = args.ExactTags
	}

	if len(args.ExactCategories) > 0 {
		whereConditions = append(whereConditions, "n.categories && @exact_categories")
		namedArgs["exact_categories"] = args.ExactCategories
	}

	if args.SyncStatus != "" {
		whereConditions = append(whereConditions, "n.sync_status = @sync_status")
		namedArgs["sync_status"] = args.SyncStatus.String()
	}

	if len(args.ExactClusterIDs) > 0 {
		whereConditions = append(whereConditions, "n.cluster_id = ANY(@exact_cluster_ids)")
		namedArgs["exact_cluster_ids"] = args.ExactClusterIDs
	}

	whereClause := "WHERE " + strings.Join(whereConditions, " AND ")
	return whereClause, namedArgs, nil
}

func (nrs *NodeRegistryStore) listNodesWithPagination(ctx context.Context, args listNodesWithPaginationArgs) (*listNodesWithPaginationResult, error) {
	if args.Page < 1 {
		return nil, fmt.Errorf("page must be greater or equal to 1, got %d", args.Page)
	}

	if args.PageSize < 1 {
		return nil, fmt.Errorf("page size must be greater or equal to 1, got %d", args.PageSize)
	}

	whereClause, namedArgs, err := nodeListFilterClause(ctx, args)
	if err != nil {
		return nil, err
	}

	// First get total count with filters, restricted to the latest version of each node.
	countQuery := fmt.Sprintf(`
		SELECT COUNT(*)
		FROM (
			SELECT *,
				ROW_NUMBER() OVER (PARTITION BY datacenter_node_id ORDER BY version DESC) AS row_num
			FROM datacenter_nodes
			WHERE tenant_uuid = @tenant_uuid
		) n
		%s AND row_num = 1`, whereClause)

	var totalCount int
	err = nrs.pool.QueryRow(ctx, countQuery, namedArgs).Scan(&totalCount)
	if err != nil {
		return nil, fmt.Errorf("failed to get total count: %w", err)
	}

	// Calculate offset and add pagination arguments
	offset := (args.Page - 1) * args.PageSize
	namedArgs["page_size"] = args.PageSize
	namedArgs["offset"] = offset

	// Determine ordering clause
	orderClause := "ORDER BY n.sync_status = 'current' DESC, n.datacenter_node_id"
	if args.Randomize {
		orderClause = "ORDER BY RANDOM()"
	}

	query := fmt.Sprintf(`
		WITH latest_nodes AS (
			-- Get the latest version of each node
			SELECT
				tenant_uuid,
				datacenter_node_id,
				cluster_id,
				hostname,
				ip,
				updated_at AT TIME ZONE 'UTC' as updated_at,
				version,
				tags,
				sync_status,
				last_synced_at AT TIME ZONE 'UTC' as last_synced_at,
				synced_by,
				categories
			FROM (
				SELECT *,
					ROW_NUMBER() OVER (
						PARTITION BY datacenter_node_id
						ORDER BY version DESC
					) as row_num
				FROM datacenter_nodes
				WHERE tenant_uuid = @tenant_uuid
			) ranked_nodes
			WHERE row_num = 1
		),
		latest_identifiers AS (
			-- Get the latest version of each system identifier
			SELECT
				dni.datacenter_node_id,
				dni.system_name,
				dni.system_node_id,
				dni.updated_at AT TIME ZONE 'UTC' as updated_at,
				dni.version
			FROM (
				SELECT
					datacenter_node_id,
					system_name,
					system_node_id,
					updated_at,
					version,
					ROW_NUMBER() OVER (
						PARTITION BY datacenter_node_id, system_name
						ORDER BY version DESC
					) as row_num
				FROM datacenter_node_identifiers
				WHERE tenant_uuid = @tenant_uuid
			) dni
			WHERE dni.row_num = 1
		),
		aggregated_identifiers AS (
			-- Aggregate system identifiers into a JSONB object
			SELECT
				datacenter_node_id,
				jsonb_object_agg(
					system_name,
					jsonb_build_object(
						'datacenter_node_id', datacenter_node_id,
						'system_name', system_name,
						'system_node_id', system_node_id,
						'updated_at', updated_at,
						'version', version
					)
				) as identifiers
			FROM latest_identifiers
			GROUP BY datacenter_node_id
		)
		SELECT
			n.tenant_uuid,
			n.datacenter_node_id,
			n.cluster_id,
			n.hostname,
			n.ip,
			n.updated_at,
			n.version,
			COALESCE(i.identifiers, '{}'::jsonb) as identifiers,
			n.tags,
			n.sync_status,
			n.last_synced_at,
			n.synced_by,
			n.categories
		FROM latest_nodes n
		LEFT JOIN aggregated_identifiers i ON n.datacenter_node_id = i.datacenter_node_id
		%s
		%s
		LIMIT @page_size OFFSET @offset`, whereClause, orderClause)

	rows, err := nrs.pool.Query(ctx, query, namedArgs)
	if err != nil {
		return nil, fmt.Errorf("failed to query nodes: %w", err)
	}
	defer rows.Close()

	nodes, err := pgx.CollectRows(rows, nrs.rowToDatacenterNode)
	if err != nil {
		return nil, fmt.Errorf("failed to collect nodes: %w", err)
	}

	return &listNodesWithPaginationResult{
		Nodes: nodes,
		Total: totalCount,
	}, nil
}

// HostnameNodeID is a node's hostname beside its datacenter node ID: the two
// columns a hostname-to-identity lookup reads
type HostnameNodeID struct {
	Hostname         string `json:"hostname"`
	DatacenterNodeID string `json:"datacenter_node_id"`
}

type listNodeIDsResult struct {
	Nodes []HostnameNodeID `json:"nodes"`
}

// listNodeIDs is listNodesWithPagination reading only the hostname and
// datacenter node ID, for lookups that would otherwise haul every row's
// identifiers back; it takes the same filters and the same latest-version rule
func (nrs *NodeRegistryStore) listNodeIDs(ctx context.Context, args listNodesWithPaginationArgs) (*listNodeIDsResult, error) {
	if args.Page < 1 {
		return nil, fmt.Errorf("page must be greater or equal to 1, got %d", args.Page)
	}
	if args.PageSize < 1 {
		return nil, fmt.Errorf("page size must be greater or equal to 1, got %d", args.PageSize)
	}
	whereClause, namedArgs, err := nodeListFilterClause(ctx, args)
	if err != nil {
		return nil, err
	}
	namedArgs["page_size"] = args.PageSize
	namedArgs["offset"] = (args.Page - 1) * args.PageSize
	rows, err := nrs.pool.Query(ctx, fmt.Sprintf(`
		SELECT n.hostname, n.datacenter_node_id
		FROM (
			SELECT *,
				ROW_NUMBER() OVER (PARTITION BY datacenter_node_id ORDER BY version DESC) AS row_num
			FROM datacenter_nodes
			WHERE tenant_uuid = @tenant_uuid
		) n
		%s AND row_num = 1
		ORDER BY n.datacenter_node_id
		LIMIT @page_size OFFSET @offset`, whereClause), namedArgs)
	if err != nil {
		return nil, fmt.Errorf("failed to query node ids: %w", err)
	}
	defer rows.Close()
	nodes, err := pgx.CollectRows(rows, pgx.RowToStructByPos[HostnameNodeID])
	if err != nil {
		return nil, fmt.Errorf("failed to collect node ids: %w", err)
	}
	return &listNodeIDsResult{Nodes: nodes}, nil
}

type getNodeByHostnameArgs struct {
	ClusterID string
	Hostname  string
}

type getNodeByHostnameResult struct {
	DatacenterNode *DatacenterNode
}

func (nrs *NodeRegistryStore) getNodeByHostname(ctx context.Context, args getNodeByHostnameArgs) (*getNodeByHostnameResult, error) {
	rows, err := nrs.pool.Query(ctx, `
		WITH node AS (
			SELECT
				tenant_uuid,
				datacenter_node_id,
				cluster_id,
				hostname,
				ip,
				updated_at AT TIME ZONE 'UTC' as updated_at,
				version,
				tags,
				sync_status,
				last_synced_at AT TIME ZONE 'UTC' as last_synced_at,
				synced_by,
				categories
			FROM datacenter_nodes
			WHERE tenant_uuid = @tenant_uuid AND (@cluster_id = '' OR cluster_id = @cluster_id) AND hostname = @hostname
			ORDER BY version DESC
			LIMIT 1
		),
		latest_identifiers AS (
			-- Get the latest version of each system identifier
			SELECT
				dni.datacenter_node_id,
				dni.system_name,
				dni.system_node_id,
				dni.updated_at AT TIME ZONE 'UTC' as updated_at,
				dni.version
			FROM (
				SELECT
					datacenter_node_id,
					system_name,
					system_node_id,
					updated_at,
					version,
					ROW_NUMBER() OVER (
						PARTITION BY datacenter_node_id, system_name
						ORDER BY version DESC
					) as row_num
				FROM datacenter_node_identifiers
				WHERE tenant_uuid = @tenant_uuid AND datacenter_node_id = (SELECT datacenter_node_id FROM node)
			) dni
			WHERE dni.row_num = 1
		),
		aggregated_identifiers AS (
			-- Aggregate system identifiers into a JSONB object
			SELECT
				datacenter_node_id,
				jsonb_object_agg(
					system_name,
					jsonb_build_object(
						'datacenter_node_id', datacenter_node_id,
						'system_name', system_name,
						'system_node_id', system_node_id,
						'updated_at', updated_at,
						'version', version
					)
				) as identifiers
			FROM latest_identifiers
			GROUP BY datacenter_node_id
		)
		SELECT
			n.tenant_uuid,
			n.datacenter_node_id,
			n.cluster_id,
			n.hostname,
			n.ip,
			n.updated_at,
			n.version,
			COALESCE(i.identifiers, '{}'::jsonb) as identifiers,
			n.tags,
			n.sync_status,
			n.last_synced_at,
			n.synced_by,
			n.categories
		FROM node n
		LEFT JOIN aggregated_identifiers i ON n.datacenter_node_id = i.datacenter_node_id`,
		pgx.NamedArgs{
			"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
			"cluster_id":  args.ClusterID,
			"hostname":    args.Hostname,
		})
	if err != nil {
		return nil, fmt.Errorf("failed to query node: %w", err)
	}
	defer rows.Close()

	node, err := pgx.CollectOneRow(rows, nrs.rowToDatacenterNode)
	if err != nil {
		return nil, err
	}

	return &getNodeByHostnameResult{DatacenterNode: node}, nil
}

// getClusterIDs returns all unique cluster IDs visible to the caller's tenant.
func (nrs *NodeRegistryStore) getClusterIDs(ctx context.Context) ([]string, error) {
	rows, err := nrs.pool.Query(ctx, `
		SELECT DISTINCT cluster_id
		FROM datacenter_nodes
		WHERE tenant_uuid = @tenant_uuid
		ORDER BY cluster_id
	`, pgx.NamedArgs{
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to query cluster IDs: %w", err)
	}
	defer rows.Close()

	var clusterIDs []string
	for rows.Next() {
		var clusterID string
		if err := rows.Scan(&clusterID); err != nil {
			return nil, fmt.Errorf("failed to scan cluster ID: %w", err)
		}
		clusterIDs = append(clusterIDs, clusterID)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating cluster IDs: %w", err)
	}

	return clusterIDs, nil
}

func (nrs *NodeRegistryStore) getCategoryNames(ctx context.Context) ([]string, error) {
	rows, err := nrs.pool.Query(ctx, `
		SELECT DISTINCT unnest(categories) AS category
		FROM (
			SELECT DISTINCT ON (datacenter_node_id) categories
			FROM datacenter_nodes
			WHERE tenant_uuid = @tenant_uuid
			ORDER BY datacenter_node_id, version DESC
		) latest
		ORDER BY category
	`, pgx.NamedArgs{
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to query category names: %w", err)
	}
	defer rows.Close()

	var categoryNames []string
	for rows.Next() {
		var categoryName string
		if err := rows.Scan(&categoryName); err != nil {
			return nil, fmt.Errorf("failed to scan category name: %w", err)
		}
		categoryNames = append(categoryNames, categoryName)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating category names: %w", err)
	}

	return categoryNames, nil
}

type getNodeBySystemNodeIDArgs struct {
	ClusterID    string
	SystemName   string
	SystemNodeID string
}

type getNodeBySystemNodeIDResult struct {
	DatacenterNode *DatacenterNode
}

func (nrs *NodeRegistryStore) getNodeBySystemNodeID(ctx context.Context, args getNodeBySystemNodeIDArgs) (*getNodeBySystemNodeIDResult, error) {
	rows, err := nrs.pool.Query(ctx, `
		WITH node AS (
			SELECT
				dn.tenant_uuid,
				dn.datacenter_node_id,
				dn.cluster_id,
				dn.hostname,
				dn.ip,
				dn.updated_at AT TIME ZONE 'UTC' as updated_at,
				dn.version,
				dn.tags,
				dn.sync_status,
				dn.last_synced_at AT TIME ZONE 'UTC' as last_synced_at,
				dn.synced_by,
				dn.categories
			FROM datacenter_nodes dn JOIN datacenter_node_identifiers dni ON dn.tenant_uuid = dni.tenant_uuid AND dn.datacenter_node_id = dni.datacenter_node_id
			WHERE dn.tenant_uuid = @tenant_uuid AND (@cluster_id = '' OR dn.cluster_id = @cluster_id) AND dni.system_name = @system_name AND dni.system_node_id = @system_node_id
			ORDER BY dn.version DESC
			LIMIT 1
		),
		latest_identifiers AS (
			-- Get the latest version of each system identifier
			SELECT
				dni.datacenter_node_id,
				dni.system_name,
				dni.system_node_id,
				dni.updated_at AT TIME ZONE 'UTC' as updated_at,
				dni.version
			FROM (
				SELECT
					datacenter_node_id,
					system_name,
					system_node_id,
					updated_at,
					version,
					ROW_NUMBER() OVER (
						PARTITION BY datacenter_node_id, system_name
						ORDER BY version DESC
					) as row_num
				FROM datacenter_node_identifiers
				WHERE tenant_uuid = @tenant_uuid AND datacenter_node_id = (SELECT datacenter_node_id FROM node)
			) dni
			WHERE dni.row_num = 1
		),
		aggregated_identifiers AS (
			-- Aggregate system identifiers into a JSONB object
			SELECT
				datacenter_node_id,
				jsonb_object_agg(
					system_name,
					jsonb_build_object(
						'datacenter_node_id', datacenter_node_id,
						'system_name', system_name,
						'system_node_id', system_node_id,
						'updated_at', updated_at,
						'version', version
					)
				) as identifiers
			FROM latest_identifiers
			GROUP BY datacenter_node_id
		)
		SELECT
			n.tenant_uuid,
			n.datacenter_node_id,
			n.cluster_id,
			n.hostname,
			n.ip,
			n.updated_at,
			n.version,
			COALESCE(i.identifiers, '{}'::jsonb) as identifiers,
			n.tags,
			n.sync_status,
			n.last_synced_at,
			n.synced_by,
			n.categories
		FROM node n
		LEFT JOIN aggregated_identifiers i ON n.datacenter_node_id = i.datacenter_node_id`,
		pgx.NamedArgs{
			"tenant_uuid":    tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
			"cluster_id":     args.ClusterID,
			"system_name":    args.SystemName,
			"system_node_id": args.SystemNodeID,
		})
	if err != nil {
		return nil, fmt.Errorf("failed to query node: %w", err)
	}
	defer rows.Close()

	node, err := pgx.CollectOneRow(rows, nrs.rowToDatacenterNode)
	if err != nil {
		return nil, err
	}

	return &getNodeBySystemNodeIDResult{DatacenterNode: node}, nil
}

type getConflictingNodesByDatacenterNodeIDArgs struct{}

type getConflictingNodesByDatacenterNodeIDResult struct {
	ConflictingNodes []*DatacenterNode
}

// getConflictingNodesByDatacenterNodeID returns nodes that have multiple cluster_ids or hostnames for the same datacenter_node_id
func (nrs *NodeRegistryStore) getConflictingNodesByDatacenterNodeID(ctx context.Context, args getConflictingNodesByDatacenterNodeIDArgs) (*getConflictingNodesByDatacenterNodeIDResult, error) {
	rows, err := nrs.pool.Query(ctx, `
		WITH inconsistent_nodes AS (
			SELECT datacenter_node_id
			FROM datacenter_nodes
			WHERE tenant_uuid = @tenant_uuid
			GROUP BY datacenter_node_id
			HAVING COUNT(DISTINCT cluster_id) > 1 OR COUNT(DISTINCT hostname) > 1
		),
		node_data AS (
			SELECT
				dn.tenant_uuid,
				dn.datacenter_node_id,
				dn.cluster_id,
				dn.hostname,
				dn.ip,
				dn.updated_at AT TIME ZONE 'UTC' as updated_at,
				dn.version,
				dn.tags,
				dn.sync_status,
				dn.last_synced_at AT TIME ZONE 'UTC' as last_synced_at,
				dn.synced_by,
				dn.categories
			FROM datacenter_nodes dn
			INNER JOIN inconsistent_nodes in_nodes ON dn.datacenter_node_id = in_nodes.datacenter_node_id
			WHERE dn.tenant_uuid = @tenant_uuid
		),
		identifiers AS (
			SELECT
				datacenter_node_id,
				version,
				jsonb_object_agg(
					system_name,
					jsonb_build_object(
						'datacenter_node_id', datacenter_node_id,
						'system_name', system_name,
						'system_node_id', system_node_id,
						'updated_at', updated_at AT TIME ZONE 'UTC',
						'version', version
					)
				) as identifiers
			FROM datacenter_node_identifiers
			WHERE tenant_uuid = @tenant_uuid
			GROUP BY datacenter_node_id, version
		)
		SELECT
			n.tenant_uuid,
			n.datacenter_node_id,
			n.cluster_id,
			n.hostname,
			n.ip,
			n.updated_at,
			n.version,
			COALESCE(i.identifiers, '{}'::jsonb) as identifiers,
			n.tags,
			n.sync_status,
			n.last_synced_at,
			n.synced_by,
			n.categories
		FROM node_data n
		LEFT JOIN identifiers i ON n.datacenter_node_id = i.datacenter_node_id AND n.version = i.version
		ORDER BY n.datacenter_node_id, n.version DESC`,
		pgx.NamedArgs{
			"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		})
	if err != nil {
		return nil, fmt.Errorf("failed to query duplicate nodes: %w", err)
	}
	defer rows.Close()

	conflictingNodes, err := pgx.CollectRows(rows, nrs.rowToDatacenterNode)
	if err != nil {
		return nil, fmt.Errorf("failed to collect rows: %w", err)
	}

	return &getConflictingNodesByDatacenterNodeIDResult{ConflictingNodes: conflictingNodes}, nil
}

type getConflictingNodesByClusterAndHostnameArgs struct{}

type getConflictingNodesByClusterAndHostnameResult struct {
	ConflictingNodes []*DatacenterNode
}

// getConflictingNodesByClusterAndHostname returns nodes that have multiple datacenter_node_ids for the same pair of cluster_id and hostname
func (nrs *NodeRegistryStore) getConflictingNodesByClusterAndHostname(ctx context.Context, args getConflictingNodesByClusterAndHostnameArgs) (*getConflictingNodesByClusterAndHostnameResult, error) {
	rows, err := nrs.pool.Query(ctx, `
		WITH latest_versions AS (
			SELECT datacenter_node_id, MAX(version) as version
			FROM datacenter_nodes
			WHERE tenant_uuid = @tenant_uuid
			GROUP BY datacenter_node_id
		),
		duplicates AS (
			SELECT cluster_id, hostname
			FROM datacenter_nodes dn
			INNER JOIN latest_versions lv ON dn.datacenter_node_id = lv.datacenter_node_id
				AND dn.version = lv.version
			WHERE dn.tenant_uuid = @tenant_uuid
			GROUP BY cluster_id, hostname
			HAVING COUNT(*) > 1
		),
		node_data AS (
			SELECT
				dn.tenant_uuid,
				dn.datacenter_node_id,
				dn.cluster_id,
				dn.hostname,
				dn.ip,
				dn.updated_at AT TIME ZONE 'UTC' as updated_at,
				dn.version,
				dn.tags,
				dn.sync_status,
				dn.last_synced_at AT TIME ZONE 'UTC' as last_synced_at,
				dn.synced_by,
				dn.categories
			FROM datacenter_nodes dn
			INNER JOIN latest_versions lv ON dn.datacenter_node_id = lv.datacenter_node_id
				AND dn.version = lv.version
			INNER JOIN duplicates d ON dn.cluster_id = d.cluster_id
				AND dn.hostname = d.hostname
			WHERE dn.tenant_uuid = @tenant_uuid
		),
		identifiers AS (
			SELECT
				datacenter_node_id,
				version,
				jsonb_object_agg(
					system_name,
					jsonb_build_object(
						'datacenter_node_id', datacenter_node_id,
						'system_name', system_name,
						'system_node_id', system_node_id,
						'updated_at', updated_at AT TIME ZONE 'UTC',
						'version', version
					)
				) as identifiers
			FROM datacenter_node_identifiers
			WHERE tenant_uuid = @tenant_uuid
			GROUP BY datacenter_node_id, version
		)
		SELECT
			n.tenant_uuid,
			n.datacenter_node_id,
			n.cluster_id,
			n.hostname,
			n.ip,
			n.updated_at,
			n.version,
			COALESCE(i.identifiers, '{}'::jsonb) as identifiers,
			n.tags,
			n.sync_status,
			n.last_synced_at,
			n.synced_by,
			n.categories
		FROM node_data n
		LEFT JOIN identifiers i ON n.datacenter_node_id = i.datacenter_node_id AND n.version = i.version
		ORDER BY n.cluster_id, n.hostname, n.datacenter_node_id`,
		pgx.NamedArgs{
			"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		})
	if err != nil {
		return nil, fmt.Errorf("failed to query duplicate nodes by cluster and hostname: %w", err)
	}
	defer rows.Close()

	nodes, err := pgx.CollectRows(rows, nrs.rowToDatacenterNode)
	if err != nil {
		return nil, fmt.Errorf("failed to collect rows: %w", err)
	}

	return &getConflictingNodesByClusterAndHostnameResult{ConflictingNodes: nodes}, nil
}
