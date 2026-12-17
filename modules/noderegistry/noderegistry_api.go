// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package noderegistry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/httpresponse"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/sliceutil"
)

const (
	apiNodesDefaultPageSize = 100
	apiNodesMaxPageSize     = 200
	apiNodesMaxPage         = 10000

	// apiSyncStatusAny turns the sync_status filter off.
	apiSyncStatusAny = "any"
)

// NodesPage is one page of node registry records.
type NodesPage struct {
	Data       []*DatacenterNode `json:"data"`
	TotalCount int               `json:"total_count"`
	Page       int               `json:"page"`
	PageSize   int               `json:"page_size"`
	HasMore    bool              `json:"has_more"`
}

func (n *Module) registerAPIRoutes(mux *authz.AuthorizedMux) {
	mux.HandleFunc("GET /api/v1/noderegistry/nodes", rbac.ScopeNodeView, httpresponse.Handler(slog.Default(), n.apiNodes))
}

// apiNodes lists the node registry records of the tenant.
// @Summary List node registry records
// @Description Returns the latest record of each node in the node registry, sorted by hostname. By default only the nodes that the most recent registry sync reported (sync_status current) are returned. With sync_status any, current nodes come first.
// @Tags registry
// @Produce json
// @Param hostname query string false "Comma-separated hostnames (exact match)"
// @Param datacenter_node_id query string false "Comma-separated datacenter node IDs (exact match)"
// @Param system_name query string false "System name of the system_node_id values, for example slurm. Requires system_node_id."
// @Param system_node_id query string false "Comma-separated node IDs in the system that system_name identifies (exact match). Requires system_name."
// @Param tags query string false "Comma-separated tags, matching nodes which carry all of the provided tags"
// @Param categories query string false "Comma-separated categories, matching nodes which carry any of the provided categories"
// @Param sync_status query string false "Sync status filter" Enums(current, stale, unknown, any) default(current)
// @Param page query int false "1-based page number" default(1) minimum(1) maximum(10000)
// @Param page_size query int false "Records per page" default(100) minimum(1) maximum(200)
// @Success 200 {object} NodesPage "OK"
// @Failure 400 {object} httpresponse.Body "Bad Request"
// @Failure 500 {object} httpresponse.Body "Internal Server Error"
// @Router /api/v1/noderegistry/nodes [get]
func (n *Module) apiNodes(w http.ResponseWriter, r *http.Request) error {
	page, err := n.Nodes(r.Context(), r.URL.Query())
	if err != nil {
		return err
	}
	return httpresponse.WriteJSON(w, http.StatusOK, page)
}

// Nodes returns one page of the node registry records of the tenant in ctx.
// The query parameters and errors are those of GET /api/v1/noderegistry/nodes.
func (n *Module) Nodes(ctx context.Context, query url.Values) (NodesPage, error) {
	if err := validateQueryParams(query,
		"hostname", "datacenter_node_id", "system_name", "system_node_id",
		"tags", "categories", "sync_status", "page", "page_size",
	); err != nil {
		return NodesPage{}, badRequest(err)
	}

	page, err := parsePositiveIntParam(query, "page", 1, apiNodesMaxPage)
	if err != nil {
		return NodesPage{}, badRequest(err)
	}
	pageSize, err := parsePositiveIntParam(query, "page_size", apiNodesDefaultPageSize, apiNodesMaxPageSize)
	if err != nil {
		return NodesPage{}, badRequest(err)
	}

	syncStatus, err := parseSyncStatusParam(query)
	if err != nil {
		return NodesPage{}, badRequest(err)
	}

	hostnames, err := parseCSVParam(query, "hostname")
	if err != nil {
		return NodesPage{}, badRequest(err)
	}
	datacenterNodeIDs, err := parseCSVParam(query, "datacenter_node_id")
	if err != nil {
		return NodesPage{}, badRequest(err)
	}
	systemNodeIDs, err := parseCSVParam(query, "system_node_id")
	if err != nil {
		return NodesPage{}, badRequest(err)
	}
	tags, err := parseCSVParam(query, "tags")
	if err != nil {
		return NodesPage{}, badRequest(err)
	}
	categories, err := parseCSVParam(query, "categories")
	if err != nil {
		return NodesPage{}, badRequest(err)
	}

	systemName := strings.TrimSpace(query.Get("system_name"))
	if (systemName == "") != (len(systemNodeIDs) == 0) {
		return NodesPage{}, badRequest(errors.New("system_name and system_node_id must be supplied together"))
	}

	result, err := n.ListNodesWithFiltersCtx(ctx, ListNodesWithFiltersArgs{
		Tags:                         tags,
		Categories:                   categories,
		SyncStatus:                   syncStatus,
		ExactHostnamesFilter:         hostnames,
		ExactDatacenterNodeIDsFilter: datacenterNodeIDs,
		SystemIdentifierFilter: SystemIdentifierFilter{
			SystemName:         systemName,
			ExactSystemNodeIDs: systemNodeIDs,
		},
		Page:           page,
		PageSize:       pageSize,
		SortByHostname: true,
	})
	if err != nil {
		slog.ErrorContext(ctx, "failed to list node registry records", "error", err)
		return NodesPage{}, &httpresponse.Error{Status: http.StatusInternalServerError, Message: "failed to list node registry records"}
	}

	nodes := result.Nodes
	if nodes == nil {
		nodes = []*DatacenterNode{}
	}
	return NodesPage{
		Data:       nodes,
		TotalCount: result.Total,
		Page:       page,
		PageSize:   pageSize,
		HasMore:    page < apiNodesMaxPage && (page-1)*pageSize+len(nodes) < result.Total,
	}, nil
}

