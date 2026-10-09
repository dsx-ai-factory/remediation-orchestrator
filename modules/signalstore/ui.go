// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package signalstore

import (
	"context"
	"embed"
	"fmt"
	"html/template"
	"log"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm/slurmutil"
)

//go:embed templates/*
var templateFS embed.FS

type ui struct {
	client             signalstore.Client
	temporalUIBasePath string
}

// ServeMux is used to return additional http servers from a module
func (sui *ui) registerAuthorizedRoutes(mux *authz.AuthorizedMux) {
	mux.HandleFunc("GET /debug/signals/", rbac.ScopeSignalsRead, sui.workflowSignalsPage)

	mux.HandleFunc("POST /debug/signals/{signal_id}/reset", rbac.ScopeSignalsWrite, sui.resetSignal)
	mux.HandleFunc("POST /debug/signals/{signal_id}/remove", rbac.ScopeSignalsWrite, sui.removeSignal)
}

// workflowSignalsPage renders the HTML list page.
func (sui *ui) workflowSignalsPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// Get all known node kinds
	kinds, err := sui.getDistinctKinds(r.Context())
	if err != nil {
		log.Printf("could get distinct signal kinds: %s", err.Error())
		http.Error(w, "Failed to get distinct signal kinds", http.StatusInternalServerError)
		return
	}

	// Create node history table
	table, err := sui.createSignalTable(ctx, kinds)
	if err != nil {
		log.Printf("could not create signal table: %s", err.Error())
		http.Error(w, "Failed to create signal table", http.StatusInternalServerError)
		return
	}

	// Get total count of signals for the header stats
	totalSignals, err := sui.getTotalSignalCount(ctx)
	if err != nil {
		log.Printf("could not get total signal count: %s", err.Error())
		http.Error(w, "Failed to get total signal count", http.StatusInternalServerError)
		return
	}

	// Render the table within the overview page
	pageRenderer := func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		return htmlutil.RenderTemplateBytes(r.Context(), templateFS, "templates/signals.html", htmlutil.MapPage{
			"Table":              tableHTML,
			"Title":              "Workflow Signals",
			"TotalSignals":       totalSignals,
			"LastUpdated":        time.Now(),
			"TemporalUIBasePath": sui.temporalUIBasePath,
		})
	}

	// Use the table's handler
	handler := table.CreateHandler(pageRenderer)
	handler(w, r)
}

func (sui *ui) refreshTable(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// Get all known node kinds
	kinds, err := sui.getDistinctKinds(r.Context())
	if err != nil {
		log.Printf("could get distinct signal kinds: %s", err.Error())
		http.Error(w, "Failed to get distinct signal kinds", http.StatusInternalServerError)
		return
	}

	// Create node history table
	table, err := sui.createSignalTable(ctx, kinds)
	if err != nil {
		log.Printf("could not create signal table: %s", err.Error())
		http.Error(w, "Failed to create signal table", http.StatusInternalServerError)
		return
	}

	// Get total count of signals for the header stats
	totalSignals, err := sui.getTotalSignalCount(ctx)
	if err != nil {
		log.Printf("could not get total signal count: %s", err.Error())
		http.Error(w, "Failed to get total signal count", http.StatusInternalServerError)
		return
	}

	// Render the table within the overview page
	pageRenderer := func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		return nil, htmlutil.RenderPartialTemplateWithFuncs(r.Context(), templateFS, "templates/signals.html", "signals_table", w, htmlutil.MapPage{
			"Table":        tableHTML,
			"Title":        "Workflow Signals",
			"TotalSignals": totalSignals,
			"LastUpdated":  time.Now(),
		}, nil)
	}

	// Use the table's handler
	handler := table.CreateHandler(pageRenderer)
	handler(w, r)
}

// tableProvider implements htmlutil.DataProvider
type tableProvider struct {
	client signalstore.Client
}

