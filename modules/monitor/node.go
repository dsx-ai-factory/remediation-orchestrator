// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package monitor

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
)

const (
	nodeHistoryLimit = 1000
)

var ErrNotFound = errors.New("NotFound")

// excludedTagKeys are tag keys that already have dedicated columns and are omitted from dynamic tag columns.
var excludedTagKeys = []string{
	"hostname",
	"ticket", // Displayed in Ticket column
	"status", // Displayed in Ticket Status column
}

// getNode retrieves all information about a node. If the node is not found in
// slurm_nodes, it will still return partial information if available from other sources.
func (m *Module) getNode(ctx context.Context, nodeID string) (*Node, error) {
	// Get node and its history
	node, err := m.getNodeHistory(ctx, nodeID)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch node history: %w", err)
	}

	// Get node jira issues
	node.Issues, err = m.parseNodeIssues(node.History.Events)
	if err != nil {
		return nil, fmt.Errorf("failed to parse node issues: %w", err)
	}

	// Generate timeline if breakfixID is available
	if node.BreakfixID > 0 {
		node.Timeline = m.generateNodeTimeline(ctx, node.BreakfixID)
	} else {
		node.Timeline = template.HTML(`<span class="text-xs text-gray-400">No timeline available</span>`)
	}

	// Get node slurm data
	if m.slurm != nil {
		slurmInfo, err := m.slurm.GetNodeByKeyCtx(ctx, node.NodeID)
		if err != nil {
			if errors.Is(err, slurm.ErrNodeNotFound) {
				node.SlurmState = "Node not found in Slurm"
				return node, nil
			}
			return nil, fmt.Errorf("failed to get node slurm data: %w", err)
		}
		node.SlurmState = strings.Join(slurmInfo.ScontrolState, ", ")
		node.Reason = slurmInfo.Reason
		node.ReasonChangedAt = slurmInfo.ReasonChangedAt
		if !slurmInfo.ReasonChangedAt.IsZero() {
			node.ReasonUpdatedAgo = htmlutil.FormatDuration(time.Since(slurmInfo.ReasonChangedAt))
		} else {
			node.ReasonUpdatedAgo = ""
		}
		node.Reservation = strings.Join(slurmInfo.ActiveReservations, ", ")
		node.SlurmDataAge = htmlutil.FormatDuration(time.Since(slurmInfo.UpdatedAt))
		node.SlurmSyncInterval = m.slurm.GetSyncInterval().String()

		// Populate array fields for formatted display
		node.SlurmStates = slurmInfo.ScontrolState
		node.SlurmReservations = slurmInfo.ActiveReservations
		node.SlurmPartitions = slurmInfo.Partitions
		node.SlurmLastBusyAt = slurmInfo.LastBusyAt
	}

	return node, nil
}

// resolveSerialToHostname looks up the most recent history event with the given serial tag
// and returns the associated hostname.
func (m *Module) resolveSerialToHostname(ctx context.Context, serial string) (string, error) {
	_, records, err := m.history.Query(ctx, history.QueryConditions{
		Tags:      map[string]string{"serial": serial},
		SortBy:    "occurred_at",
		SortOrder: "desc",
		Limit:     1,
	})
	if err != nil {
		return "", fmt.Errorf("query history by serial: %w", err)
	}
	if len(records) == 0 {
		return "", ErrNotFound
	}
	return records[0].Hostname, nil
}