func parseSyncStatusParam(query url.Values) (SyncStatus, error) {
	raw := strings.TrimSpace(query.Get("sync_status"))
	switch {
	case raw == "":
		return SyncStatusCurrent, nil
	case raw == apiSyncStatusAny:
		return "", nil
	case SyncStatus(raw).IsValid():
		return SyncStatus(raw), nil
	default:
		return "", fmt.Errorf("invalid sync_status: %q must be current, stale, unknown or any", raw)
	}
}

func badRequest(err error) error {
	return &httpresponse.Error{Status: http.StatusBadRequest, Message: err.Error()}
}

// validateQueryParams rejects a parameter the endpoint does not read, one
// supplied blank, or one supplied more than once. Otherwise the filter would
// drop out, or keep only its first value, and the caller would get a 200.
func validateQueryParams(query url.Values, allowed ...string) error {
	// Middleware resolves ?tenant= on every route and leaves it in the URL.
	accepted := append(slices.Clone(allowed), router.TenantQueryParam)

	var unknown, empty, repeated []string
	for name, values := range query {
		switch {
		case !slices.Contains(accepted, name):
			unknown = append(unknown, name)
		case name == router.TenantQueryParam:
		case len(values) > 1:
			repeated = append(repeated, name)
		case strings.TrimSpace(values[0]) == "":
			empty = append(empty, name)
		}
	}

	// Sorted because map iteration order would otherwise vary between requests.
	slices.Sort(accepted)
	if len(unknown) > 0 {
		slices.Sort(unknown)
		return fmt.Errorf("unknown query parameter(s): %s; this endpoint accepts %s",
			strings.Join(unknown, ", "), strings.Join(accepted, ", "))
	}
	if len(repeated) > 0 {
		slices.Sort(repeated)
		return fmt.Errorf("repeated query parameter(s): %s; send one comma-separated value",
			strings.Join(repeated, ", "))
	}
	if len(empty) > 0 {
		slices.Sort(empty)
		return fmt.Errorf("empty query parameter(s): %s; omit a parameter rather than sending it blank",
			strings.Join(empty, ", "))
	}
	return nil
}

// parseCSVParam splits a comma-separated parameter, rejecting one that is present
// but yields no entries, such as ",," — the store would read that as no filter.
func parseCSVParam(query url.Values, name string) ([]string, error) {
	raw := query.Get(name)
	values := sliceutil.SplitAndTrim(raw)
	if raw != "" && len(values) == 0 {
		return nil, fmt.Errorf("invalid %s: no values", name)
	}
	return values, nil
}

// parsePositiveIntParam reads a 1-or-greater integer query parameter, returning
// defaultValue when absent and rejecting anything above maxValue.
func parsePositiveIntParam(query url.Values, name string, defaultValue, maxValue int) (int, error) {
	raw := strings.TrimSpace(query.Get(name))
	if raw == "" {
		return defaultValue, nil
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("invalid %s: must be an integer between 1 and %d", name, maxValue)
	}
	if parsed < 1 {
		return 0, fmt.Errorf("invalid %s: must be at least 1", name)
	}
	if parsed > maxValue {
		return 0, fmt.Errorf("invalid %s: %d exceeds the maximum of %d", name, parsed, maxValue)
	}
	return parsed, nil
}
