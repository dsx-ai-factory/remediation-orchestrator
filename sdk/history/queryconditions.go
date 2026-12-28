// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/pgxutil"
)

// QueryConditions filters node events. Empty fields impose no restriction.
// ClusterID remains available only for legacy callers.
type QueryConditions struct {
	FromTime           time.Time
	ToTime             time.Time
	Offset             int
	Limit              int
	SortBy             string
	SortOrder          string
	EventTypes         []string
	ExcludedEventTypes []string
	Hostname           string
	HostnameFilter     pgxutil.ColumnFilter
	BreakfixID         int
	ClusterID          string
	ID                 int
	Tags               map[string]string
}

// Validate rejects unsupported filters and normalizes the sort direction.
func (f *QueryConditions) Validate() error {
	if f.Limit < 0 {
		return fmt.Errorf("limit must be greater than or equal to 0")
	}
	if f.Offset < 0 {
		return fmt.Errorf("offset must be greater than or equal to 0")
	}
	f.SortOrder = strings.ToLower(f.SortOrder)
	if f.SortOrder != "" && f.SortOrder != "asc" && f.SortOrder != "desc" {
		return fmt.Errorf("sort_order must be one of: asc, desc")
	}
	sortable := map[string]bool{
		"id":          true,
		"hostname":    true,
		"event_type":  true,
		"occurred_at": true,
		"created_at":  true,
		"breakfix_id": true,
		"cluster_id":  true,
	}
	if f.SortBy != "" && !sortable[f.SortBy] {
		return fmt.Errorf("sort_by must be one of %v", slices.Collect(maps.Keys(sortable)))
	}
	if !f.FromTime.IsZero() && !f.ToTime.IsZero() && f.FromTime.After(f.ToTime) {
		return fmt.Errorf("from_time must be before to_time")
	}
	for k := range f.Tags {
		if err := validateTagKey(k); err != nil {
			return err
		}
	}
	return nil
}

// PrepareSQL supplies clauses for existing aggregate readers as well as Store.
// Call Validate before executing the resulting statement.
func (f *QueryConditions) PrepareSQL(tenantUUID uuid.UUID) (selectClause string, whereClause string, orderByClause string, limitClause string, queryArgs pgx.NamedArgs) {
	selectClause = `SELECT id, created_at, occurred_at, hostname, workflow_id, run_id, event_type, tags, breakfix_id, cluster_id`
	whereClause = " WHERE tenant_uuid = @tenant_uuid"
	queryArgs = pgx.NamedArgs{"tenant_uuid": tenantUUID}
	if !f.FromTime.IsZero() {
		whereClause += " AND occurred_at >= @from"
		queryArgs["from"] = f.FromTime.UTC()
	}
	if !f.ToTime.IsZero() {
		whereClause += " AND occurred_at < @to"
		queryArgs["to"] = f.ToTime.UTC()
	}
	if len(f.EventTypes) != 0 {
		whereClause += " AND event_type IN ("
		for i := range f.EventTypes {
			if i > 0 {
				whereClause += ", "
			}
			whereClause += "@event_type_" + strconv.Itoa(i+1)
			queryArgs["event_type_"+strconv.Itoa(i+1)] = f.EventTypes[i]
		}
		whereClause += ")"
	}
	if len(f.ExcludedEventTypes) != 0 {
		whereClause += " AND event_type NOT IN ("
		for i := range f.ExcludedEventTypes {
			if i > 0 {
				whereClause += ", "
			}
			whereClause += "@excluded_event_type_" + strconv.Itoa(i+1)
			queryArgs["excluded_event_type_"+strconv.Itoa(i+1)] = f.ExcludedEventTypes[i]
		}
		whereClause += ")"
	}
	if f.ClusterID != "" {
		whereClause += " AND cluster_id = @cluster_id"
		queryArgs["cluster_id"] = f.ClusterID
	}
	if f.Hostname != "" {
		whereClause += " AND hostname = @hostname"
		queryArgs["hostname"] = f.Hostname
	}
	if f.HostnameFilter != nil {
		cond, args := f.HostnameFilter.SQLCondition("hostname", "hostname_filter")
		whereClause += " AND " + cond
		maps.Copy(queryArgs, args)
	}
	if f.BreakfixID != 0 {
		whereClause += " AND breakfix_id = @breakfix_id"
		queryArgs["breakfix_id"] = f.BreakfixID
	}
	if f.ID != 0 {
		whereClause += " AND id = @id"
		queryArgs["id"] = f.ID
	}
	// Add filter based on tags (ILIKE so values can be patterns e.g. "%foo%" for substring match)
	for i, k := range slices.Sorted(maps.Keys(f.Tags)) {
		if err := validateTagKey(k); err != nil {
			// Skip invalid tag keys
			continue
		}
		// pgx placeholders require ASCII names even when tag keys contain Unicode.
		qarg := "tags_" + strconv.Itoa(i)
		whereClause += fmt.Sprintf(" AND tags->>'%s' ILIKE @%s", strings.ReplaceAll(k, "'", "''"), qarg)
		queryArgs[qarg] = f.Tags[k]
	}
	orderByClause = " ORDER BY (occurred_at, id)"
	if f.SortBy == "id" {
		direction := strings.ToUpper(f.SortOrder)
		orderByClause = fmt.Sprintf(" ORDER BY id %s", direction)
	} else if f.SortBy != "" {
		direction := strings.ToUpper(f.SortOrder)
		orderByClause = fmt.Sprintf(" ORDER BY %s %s, id %s", f.SortBy, direction, direction)
	}
	limitClause = ""
	if f.Limit > 0 {
		limitClause += " LIMIT @limit"
		queryArgs["limit"] = f.Limit
	}
	if f.Offset > 0 {
		limitClause += " OFFSET @offset"
		queryArgs["offset"] = f.Offset
	}
	return selectClause, whereClause, orderByClause, limitClause, queryArgs
}

// Validate tag key: must be alphanumeric or underscore
func validateTagKey(key string) error {
	for _, c := range key {
		if !unicode.IsLetter(c) && !unicode.IsDigit(c) && c != '_' {
			return fmt.Errorf("tag key %s is invalid, must be alphanumeric or underscore", key)
		}
	}
	return nil
}