// GetData fetches and filters node history data based on the provided request
func (p *tableProvider) GetData(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
	// Valid filter columns
	validFilters := map[string]struct{}{
		"name":        {},
		"kind":        {},
		"run_id":      {},
		"workflow_id": {},
	}

	var opts []signalstore.GetOption

	// Apply filters from the request to our args
	for column, value := range req.Filters {
		if value == "" {
			continue
		}

		// Check if the filter column is valid
		if _, ok := validFilters[column]; !ok {
			return htmlutil.TableData{}, fmt.Errorf("invalid filter column: %s", column)
		}

		switch column {
		case "kind":
			opts = append(opts, signalstore.WithKind(value))
		case "workflow_id":
			nf, err := slurmutil.NewNodeListFilter(value)
			if err != nil {
				return htmlutil.TableData{}, err
			}
			opts = append(opts, signalstore.WithWorkflowIDFilter(nf))
		case "run_id":
			opts = append(opts, signalstore.WithRunID(value))
		case "name":
			opts = append(opts, signalstore.WithName(value))
		}
	}

	opts = append(opts, signalstore.Paginated(req.Page, req.PageSize))

	signals, err := p.client.Get(ctx, opts...)
	if err != nil {
		return htmlutil.TableData{}, err
	}

	wfrunmap := make(map[string]*workflow.WorkflowExecutionInfo)
	if len(signals) > 0 {
		var query []string
		for _, signal := range signals {
			query = append(query, fmt.Sprintf("( WorkflowId = %q AND RunId = %q )", signal.WorkflowID, signal.RunID))
		}
		resp, err := temporalutil.ClientFromContext(ctx).ListWorkflow(ctx, &workflowservice.ListWorkflowExecutionsRequest{
			PageSize: int32(len(signals)),
			Query:    strings.Join(query, " OR "),
		})
		if err != nil {
			return htmlutil.TableData{}, err
		}
		for _, exec := range resp.Executions {
			wfrunmap[fmt.Sprintf("%s/%s", exec.Execution.WorkflowId, exec.Execution.RunId)] = exec
		}
	}

	// Format the data for the table
	tableRows := make([]any, len(signals))
	for i, signal := range signals {
		tagsMap := signal.Metadata
		wfrun, ok := wfrunmap[fmt.Sprintf("%s/%s", signal.WorkflowID, signal.RunID)]
		status := enums.WORKFLOW_EXECUTION_STATUS_UNSPECIFIED
		if ok && wfrun != nil {
			status = wfrun.Status
		}
		// The TableData expects rows to be a []any where each item is a map[string]any
		rowData := map[string]any{
			"name":               signal.ID.String(),
			"kind":               signal.Kind,
			"created_at":         signal.CreatedAt,
			"workflow_id":        signal.WorkflowID,
			"run_id":             signal.RunID,
			"workflow_status":    status,
			"metadata":           tagsMap,
			"first_attempted_at": signal.FirstAttemptedAt,
			"attempts":           signal.Attempts,
			"signal_id":          signal.ID.String(),
		}
		tableRows[i] = rowData
	}

	return htmlutil.TableData{
		TotalItems: len(signals),
		Rows:       tableRows,
	}, nil
}

