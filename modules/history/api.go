// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package history

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/rbac"
)

/*
api.go includes the web handlers that produce JSON responses.
They are registered with the server mux and are accessible by HTTP request.
These functions are private. They begin with the prefix "api" and are named to match their route.
*/

// RegisterAuthorizedRoutes registers the module's API and UI routes.
func (mod *Module) RegisterAuthorizedRoutes(mux *authz.AuthorizedMux) {
	mod.apiRegisterRoutes(mux)
	mod.uiRegisterRoutes(mux)
}

// apiRegisterRoutes registers the modules web API routes
func (mod *Module) apiRegisterRoutes(mux *authz.AuthorizedMux) {
	// Maintain support the old URL pattern without /history in the path
	mux.HandleFunc("GET /api/v1/node_history", rbac.ScopeNodeView, mod.apiQuery) // -> /api/v1/history/query
	mux.HandleFunc("GET /api/v1/rg", rbac.ScopeNodeView, mod.apiRGQuery)         // -> /api/v1/history/rg/query

	// Going forward, endpoints will start with /history
	mux.HandleFunc("GET /api/v1/history/query", rbac.ScopeNodeView, mod.apiQuery)
	mux.HandleFunc("GET /api/v1/history/broken", rbac.ScopeNodeView, mod.apiBroken)
	mux.HandleFunc("GET /api/v1/history/broken_over_time", rbac.ScopeNodeView, mod.apiBrokenOverTime)
	mux.HandleFunc("GET /api/v1/history/events_by_type_over_time", rbac.ScopeNodeView, mod.apiEventsByTypeOverTime)
	mux.HandleFunc("GET /api/v1/history/known", rbac.ScopeNodeView, mod.apiKnown)
	mux.HandleFunc("GET /api/v1/history/recent_breakfixes", rbac.ScopeNodeView, mod.apiRecentBreakfixes)
	// API for Resource Governance is at /history/rg
	mux.HandleFunc("GET /api/v1/history/rg/query", rbac.ScopeNodeView, mod.apiRGQuery)
	mux.HandleFunc("GET /api/v1/history/rg/broken", rbac.ScopeNodeView, mod.apiRGBroken)
}

// apiParseArgs is a utility function that extracts the database query conditions from the web request.
func apiParseArgs(r *http.Request) (args QueryConditions, err error) {
	err = r.ParseForm()
	if err != nil {
		return QueryConditions{}, fmt.Errorf("could not parse form: %w", err)
	}
	from := r.FormValue("from")
	if from != "" {
		args.FromTime, err = time.Parse(time.RFC3339, from)
		if err != nil {
			args.FromTime, err = time.Parse(time.DateTime, from)
		}
		if err != nil {
			args.FromTime, err = time.Parse("2006-01-02T15:04:05", from)
		}
		if err != nil {
			return QueryConditions{}, fmt.Errorf("failed to parse 'from' argument: %w", err)
		}
	}
	to := r.FormValue("to")
	if to != "" {
		args.ToTime, err = time.Parse(time.RFC3339, to)
		if err != nil {
			args.ToTime, err = time.Parse(time.DateTime, to)
		}
		if err != nil {
			args.ToTime, err = time.Parse("2006-01-02T15:04:05", to)
		}
		if err != nil {
			return QueryConditions{}, fmt.Errorf("failed to parse 'to' argument: %w", err)
		}
	}
	offset := r.FormValue("offset")
	if offset != "" {
		args.Offset, err = strconv.Atoi(offset)
		if err != nil || args.Offset < 0 {
			return QueryConditions{}, fmt.Errorf("failed to parse 'offset' argument as a non-negative integer")
		}
	}
	limit := r.FormValue("limit")
	args.Limit = 1000
	if limit != "" {
		args.Limit, err = strconv.Atoi(limit)
		if err != nil || args.Limit < 0 {
			return QueryConditions{}, fmt.Errorf("failed to parse 'limit' argument as a non-negative integer")
		}
		if args.Limit <= 0 || args.Limit > 1000 {
			args.Limit = 1000
		}
	}
	sortBy := r.FormValue("sort_by")
	if sortBy != "" {
		args.SortBy = sortBy
	}
	sortOrder := r.FormValue("sort_order")
	if sortOrder != "" {
		args.SortOrder = sortOrder
	}
	eventTypesParam := r.FormValue("event_types")
	if eventTypesParam != "" {
		args.EventTypes = strings.Split(eventTypesParam, ",")
		for i := range args.EventTypes {
			args.EventTypes[i] = strings.ToUpper(strings.TrimSpace(args.EventTypes[i]))
		}
	}
	excludedEventTypes := r.FormValue("excluded_event_types")
	if excludedEventTypes != "" {
		args.ExcludedEventTypes = strings.Split(excludedEventTypes, ",")
		for i := range args.ExcludedEventTypes {
			args.ExcludedEventTypes[i] = strings.ToUpper(strings.TrimSpace(args.ExcludedEventTypes[i]))
		}
	}
	// Both lists land in an event_type IN clause, so an unknown name is a database error rather
	// than an empty result. Checked after the upper-casing above, which is what makes a lower-case
	// query string legal.
	if err = ValidateEventTypes(args.EventTypes); err != nil {
		return QueryConditions{}, err
	}
	if err = ValidateEventTypes(args.ExcludedEventTypes); err != nil {
		return QueryConditions{}, err
	}
	args.Hostname = r.FormValue("hostname")
	args.ClusterID = r.FormValue("cluster_id")
	return args, nil
}

