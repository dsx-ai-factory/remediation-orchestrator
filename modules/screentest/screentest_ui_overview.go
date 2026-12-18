// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

/*
* This file contains the UI endpoints for the screentest overview page and
* the screen test topology table.
 */

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/indexer"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/topology"
)

// NodeStatus captures the status of a node as we wish to display it in the UI.
type NodeStatus struct {
	Name         string       // our status name, for display in user-facing text
	BadgeStatus  string       // value for the badge "status" property
	Color        template.CSS // CSS color value that will be used in color codings for badges and waffle cells
	SortPriority int          // lower values appear first in waffle charts
}

// Keep badge and chart colors aligned with the shared status design tokens.
var (
	StatusRunning  = NodeStatus{Name: "running", BadgeStatus: "running", Color: template.CSS("var(--nve-sys-status-running-color)"), SortPriority: 1}
	StatusFailed   = NodeStatus{Name: "failed", BadgeStatus: "failed", Color: template.CSS("var(--nve-sys-status-failed-color)"), SortPriority: 2}
	StatusPassed   = NodeStatus{Name: "passed", BadgeStatus: "finished", Color: template.CSS("var(--nve-sys-status-finished-color)"), SortPriority: 3}
	StatusSkipped  = NodeStatus{Name: "skipped", BadgeStatus: "ignored", Color: template.CSS("var(--nve-sys-status-ignored-color)"), SortPriority: 4}
	StatusCanceled = NodeStatus{Name: "canceled", BadgeStatus: "stopping", Color: template.CSS("var(--nve-sys-status-stopping-color)"), SortPriority: 5}
	StatusUnknown  = NodeStatus{Name: "unknown", BadgeStatus: "unknown", Color: template.CSS("var(--nve-sys-status-unknown-color)"), SortPriority: 999}
)

// allStatuses is sorted by priority to match the waffle node display order
var allStatuses = []*NodeStatus{
	&StatusCanceled,
	&StatusFailed,
	&StatusPassed,
	&StatusRunning,
	&StatusSkipped,
	&StatusUnknown,
}

func init() {
	// ensure that the allStatuses slice is sorted by sort priority,
	// so that the waffle legend will be in the same sort order as the waffle cells
	slices.SortFunc(allStatuses, func(a, b *NodeStatus) int {
		return cmp.Compare(a.SortPriority, b.SortPriority)
	})
}

type NodeInfo struct {
	Hostname string
	Status   *NodeStatus
}

// WaffleNode is the structure expected by the waffle-chart webcomponent
// see waffle_chart.ts
type WaffleNode struct {
	Color          string `json:"color"`
	TooltipContent string `json:"tooltipContent"`
	LinkHref       string `json:"linkHref"`
	SortPriority   int    `json:"sortPriority"`
}