// createSignalTable creates and configures the node history table
func (sui *ui) createSignalTable(ctx context.Context, kinds []string) (*htmlutil.Table, error) {
	// Create our data provider
	provider := &tableProvider{client: sui.client}

	// Capture temporalUIBasePath for use in column Href
	temporalUIBasePath := htmlutil.AuthorizedTemporalUIBaseURL(ctx)

	// Create field formatters for custom rendering
	fieldFormatters := map[string]htmlutil.FieldFormatter{
		"workflow_status": func(value any) template.HTML {
			val, ok := value.(enums.WorkflowExecutionStatus)
			if !ok {
				return ""
			}
			return template.HTML(htmlutil.TemporalStatusTag(val))
		},
		"created_at": func(value any) template.HTML {
			val, ok := value.(time.Time)
			if !ok || val.IsZero() {
				return ""
			}
			return template.HTML(fmt.Sprintf(`<time-renderer timestamp="%s"/>`, val.Format(time.RFC3339Nano)))
		},
		"first_attempted_at": func(value any) template.HTML {
			val, ok := value.(time.Time)
			if !ok || val.IsZero() {
				return ""
			}
			return template.HTML(fmt.Sprintf(`<time-renderer timestamp="%s"/>`, val.Format(time.RFC3339Nano)))
		},
	}

	// Define the possible kinds for the dropdown
	kindOptions := map[string]string{}
	for _, s := range kinds {
		kindOptions[s] = s
	}

	// Create sub-row formatter for metadata
	subRowFormatter := func(row any) template.HTML {
		rowMap, ok := row.(map[string]any)
		if !ok {
			return ""
		}
		metadataMap, ok := rowMap["metadata"].(map[string]any)
		if !ok || len(metadataMap) == 0 {
			return ""
		}
		keys := []string{}
		for key := range metadataMap {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		var tags []string
		var copyPairs []string
		for _, key := range keys {
			val := metadataMap[key]
			tagContent := fmt.Sprintf("%s: %v", key, val)
			tags = append(tags, fmt.Sprintf(`<nve-badge color="purple-plum">%s</nve-badge>`, tagContent))
			copyPairs = append(copyPairs, tagContent)
		}
		copyValue := strings.Join(copyPairs, ", ")
		return template.HTML(`<div style="margin-top: -3px; display: flex; align-items: center; gap: 2px"><span>Metadata:</span><nve-copy-button container="flat" size="sm" onclick="maestro.copyToClipboard(this.getAttribute('value'), { tooltipTrigger: this })" value="` + copyValue + `" aria-label="Copy all metadata"></nve-copy-button></div><div style="flex: 1; min-width: 0; display: flex; flex-wrap: wrap; gap: 4px">` + strings.Join(tags, " ") + `</div>`)
	}

	var rowContextMenuActions []htmlutil.RowAction
	if rbac.Allowed(ctx, rbac.ScopeSignalsWrite) {
		rowContextMenuActions = []htmlutil.RowAction{
			{
				IconName: "maestro-reset",
				Label:    "Reset",
				Hidden: func(row any) bool {
					m, ok := row.(map[string]any)
					if !ok {
						return true
					}
					attempts, _ := m["attempts"].(int)
					return attempts == 0
				},
				HtmlAttrs: func(row any) map[string]string {
					m, ok := row.(map[string]any)
					if !ok {
						return nil
					}
					id, _ := m["signal_id"].(string)
					if id == "" {
						return nil
					}
					return map[string]string{
						"hx-post":    fmt.Sprintf("/debug/signals/%s/reset", url.PathEscape(id)),
						"hx-target":  "#entrypoints-container",
						"hx-confirm": "Are you sure you want to reset the signal?",
						"hx-trigger": "click",
					}
				},
			},
			{
				IconName: "delete",
				Label:    "Delete",
				Status:   htmlutil.RowActionStatusDanger,
				HtmlAttrs: func(row any) map[string]string {
					m, ok := row.(map[string]any)
					if !ok {
						return nil
					}
					id, _ := m["signal_id"].(string)
					if id == "" {
						return nil
					}
					return map[string]string{
						"data-delete-signal": "",
						"data-endpoint":      fmt.Sprintf("/debug/signals/%s/remove", url.PathEscape(id)),
					}
				},
			},
		}
	}

	// Create our table
	table, err := htmlutil.NewTable(
		htmlutil.TableOptions{
			ID:              "workflow-signals",
			BasePath:        "/debug/signals",
			PageSizes:       []int{25, 50, 100, 250},
			FieldFormatters: fieldFormatters,
			SubRowAccordion: &htmlutil.SubRowAccordion{
				Enabled: true,
				IDField: "name",
			},
			SubRowFormatter: subRowFormatter,
			Columns: []htmlutil.Column{
				{
					ID:         "name",
					Header:     "Name",
					Field:      "name",
					Sortable:   false,
					Filterable: true,
					FilterType: "text",
					Width:      htmlutil.UuidColumnWidth,
				},
				{
					ID:         "created_at",
					Header:     "Created At",
					Field:      "created_at",
					Sortable:   true,
					Filterable: false,
					Width:      htmlutil.TimestampColumnWidth,
				},
				{
					ID:                                   "kind",
					Header:                               "Kind",
					Field:                                "kind",
					Sortable:                             false,
					Filterable:                           true,
					FilterType:                           "select",
					EnumOptions:                          kindOptions,
					Width:                                "200px",
					ShowCopyButtonWithFullContentTooltip: true,
				},
				{
					ID:                                   "workflow_id",
					Header:                               "Workflow ID",
					Field:                                "workflow_id",
					Sortable:                             false,
					Filterable:                           true,
					FilterType:                           "text",
					FilterDescription:                    slurmutil.NodeListFilterDescription,
					ShowCopyButtonWithFullContentTooltip: true,
					Href: func(row any) string {
						if temporalUIBasePath == "" {
							return ""
						}
						if m, ok := row.(map[string]any); ok {
							if workflowID, ok := m["workflow_id"].(string); ok && workflowID != "" {
								return temporalUIBasePath + "workflows/" + workflowID
							}
						}
						return ""
					},
					HrefTarget: "_blank",
				},
				{
					ID:         "run_id",
					Header:     "Run ID",
					Field:      "run_id",
					Sortable:   false,
					Filterable: false,
					FilterType: "text",
					Width:      htmlutil.UuidColumnWidth,
				},
				{
					ID:         "workflow_status",
					Header:     "Execution Status",
					Field:      "workflow_status",
					Sortable:   false,
					Filterable: false,
					FilterType: "text",
					Width:      "140px",
				},
				{
					ID:         "first_Attempted_at",
					Header:     "First Attempt",
					Field:      "first_Attempted_at",
					Sortable:   false,
					Filterable: false,
					Width:      htmlutil.TimestampColumnWidth,
				},
				{
					ID:         "attempts",
					Header:     "Attempts",
					Field:      "attempts",
					Sortable:   false,
					Filterable: false,
					Width:      "80px",
				},
			},
			RowContextMenuActions: rowContextMenuActions,
			DefaultSort: &htmlutil.SortOption{
				Column:    "created_at",
				Direction: htmlutil.SortDesc,
			},
		},
		provider,
	)

	return table, err
}

func (sui *ui) getTotalSignalCount(ctx context.Context) (totalCount int, err error) {
	if totalCount, err = sui.client.Count(ctx); err != nil {
		return 0, fmt.Errorf("failed to get total signal count: %w", err)
	}
	return totalCount, nil
}

func (sui *ui) getDistinctKinds(ctx context.Context) (kinds []string, err error) {
	if kinds, err = sui.client.Kinds(ctx); err != nil {
		return nil, fmt.Errorf("failed to get signal kinds: %w", err)
	}
	return kinds, nil
}

func (sui *ui) resetSignal(w http.ResponseWriter, r *http.Request) {
	signalID := r.PathValue("signal_id")

	if signalID == "" {
		http.Error(w, "Signal ID is required", http.StatusBadRequest)
		return
	}

	if err := sui.client.Reset(r.Context(), signalID); err != nil {
		slog.Error("Failed to reset signal", "error", err, "signal", signalID)
		http.Error(w, fmt.Sprintf("Failed to reset signal: %v", err), http.StatusInternalServerError)
		return
	}
	// reset the request's url because table.CreateHandler checks it against the table's basepath.
	r.URL.Path = "/debug/signals"
	sui.refreshTable(w, r)
}

func (sui *ui) removeSignal(w http.ResponseWriter, r *http.Request) {
	signalID := r.PathValue("signal_id")

	if signalID == "" {
		http.Error(w, "Signal ID is required", http.StatusBadRequest)
		return
	}

	if err := sui.client.Remove(r.Context(), signalID); err != nil {
		slog.Error("Failed to remove signal", "error", err, "signal", signalID)
		http.Error(w, fmt.Sprintf("Failed to remove signal: %v", err), http.StatusInternalServerError)
		return
	}

	// HTMX requests get a refreshed table partial; plain fetch gets a simple 200.
	if r.Header.Get("HX-Request") == "true" {
		r.URL.Path = "/debug/signals"
		sui.refreshTable(w, r)
		return
	}
	w.WriteHeader(http.StatusOK)
}