func nodeHistoryToRGRecord(h *NodeHistory) *apiRGRecord {
	resolved := strings.EqualFold(h.Tags["resolved"], "true") || (h.Tags["resolved"] == "" && strings.EqualFold(h.Tags["status"], "CLOSED"))
	return &apiRGRecord{
		ID:       h.ID,
		Created:  h.CreatedAt.UTC().Format(time.RFC3339),
		Occurred: h.OccurredAt.UTC().Format(time.RFC3339),
		Broken: func() string {
			switch {
			case h.EventType == ENTERED_BREAKFIX || h.EventType == VALIDATION || h.EventType == REPAIR:
				return "maybe"
			case h.EventType == DIAGNOSED || h.EventType == QUARANTINE:
				return "yes"
			case strings.HasPrefix(h.EventType, "ASSIGNED_TO_") || h.EventType == AUTOMATED_REMEDIATION:
				if resolved {
					return "maybe"
				} else {
					return "yes"
				}
			case h.EventType == EXITED_BREAKFIX:
				return "no"
			default:
				return ""
			}
		}(),
		Owner: func() string {
			switch h.EventType {
			case ASSIGNED_TO_OPERATOR:
				return "sre"
			case ASSIGNED_TO_PROVIDER:
				return "csp"
			case EXITED_BREAKFIX:
				return "user"
			case ENTERED_BREAKFIX, VALIDATION, REPAIR, ASSIGNED_TO_ENGINEER, AUTOMATED_REMEDIATION, DIAGNOSED, QUARANTINE:
				return "dca"
			default:
				return ""
			}
		}(),
		Status:    h.EventType,
		Reason:    h.Tags["reason"],
		Component: h.Tags["component"],
		Signature: h.Tags["signature"],
		Ticket: func() *apiRGTicket {
			if h.Tags["ticket"] == "" {
				return nil
			}
			return &apiRGTicket{
				Number:   strings.ToUpper(h.Tags["ticket"]),
				Status:   strings.ToUpper(h.Tags["status"]),
				Resolved: resolved,
			}
		}(),
		NodeID:     h.Tags["serial"],
		Hostname:   h.Hostname,
		Datacenter: h.Tags["datacenter"],
		Cluster:    h.ClusterID,
		Model:      strings.ToUpper(h.Tags["model"]),
		BreakfixID: h.BreakfixID,
	}
}

// apiRGQueryResponse is the schema returned by apiRGQuery
type apiRGQueryResponse struct {
	Data       []*apiRGRecord `json:"data"`
	More       bool           `json:"more"`
	NextOffset int            `json:"next_offset,omitempty"`
}
type apiRGRecord struct {
	ID         int          `json:"id,omitempty"`
	Created    string       `json:"created,omitempty"`
	Occurred   string       `json:"occurred,omitempty"`
	Broken     string       `json:"broken,omitempty"`
	Owner      string       `json:"owner,omitempty"`
	Status     string       `json:"status,omitempty"`
	Reason     string       `json:"reason,omitempty"`
	Component  string       `json:"component,omitempty"`
	Signature  string       `json:"signature,omitempty"`
	Ticket     *apiRGTicket `json:"ticket,omitempty"`
	NodeID     string       `json:"node_id,omitempty"`
	Hostname   string       `json:"hostname,omitempty"`
	Cluster    string       `json:"cluster,omitempty"`
	Datacenter string       `json:"datacenter,omitempty"`
	Model      string       `json:"model,omitempty"`
	BreakfixID int          `json:"breakfix_id,omitempty"`
}
type apiRGTicket struct {
	Number   string `json:"number,omitempty"`
	Status   string `json:"status,omitempty"`
	Resolved bool   `json:"resolved"`
}