// getNodeHistory returns Node with a list of NodeHistoryEntry sorted by occurrence time (descending)
func (m *Module) getNodeHistory(ctx context.Context, nodeID string) (*Node, error) {
	total, data, err := m.history.Query(ctx, history.QueryConditions{
		Hostname:  nodeID,
		SortBy:    "occurred_at",
		SortOrder: "desc",
		Limit:     nodeHistoryLimit,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to get node history: %w", err)
	}
	if len(data) == 0 {
		return &Node{
			NodeID: nodeID,
			History: NodeHistory{
				Events: []NodeHistoryEntry{},
				More:   false,
			},
		}, nil
	}

	nodeEvent := data[0]
	currentState, err := getCurrentNodeStatus(data)
	if err != nil {
		currentState = nodeEvent // fallback to the latest event if error
	}
	historyEntries := make([]NodeHistoryEntry, len(data))

	// Find the breakfixID from the events and collect unique serials with time ranges
	var breakfixID int
	var workflowID string
	type serialTimeRange struct {
		firstSeen time.Time
		lastSeen  time.Time
	}
	serialRanges := make(map[string]*serialTimeRange) // Track time range for each serial
	for _, event := range data {
		if event.BreakfixID > 0 && event.EventType == history.ENTERED_BREAKFIX {
			breakfixID = event.BreakfixID
			workflowID = event.WorkflowID
			break
		}
	}

	for i, event := range data {
		historyEntries[i] = NodeHistoryEntry{
			Timestamp:  event.OccurredAt,
			EventType:  event.EventType,
			Details:    event.Tags["reason"],
			IssueKey:   event.Tags["ticket"],
			Resolved:   event.Tags["resolved"],
			Status:     event.Tags["status"],
			WorkflowID: event.WorkflowID,
		}
		// Collect unique serial numbers with their time ranges
		if serial := event.Tags["serial"]; serial != "" {
			if existing, ok := serialRanges[serial]; !ok {
				serialRanges[serial] = &serialTimeRange{
					firstSeen: event.OccurredAt,
					lastSeen:  event.OccurredAt,
				}
			} else {
				if event.OccurredAt.Before(existing.firstSeen) {
					existing.firstSeen = event.OccurredAt
				}
				if event.OccurredAt.After(existing.lastSeen) {
					existing.lastSeen = event.OccurredAt
				}
			}
		}
	}

	// Convert to sorted slice (by last seen timestamp, newest first)
	var historicalSerials []SerialWithTimestamp
	for serial, timeRange := range serialRanges {
		historicalSerials = append(historicalSerials, SerialWithTimestamp{
			Serial:    serial,
			FirstSeen: timeRange.firstSeen,
			LastSeen:  timeRange.lastSeen,
		})
	}
	sort.Slice(historicalSerials, func(i, j int) bool {
		return historicalSerials[i].LastSeen.After(historicalSerials[j].LastSeen)
	})

	node := &Node{
		NodeID:             nodeID,
		Hostname:           nodeEvent.Hostname,
		Datacenter:         m.datacenter,
		ClusterID:          nodeEvent.ClusterID,
		LastSeen:           nodeEvent.OccurredAt,
		LastSeenStrAgo:     htmlutil.FormatDuration(time.Since(nodeEvent.OccurredAt)),
		BreakfixState:      currentState.EventType,
		BreakfixStateBadge: history.FormatEventTypeBadge(currentState.EventType),
		WorkflowID:         workflowID,
		BreakfixID:         breakfixID,
		HistoricalSerials:  historicalSerials,
		History: NodeHistory{
			Events: historyEntries,
			More:   total > nodeHistoryLimit,
		},
	}

	return node, nil
}

// parseNodeIssues parses the node history to get the jira issues
func (m *Module) parseNodeIssues(events []NodeHistoryEntry) ([]NodeJiraIssue, error) {
	issues := make([]NodeJiraIssue, 0)
	for _, event := range events {
		if event.IssueKey != "" {
			var url string
			var status string

			// Check if the issue key matches any prefix in the ticket map
			// iterate in deterministic order – longest prefix first
			keys := make([]string, 0, len(m.ticketPrefixURLMap))
			for prefix := range m.ticketPrefixURLMap {
				keys = append(keys, prefix)
			}
			sort.Slice(keys, func(i, j int) bool {
				return len(keys[i]) > len(keys[j])
			})

			found := false
			for _, key := range keys {
				config := m.ticketPrefixURLMap[key]
				if strings.HasPrefix(event.IssueKey, key) {
					url = fmt.Sprintf("%s%s", config.BaseURL, event.IssueKey)
					status = event.Status
					found = true
					break
				}
			}

			// If no matching prefix found, use default behavior
			if !found {
				url = ""
				status = fmt.Sprintf("Resolved: %s", event.Resolved)
			}

			issues = append(issues, NodeJiraIssue{
				IssueKey: event.IssueKey,
				Status:   status,
				URL:      url,
			})
		}
	}
	return issues, nil
}

// nodeHistoryTableProvider implements htmlutil.DataProvider for a single node's history
type nodeHistoryTableProvider struct {
	history *history.Module
	nodeID  string
}

func (dp *nodeHistoryTableProvider) GetData(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
	if dp.history == nil || dp.nodeID == "" {
		return htmlutil.TableData{}, fmt.Errorf("history module or nodeID not set")
	}
	_, events, err := dp.history.Query(ctx, history.QueryConditions{
		Hostname:  dp.nodeID,
		SortBy:    "occurred_at",
		SortOrder: "desc",
		Limit:     nodeHistoryLimit,
	})
	if err != nil {
		return htmlutil.TableData{}, err
	}

	// Filtering (by event type, etc)
	filtered, err := filterTableRows(events, req.Filters)
	if err != nil {
		return htmlutil.TableData{}, err
	}

	// Sorting (default is occurred_at desc, but support asc)
	if req.SortColumn != "" {
		filtered = sortTableRows(filtered, req.SortColumn, req.SortDir)
	}
	if req.SortColumn == "occurred_at" && req.SortDir == htmlutil.SortAsc {
		filtered = reverseTableRows(filtered)
	}

	total := len(filtered)
	// Pagination
	paged := paginateTableRows(filtered, req.Page, req.PageSize)

	// Format for table
	rows := make([]any, len(paged))
	for i, e := range paged {
		details := e.Tags["reason"]
		if details == "" {
			details = e.Tags["message"]
		}
		row := map[string]any{
			"breakfix_id": e.BreakfixID,
			"timestamp":   e.OccurredAt,
			"event_type":  e.EventType,
			"details":     details,
			"ticket_key":  e.Tags["ticket"],
			"ticket_status": map[string]string{
				"status": e.Tags["status"],
				"key":    e.Tags["ticket"],
			},
			"workflow_info": map[string]any{
				"workflow_id": e.WorkflowID,
				"run_id":      e.RunID,
			},
			"tags": e.Tags,
		}
		for k, v := range e.Tags {
			row["tag_"+strings.ReplaceAll(k, "-", "_")] = v
		}
		rows[i] = row
	}

	return htmlutil.TableData{
		Rows:       rows,
		TotalItems: total,
	}, nil
}

type NodeHistoryTableConfig struct {
	NodeID              string
	History             *history.Module
	ticketMap           map[string]ticketSettings
	WorkflowLogsBaseURL string
}

func getNodeHistoryTable(r *http.Request, cfg NodeHistoryTableConfig) (*htmlutil.Table, error) {
	ctx := r.Context()
	provider := &nodeHistoryTableProvider{
		history: cfg.History,
		nodeID:  cfg.NodeID,
	}

	// Fetch event types from the history module for the filter dropdowns
	eventTypes, err := cfg.History.DistinctEventTypes(ctx)
	if err != nil {
		eventTypes = []string{} // fallback to empty if error
	}

	ticketStatuses, err := cfg.History.DistinctTicketStatuses(ctx)
	if err != nil {
		ticketStatuses = []string{} // fallback to empty if error
	}

	// Get the current (most recent) session ID for this node to show in tooltips
	currentSessionID := 0
	_, recentEvents, err := cfg.History.Query(ctx, history.QueryConditions{
		Hostname:  cfg.NodeID,
		SortBy:    "breakfix_id",
		SortOrder: "desc",
		Limit:     1,
	})
	if err == nil && len(recentEvents) > 0 {
		currentSessionID = recentEvents[0].BreakfixID
	}

	columns := []htmlutil.Column{
		{ID: "breakfix_id", Header: "Breakfix ID", Field: "breakfix_id", Sortable: false, Filterable: false, Width: "100px"},
		{ID: "timestamp", Header: "Timestamp", Field: "timestamp", Sortable: true, Filterable: false, Width: htmlutil.TimestampColumnWidth},
		{ID: "event_type", Header: "State", Field: "event_type", Sortable: false, Filterable: true, FilterType: "select", EnumOptions: toEnumOptions(eventTypes), Width: htmlutil.EventTypeColumnWidth},
		{ID: "details", Header: "Details", Field: "details", Sortable: false, Filterable: false, Width: "minmax(120px, 1fr)", ShowCopyButtonWithFullContentTooltip: true},
		{ID: "ticket_key", Header: "Ticket", Field: "ticket_key", Sortable: false, Filterable: true, FilterType: "text", Width: "160px"},
		{ID: "ticket_status", Header: "Ticket Status", Field: "ticket_status", Sortable: false, Filterable: true, FilterType: "select", EnumOptions: toEnumOptions(ticketStatuses), Width: "160px"},
	}

	// get distinct tag keys
	distinctTagKeys, err := cfg.History.DistinctTagKeys(ctx)
	if err != nil {
		distinctTagKeys = []string{} // fallback to empty if error
	}
	tagColumns := make([]htmlutil.Column, 0)
	for _, key := range distinctTagKeys {
		if !slices.Contains(excludedTagKeys, key) {
			tagColumns = append(tagColumns, htmlutil.Column{
				ID:     "tag_" + strings.ReplaceAll(key, "-", "_"),
				Header: "Tag: " + strings.Title(strings.ReplaceAll(key, "_", " ")),
				Field:  "tag_" + key,
				// Definite width avoids NVE minmax(auto, ...) which sizes header vs
				// cells differently when values are longer than the header label.
				Width:           "160px",
				HiddenByDefault: true,
				Filterable:      true,
				FilterType:      "text",
			})
		}
	}
	columns = append(columns, tagColumns...)

	temporalBase := htmlutil.AuthorizedTemporalUIBaseURL(ctx)
	fieldFormatters := MonitorFieldFormattersWithConfig(MonitorFieldFormattersConfig{
		TemporalBase:        temporalBase,
		WorkflowLogsBaseURL: cfg.WorkflowLogsBaseURL,
		TicketMap:           cfg.ticketMap,
		CurrentSessionID:    currentSessionID,
	})

	// Create sub-row formatter for tags using the shared function from history module
	// Exclude tags that are already displayed in table columns or are redundant
	subRowFormatter := history.CreateTagsSubRowFormatterWithExclusions(cfg.ticketMap, []string{
		"ticket",   // Displayed in Ticket column
		"status",   // Displayed in Ticket Status column
		"reason",   // Displayed in Details column
		"hostname", // Redundant - this is the node page for this hostname
	})

	// Create row class formatter to gray out rows from older sessions
	rowClassFormatter := createSessionRowClassFormatter()

	grafanaBase := cfg.WorkflowLogsBaseURL
	extract := htmlutil.ExtractNestedWorkflowIDs("workflow_info")

	return htmlutil.NewTable(htmlutil.TableOptions{
		ID:              "node-history-table",
		BasePath:        "/monitor/node",
		Columns:         columns,
		PageSizes:       []int{25, 50, 100},
		DefaultSort:     &htmlutil.SortOption{Column: "timestamp", Direction: htmlutil.SortDesc},
		FieldFormatters: fieldFormatters,
		SubRowAccordion: &htmlutil.SubRowAccordion{
			Enabled: true,
			IDField: "timestamp",
		},
		RowActions: []htmlutil.RowAction{
			htmlutil.NewRowAction(htmlutil.Timeline(extract)),
			htmlutil.NewRowAction(htmlutil.TemporalWorkflow(temporalBase, extract)),
		},
		RowContextMenuActions: []htmlutil.RowAction{
			htmlutil.NewRowAction(htmlutil.Debug(extract)),
			htmlutil.NewRowAction(htmlutil.Grafana(grafanaBase, extract)),
		},
		SubRowFormatter:   subRowFormatter,
		RowClassFormatter: rowClassFormatter,
		ExtraQueryParams:  []string{"nodeId", "serial", router.TenantQueryParam},
		ResizableColumns:  true,
		ExportFormats: []htmlutil.ExportFormat{
			{
				Format: "CSV",
				Options: []htmlutil.ExportOption{
					{Label: "Filtered", URL: "#"},
					{Label: "Full", URL: monitorURL(r, "/monitor/node", url.Values{"format": []string{"csv"}, "nodeId": []string{cfg.NodeID}})},
				},
			},
		},
	}, provider)
}

// generateNodeTimeline generates a tiny-timeline component for a given breakfix ID
func (m *Module) generateNodeTimeline(ctx context.Context, breakfixID int) template.HTML {
	// Query history events for this breakfix ID
	_, events, err := m.history.QueryBreakfix(ctx, history.QueryConditions{
		BreakfixID: breakfixID,
		SortBy:     "occurred_at",
		SortOrder:  "desc",
		Limit:      100,
	})
	if err != nil {
		return template.HTML(`<span class="text-xs text-gray-400">No timeline</span>`)
	}

	return generateExpandedTimelineHTML(events)
}