func (m *Module) handleClusterOverview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	type Summary struct {
		Total  int
		Counts map[string]int
	}

	registeredNodes, err := m.nodeRegistryProvider.ListNodesWithFiltersCtx(ctx, noderegistry.ListNodesWithFiltersArgs{
		Page:       1,
		PageSize:   math.MaxInt32,
		SyncStatus: noderegistry.SyncStatusCurrent,
	})
	if err != nil {
		m.logger.ErrorContext(r.Context(), "failed to get registered nodes", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to get nodes")
		return
	}
	hostnames := dedupeHostnames(registeredNodes.Nodes)
	latestEvents, err := history.GetLatestHistoryEvents(ctx, m.pool, "", "", hostnames, nil)
	if err != nil {
		m.logger.ErrorContext(r.Context(), "failed to get latest history events", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to get latest events")
		return
	}

	// screentest_history is the source of truth for test outcomes (PASSED/FAILED/RUNNING).
	// A second query to temporal_runs validates any RUNNING events, since a workflow can
	// terminate without writing a terminal history event, leaving the node stuck as RUNNING.
	seen := make(map[string]struct{})
	isRunning := make(map[string]bool)
	for _, event := range latestEvents {
		if event == nil || event.EventType != history.EventTypeRunning {
			continue
		}
		key := event.WorkflowID + "/" + event.RunID
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		run, rErr := m.temporalStore.GetIndexerRun(ctx, event.WorkflowID, event.RunID)
		if rErr != nil && !errors.Is(rErr, pgx.ErrNoRows) {
			m.logger.ErrorContext(r.Context(), "failed to check running workflows", "error", rErr, "workflow_id", event.WorkflowID, "run_id", event.RunID)
			htmlutil.WriteInternalServerError(w, r, "Failed to check running workflows")
			return
		}
		isRunning[event.RunID] = run != nil && !indexer.IsTerminalStatus(run.Status)
	}

	var displayNodes []*WaffleNode
	summary := &Summary{Total: 0, Counts: make(map[string]int)}
	for _, node := range hostnames {
		event := latestEvents[node]
		nodeStatus := statusForHistoryEvent(event)
		if event != nil && event.EventType == history.EventTypeRunning && !isRunning[event.RunID] {
			nodeStatus = &StatusUnknown
		}
		nodeInfo := NodeInfo{Hostname: node, Status: nodeStatus}
		displayNodes = append(displayNodes, &WaffleNode{
			Color:          string(nodeInfo.Status.Color),
			TooltipContent: fmt.Sprintf("<strong>%s</strong><br><nve-badge status=\"%s\">%s</nve-badge>", template.HTMLEscapeString(nodeInfo.Hostname), nodeInfo.Status.BadgeStatus, nodeInfo.Status.Name),
			LinkHref:       "/screen-test/node/" + url.PathEscape(nodeInfo.Hostname),
			SortPriority:   nodeInfo.Status.SortPriority,
		})
		summary.Counts[nodeInfo.Status.Name]++
		summary.Total++
	}

	templateData := htmlutil.MapPage{
		"Title":       "Cluster Status",
		"WaffleNodes": displayNodes,
		"Summary":     summary,
		"AllStatuses": allStatuses,
	}
	htmlutil.RenderTemplate(r.WithContext(ctx), templateFS, "templates/cluster_overview.html", w, templateData)
}

func statusForHistoryEvent(event *history.ScreenTestHistory) *NodeStatus {
	if event == nil {
		return &StatusUnknown
	}
	return statusForEventType(event.EventType)
}

func statusForEventType(eventType history.EventType) *NodeStatus {
	switch eventType {
	case history.EventTypeRunning:
		return &StatusRunning
	case history.EventTypePassed:
		return &StatusPassed
	case history.EventTypeFailed:
		return &StatusFailed
	case history.EventTypeUnknown:
		return &StatusUnknown
	case history.EventTypeSkipped:
		return &StatusSkipped
	case history.EventTypeCanceled:
		return &StatusCanceled
	default:
		return &StatusUnknown
	}
}

// getNodeInfoForBlock determines the status of each node in a given block.
func (m *Module) getNodeInfoForBlock(ctx context.Context, block *topology.Block) ([]*NodeInfo, error) {
	// ask the node registry to hand us back nodes that it actually knows about from among these possibilities
	registeredNodes, err := m.nodeRegistryProvider.ListNodesWithFiltersCtx(ctx, noderegistry.ListNodesWithFiltersArgs{
		ExactHostnamesFilter: block.Hostnames(),
		Page:                 1,
		PageSize:             math.MaxInt32,
		SyncStatus:           noderegistry.SyncStatusCurrent,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to get nodes: %w", err)
	}
	actualHostnames := dedupeHostnames(registeredNodes.Nodes)
	slices.Sort(actualHostnames) // we want a consistent sort order
	latestEvents, err := history.GetLatestHistoryEvents(ctx, m.pool, "", "", actualHostnames, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get latest events: %w", err)
	}
	result := make([]*NodeInfo, 0, len(actualHostnames))
	for _, hostname := range actualHostnames {
		result = append(result, &NodeInfo{
			Hostname: hostname, Status: statusForHistoryEvent(latestEvents[hostname]),
		})
	}
	return result, nil
}

func (m *Module) handleTopologyTable(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	tenantCtx := tenant.FromContext(ctx)
	if tenantCtx != nil && !tenantCtx.TopologyAvailable {
		var tenantConfigHref string
		if htmlutil.EnableOnboardingUI {
			tenantConfigHref = "/tenants"
			if tenantUUID := tenantCtx.PrimaryTenantUUID(); tenantUUID != nil {
				tenantConfigHref = fmt.Sprintf("/tenants/%s", tenantUUID.String())
			}
		}
		body, renderErr := htmlutil.RenderTemplateBytes(r.Context(), templateFS, "templates/screen_test_topology_table.html", htmlutil.MapPage{
			"Title":             "Latest Screen Test State by Topology Block",
			"TopologyAvailable": false,
			"TenantConfigHref":  tenantConfigHref,
		})
		if renderErr != nil {
			m.logger.ErrorContext(r.Context(), "failed to render topology table", "error", renderErr)
			htmlutil.WriteInternalServerError(w, r, "Failed to render topology table")
			return
		}
		_, _ = w.Write(body)
		return
	}

	table, tblErr := htmlutil.NewTable(htmlutil.TableOptions{
		ID:       "screentest-topology-table",
		BasePath: "/screen-test/cluster-topology",
		Columns: []htmlutil.Column{
			{ID: "block", Header: "Block", Filterable: true, MinWidth: "8ch", Width: "auto"},
			{ID: "nodes", Header: "Nodes"},
		},
		FieldFormatters: map[string]htmlutil.FieldFormatter{
			"nodes": func(value any) template.HTML {
				var nodes []*NodeInfo
				if nl, ok := value.([]*NodeInfo); ok {
					nodes = nl
				}
				displayNodes := make([]WaffleNode, len(nodes))
				for i, node := range nodes {
					displayNodes[i] = WaffleNode{
						Color:          string(node.Status.Color),
						TooltipContent: fmt.Sprintf("<strong>%s</strong><br><nve-badge status=\"%s\">%s</nve-badge>", template.HTMLEscapeString(node.Hostname), node.Status.BadgeStatus, node.Status.Name),
						LinkHref:       "/screen-test/node/" + url.PathEscape(node.Hostname),
					}
				}

				nodesJSON, err := json.Marshal(displayNodes)
				if err != nil {
					return template.HTML("[render error]")
				}
				return template.HTML(fmt.Sprintf("<waffle-chart nodes='%s' tooltip-id='nodes-tooltip' cell-size='1.666em' cell-gap='0.333em' nve-layout='row align:vertical-center'></waffle-chart>", template.HTMLEscapeString(string(nodesJSON))))
			},
		},
	}, &topologyTableProvider{module: m})

	if tblErr != nil {
		m.logger.ErrorContext(r.Context(), "failed to create topology table", "error", tblErr)
		htmlutil.WriteInternalServerError(w, r, "Failed to create topology table")
		return
	}

	pageRenderer := func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		return htmlutil.RenderTemplateBytes(r.Context(), templateFS, "templates/screen_test_topology_table.html", htmlutil.MapPage{
			"Table":             tableHTML,
			"Title":             "Latest Screen Test State by Topology Block",
			"TopologyAvailable": true,
		})
	}
	table.CreateHandler(pageRenderer)(w, r)
}

// topologyTableProvider implements the htmlutil.TableProvider interface for the screen test topology table.
type topologyTableProvider struct {
	module *Module
}

func (p *topologyTableProvider) GetData(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
	topo, getTopoErr := p.module.topologyProvider.GetTopologyCtx(ctx)
	if getTopoErr != nil {
		p.module.logger.Error("failed to get node topology for topology table", "error", getTopoErr)
		return htmlutil.TableData{}, fmt.Errorf("failed to get node topology")
	}
	if topo == nil {
		return htmlutil.TableData{}, fmt.Errorf("no topology available")
	}
	allBlocks := make([]*topology.Block, 0, len(topo.Blocks))
	blockFilter := req.Filters["block"]
	for _, b := range topo.Blocks {
		if blockFilter != "" && !strings.Contains(b.DisplayName(), blockFilter) {
			continue
		}
		allBlocks = append(allBlocks, b)
	}
	// sort by display name so the visible "Block" column is in order
	slices.SortFunc(allBlocks, func(a, b *topology.Block) int {
		return cmp.Compare(a.DisplayName(), b.DisplayName())
	})

	// now select the blocks on the requested page
	page := req.Page
	pageSize := req.PageSize
	startIndex := (page - 1) * pageSize
	if startIndex > len(allBlocks) {
		startIndex = len(allBlocks)
	}
	endIndex := startIndex + pageSize
	if endIndex > len(allBlocks) {
		endIndex = len(allBlocks)
	}
	selectedBlocks := allBlocks[startIndex:endIndex]

	// Determine the node statuses for the selected blocks
	// Doing this in parallel to speeds up the process considerably.
	type nodesResult struct {
		Block *topology.Block
		Nodes []*NodeInfo
		Err   error
	}
	nodesByBlock := make(map[*topology.Block][]*NodeInfo)
	nodeResultChan := make(chan *nodesResult)
	wg := sync.WaitGroup{}
	for _, block := range selectedBlocks {
		wg.Go(func() {
			nodes, err := p.module.getNodeInfoForBlock(ctx, block)
			nodeResultChan <- &nodesResult{Block: block, Nodes: nodes, Err: err}
		})
	}
	go func() {
		wg.Wait()
		close(nodeResultChan)
	}()

	// collect the results
	rows := make([]any, len(selectedBlocks))
	for result := range nodeResultChan {
		if result.Err != nil {
			return htmlutil.TableData{}, fmt.Errorf("failed to get nodes for block %s: %w", result.Block.Name, result.Err)
		}
		nodesByBlock[result.Block] = result.Nodes
	}

	for i, block := range selectedBlocks {
		rows[i] = map[string]any{
			"block": block.DisplayName(),
			"nodes": nodesByBlock[block],
		}
	}

	return htmlutil.TableData{
		Rows:       rows,
		TotalItems: len(allBlocks),
	}, nil
}