// apiRGQuery provides an API for Resource Governance (aka Nautilus) to crawl for the history records.
//
// @Summary Node history for RG.
// @Description Provides the node history formatted according to RG specs.
// @Tags history
// @Produce json
// @Param from query string false "From timestamp, RFC3339"
// @Param to query string false "To timestamp, RFC3339"
// @Param offset query int false "Offset for pagination"
// @Param limit query int false "Limit for pagination (default 1000, max 1000)"
// @Param sort_by query string false "Sort by field (id, hostname, event_type, occurred_at, created_at, cluster_id, breakfix_id)"
// @Param sort_order query string false "Sort order (asc, desc)"
// @Param hostname query string false "Filter by exact hostname"
// @Param cluster_id query string false "Filter by cluster ID"
// @Param event_types query string false "Comma-separated list of event types to include (e.g. SEEN,ENTERED_BREAKFIX)"
// @Param excluded_event_types query string false "Comma-separated list of event types to exclude"
// @Success 200 {object} apiRGQueryResponse
// @Failure 400 {string} string "Bad Request"
// @Failure 500 {string} string "Internal Server Error"
// @Router /api/v1/history/rg/query [get]
func (mod *Module) apiRGQuery(w http.ResponseWriter, r *http.Request) {
	args, err := apiParseArgs(r)
	if err != nil {
		mod.logger.Error(err.Error())
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	totalCount, nodeHistories, err := mod.Query(r.Context(), args)
	if err != nil {
		mod.logger.Error(err.Error())
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	more := args.Offset+len(nodeHistories) < totalCount

	// Prepare response per RG specs
	rgRecords := []*apiRGRecord{}
	for _, h := range nodeHistories {
		rgRecords = append(rgRecords, nodeHistoryToRGRecord(h))
	}

	// Encode result JSON
	w.Header().Set("Content-Type", "application/json")
	err = json.NewEncoder(w).Encode(&apiRGQueryResponse{
		Data: rgRecords,
		More: more,
		NextOffset: func() int {
			if more {
				return args.Offset + len(nodeHistories)
			}
			return 0
		}(),
	})
	if err != nil {
		log.Printf("error encoding JSON result: %s", err.Error())
		http.Error(w, "Failed to render results", http.StatusInternalServerError)
		return
	}
}

// apiQueryResponse is the schema returned by apiQuery
type apiQueryResponse struct {
	Data       []*NodeHistory `json:"data"`
	More       bool           `json:"more"`
	NextOffset int            `json:"next_offset,omitempty"`
}

// apiQuery provides an API to the history records.
//
// @Summary Node history.
// @Description Provides the node history.
// @Tags history
// @Produce json
// @Param from query string false "From timestamp, RFC3339"
// @Param to query string false "To timestamp, RFC3339"
// @Param offset query int false "Offset for pagination"
// @Param limit query int false "Limit for pagination (default 1000, max 1000)"
// @Param sort_by query string false "Sort by field (id, hostname, event_type, occurred_at, created_at, cluster_id, breakfix_id)"
// @Param sort_order query string false "Sort order (asc, desc)"
// @Param hostname query string false "Filter by exact hostname"
// @Param cluster_id query string false "Filter by cluster ID"
// @Param event_types query string false "Comma-separated list of event types to include (e.g. SEEN,ENTERED_BREAKFIX)"
// @Param excluded_event_types query string false "Comma-separated list of event types to exclude"
// @Success 200 {object} apiQueryResponse
// @Failure 400 {string} string "Bad Request"
// @Failure 500 {string} string "Internal Server Error"
// @Router /api/v1/history/query [get]
func (mod *Module) apiQuery(w http.ResponseWriter, r *http.Request) {
	args, err := apiParseArgs(r)
	if err != nil {
		mod.logger.Error(err.Error())
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	totalCount, nodeHistories, err := mod.Query(r.Context(), args)
	if err != nil {
		mod.logger.Error(err.Error())
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	more := args.Offset+len(nodeHistories) < totalCount

	// Encode result JSON
	w.Header().Set("Content-Type", "application/json")
	err = json.NewEncoder(w).Encode(&apiQueryResponse{
		Data: nodeHistories,
		More: more,
		NextOffset: func() int {
			if more {
				return args.Offset + len(nodeHistories)
			}
			return 0
		}(),
	})
	if err != nil {
		mod.logger.Error(err.Error())
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
}

// apiBrokenResponse is the schema returned by apiBroken
type apiBrokenResponse map[string][]*NodeHistory

// apiBroken provides an API to the most recent history records per hostname.
//
// @Summary Node history snapshot.
// @Description Provides the node history snapshot.
// @Tags history
// @Produce json
// @Success 200 {object} apiBrokenResponse
// @Failure 400 {string} string "Bad Request"
// @Failure 500 {string} string "Internal Server Error"
// @Router /api/v1/history/broken [get]
func (mod *Module) apiBroken(w http.ResponseWriter, r *http.Request) {
	nodeHistory, err := mod.BrokenNodes(r.Context())
	if err != nil {
		mod.logger.Error(err.Error())
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	err = json.NewEncoder(w).Encode(nodeHistory)
	if err != nil {
		mod.logger.Error(err.Error())
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
}

// apiRecentBreakfixesResponse is the schema returned by apiRecentBreakfixes
type apiRecentBreakfixesResponse map[string][]*NodeHistory

// apiRecentBreakfixes provides an API to the most recent history records per hostname.
//
// @Summary Node history snapshot.
// @Description Provides the node history snapshot.
// @Tags history
// @Produce json
// @Success 200 {object} apiRecentBreakfixesResponse
// @Failure 400 {string} string "Bad Request"
// @Failure 500 {string} string "Internal Server Error"
// @Router /api/v1/history/recent_breakfixes [get]
func (mod *Module) apiRecentBreakfixes(w http.ResponseWriter, r *http.Request) {
	nodeHistory, err := mod.RecentBreakfixes(r.Context())
	if err != nil {
		mod.logger.Error(err.Error())
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	err = json.NewEncoder(w).Encode(nodeHistory)
	if err != nil {
		mod.logger.Error(err.Error())
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
}

// apiRGBrokenResponse is the schema returned by apiRGBroken
type apiRGBrokenResponse map[int][]*apiRGRecord

// apiRGBroken returns the history events for currently running breakfix workflows.
//
// @Summary Node history snapshot.
// @Description Provides the node history snapshot.
// @Tags history
// @Produce json
// @Success 200 {object} apiRGBrokenResponse
// @Failure 400 {string} string "Bad Request"
// @Failure 500 {string} string "Internal Server Error"
// @Router /api/v1/history/rg/broken [get]
func (mod *Module) apiRGBroken(w http.ResponseWriter, r *http.Request) {
	nodeHistory, err := mod.BrokenNodes(r.Context())
	if err != nil {
		mod.logger.Error(err.Error())
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// Prepare response per RG specs
	rgRecords := make(apiRGBrokenResponse)
	for breakfixID, hh := range nodeHistory {
		if len(hh) == 0 {
			continue
		}
		rgRecords[breakfixID] = []*apiRGRecord{}
		for _, h := range hh {
			rgRecords[breakfixID] = append(rgRecords[breakfixID], nodeHistoryToRGRecord(h))
		}
	}

	// Encode result JSON
	w.Header().Set("Content-Type", "application/json")
	err = json.NewEncoder(w).Encode(rgRecords)
	if err != nil {
		mod.logger.Error(err.Error())
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
}

// apiKnown returns a list of the hostnames known to exist.
//
// @Summary Hostnames known to exist.
// @Description Provides the list of known hostnames.
// @Tags history
// @Produce json
// @Param cluster_id query string false "Cluster ID"
// @Success 200 {array} string
// @Failure 400 {string} string "Bad Request"
// @Failure 500 {string} string "Internal Server Error"
// @Router /api/v1/history/known [get]
func (mod *Module) apiKnown(w http.ResponseWriter, r *http.Request) {
	args, err := apiParseArgs(r)
	if err != nil {
		mod.logger.Error(err.Error())
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	hostnames, err := mod.KnownHosts(r.Context(), args.ClusterID)
	if err != nil {
		mod.logger.Error(err.Error())
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	err = json.NewEncoder(w).Encode(hostnames)
	if err != nil {
		mod.logger.Error(err.Error())
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
}

// apiBrokenOverTimeResponse is the schema returned by apiBrokenOverTime
type apiBrokenOverTimeResponse struct {
	Timestamps []string `json:"timestamps"`
	Counts     []int    `json:"counts"`
	BucketSize string   `json:"bucket_size"`
}

// apiBrokenOverTime provides an API to get broken node counts over time for charting.
//
// @Summary Broken nodes count over time.
// @Description Provides the count of nodes in breakfix over time buckets for charting.
// @Tags history
// @Produce json
// @Param from query string true "From timestamp, RFC3339"
// @Param to query string true "To timestamp, RFC3339"
// @Param bucket_size query string false "Bucket size duration (e.g. '1h', '30m', '15m')" default("1h")
// @Success 200 {object} apiBrokenOverTimeResponse
// @Failure 400 {string} string "Bad Request"
// @Failure 500 {string} string "Internal Server Error"
// @Router /api/v1/history/broken_over_time [get]
func (mod *Module) apiBrokenOverTime(w http.ResponseWriter, r *http.Request) {
	err := r.ParseForm()
	if err != nil {
		mod.logger.Error("could not parse form", "error", err)
		http.Error(w, fmt.Sprintf("could not parse form: %v", err), http.StatusBadRequest)
		return
	}

	// Parse required from and to times
	fromStr := r.FormValue("from")
	if fromStr == "" {
		http.Error(w, "from parameter is required", http.StatusBadRequest)
		return
	}
	toStr := r.FormValue("to")
	if toStr == "" {
		http.Error(w, "to parameter is required", http.StatusBadRequest)
		return
	}

	fromTime, err := time.Parse(time.RFC3339, fromStr)
	if err != nil {
		fromTime, err = time.Parse(time.DateTime, fromStr)
	}
	if err != nil {
		fromTime, err = time.Parse("2006-01-02T15:04:05", fromStr)
	}
	if err != nil {
		http.Error(w, fmt.Sprintf("failed to parse 'from' parameter: %v", err), http.StatusBadRequest)
		return
	}

	toTime, err := time.Parse(time.RFC3339, toStr)
	if err != nil {
		toTime, err = time.Parse(time.DateTime, toStr)
	}
	if err != nil {
		toTime, err = time.Parse("2006-01-02T15:04:05", toStr)
	}
	if err != nil {
		http.Error(w, fmt.Sprintf("failed to parse 'to' parameter: %v", err), http.StatusBadRequest)
		return
	}

	// Parse optional bucket size, default to 1 hour
	bucketSizeStr := r.FormValue("bucket_size")
	if bucketSizeStr == "" {
		bucketSizeStr = "1h"
	}
	bucketSize, err := time.ParseDuration(bucketSizeStr)
	if err != nil {
		http.Error(w, fmt.Sprintf("failed to parse 'bucket_size' parameter: %v", err), http.StatusBadRequest)
		return
	}

	// Get the data
	timestamps, counts, err := mod.BrokenNodeCountOverTimeWithTimestamps(r.Context(), fromTime, toTime, bucketSize)
	if err != nil {
		mod.logger.Error("failed to get broken nodes over time", "error", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// Convert timestamps to RFC3339 strings for JSON
	timestampStrings := make([]string, len(timestamps))
	for i, ts := range timestamps {
		timestampStrings[i] = ts.UTC().Format(time.RFC3339)
	}

	// Encode result JSON
	w.Header().Set("Content-Type", "application/json")
	err = json.NewEncoder(w).Encode(&apiBrokenOverTimeResponse{
		Timestamps: timestampStrings,
		Counts:     counts,
		BucketSize: bucketSizeStr,
	})
	if err != nil {
		mod.logger.Error("error encoding JSON result", "error", err)
		http.Error(w, "Failed to render results", http.StatusInternalServerError)
		return
	}
}

// apiEventsByTypeOverTimeResponse is the schema returned by apiEventsByTypeOverTime
type apiEventsByTypeOverTimeResponse struct {
	Timestamps []string         `json:"timestamps"`
	Series     map[string][]int `json:"series"` // event_type -> counts per bucket
	BucketSize string           `json:"bucket_size"`
}

// apiEventsByTypeOverTime provides an API to get event counts by type over time for charting.
//
// @Summary Event counts by type over time.
// @Description Provides counts of specific event types over time buckets for charting.
// @Tags history
// @Produce json
// @Param from query string true "From timestamp, RFC3339"
// @Param to query string true "To timestamp, RFC3339"
// @Param bucket_size query string false "Bucket size duration (e.g. '1h', '30m')" default("1h")
// @Param event_types query string true "Comma-separated list of event types"
// @Success 200 {object} apiEventsByTypeOverTimeResponse
// @Failure 400 {string} string "Bad Request"
// @Failure 500 {string} string "Internal Server Error"
// @Router /api/v1/history/events_by_type_over_time [get]
func (mod *Module) apiEventsByTypeOverTime(w http.ResponseWriter, r *http.Request) {
	err := r.ParseForm()
	if err != nil {
		mod.logger.Error("could not parse form", "error", err)
		http.Error(w, fmt.Sprintf("could not parse form: %v", err), http.StatusBadRequest)
		return
	}

	// Parse required from and to times
	fromStr := r.FormValue("from")
	if fromStr == "" {
		http.Error(w, "from parameter is required", http.StatusBadRequest)
		return
	}
	toStr := r.FormValue("to")
	if toStr == "" {
		http.Error(w, "to parameter is required", http.StatusBadRequest)
		return
	}

	fromTime, err := time.Parse(time.RFC3339, fromStr)
	if err != nil {
		fromTime, err = time.Parse(time.DateTime, fromStr)
	}
	if err != nil {
		fromTime, err = time.Parse("2006-01-02T15:04:05", fromStr)
	}
	if err != nil {
		http.Error(w, fmt.Sprintf("failed to parse 'from' parameter: %v", err), http.StatusBadRequest)
		return
	}

	toTime, err := time.Parse(time.RFC3339, toStr)
	if err != nil {
		toTime, err = time.Parse(time.DateTime, toStr)
	}
	if err != nil {
		toTime, err = time.Parse("2006-01-02T15:04:05", toStr)
	}
	if err != nil {
		http.Error(w, fmt.Sprintf("failed to parse 'to' parameter: %v", err), http.StatusBadRequest)
		return
	}

	// Parse optional bucket size, default to 1 hour
	bucketSizeStr := r.FormValue("bucket_size")
	if bucketSizeStr == "" {
		bucketSizeStr = "1h"
	}
	bucketSize, err := time.ParseDuration(bucketSizeStr)
	if err != nil {
		http.Error(w, fmt.Sprintf("failed to parse 'bucket_size' parameter: %v", err), http.StatusBadRequest)
		return
	}

	// Parse required event_types parameter
	eventTypesStr := r.FormValue("event_types")
	if eventTypesStr == "" {
		http.Error(w, "event_types parameter is required", http.StatusBadRequest)
		return
	}
	requestedEventTypes := strings.Split(eventTypesStr, ",")
	for i, et := range requestedEventTypes {
		requestedEventTypes[i] = strings.ToUpper(strings.TrimSpace(et))
	}
	// The column is an enum, so an unknown name is a database error rather than an empty result.
	// Caught here it is the caller's bad request, not a server fault. Checked after the upper-casing
	// above, which is what makes a lower-case query string legal here as it is on the listing
	// endpoints.
	if err = ValidateEventTypes(requestedEventTypes); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Get the data
	timestamps, series, err := mod.EventCountOverTimeByType(r.Context(), fromTime, toTime, bucketSize, requestedEventTypes)
	if err != nil {
		mod.logger.Error("failed to get event counts by type over time", "error", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// Convert timestamps to RFC3339 strings for JSON
	timestampStrings := make([]string, len(timestamps))
	for i, ts := range timestamps {
		timestampStrings[i] = ts.UTC().Format(time.RFC3339)
	}

	// Encode result JSON
	w.Header().Set("Content-Type", "application/json")
	err = json.NewEncoder(w).Encode(&apiEventsByTypeOverTimeResponse{
		Timestamps: timestampStrings,
		Series:     series,
		BucketSize: bucketSizeStr,
	})
	if err != nil {
		mod.logger.Error("error encoding JSON result", "error", err)
		http.Error(w, "Failed to render results", http.StatusInternalServerError)
		return
	}
}
