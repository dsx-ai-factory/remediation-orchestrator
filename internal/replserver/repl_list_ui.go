// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package replserver

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
)

// replSessionForUI represents a REPL session formatted for display
type replSessionForUI struct {
	WorkflowID  string
	SessionName string
	Status      string
	Author      string
	StartTime   time.Time
	LastUpdate  time.Time
}

// replListTableProvider implements htmlutil.DataProvider for REPL sessions
type replListTableProvider struct {
	rs *REPLServer
	r  *http.Request
}

// GetData fetches and filters REPL session data based on the provided request
func (p *replListTableProvider) GetData(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
	sessions, err := p.rs.fetchAllREPLSessions(ctx, p.r)
	if err != nil {
		return htmlutil.TableData{}, err
	}

	// Apply filters
	filteredSessions := make([]replSessionForUI, 0, len(sessions))
	for _, s := range sessions {
		// Filter by workflow ID
		if idFilter := req.Filters["workflow_id"]; idFilter != "" {
			if !strings.Contains(strings.ToLower(s.WorkflowID), strings.ToLower(idFilter)) {
				continue
			}
		}

		// Filter by status
		if statusFilter := req.Filters["status"]; statusFilter != "" {
			if s.Status != statusFilter {
				continue
			}
		}

		if nameFilter := req.Filters["session_name"]; nameFilter != "" {
			if !strings.Contains(strings.ToLower(s.SessionName), strings.ToLower(nameFilter)) {
				continue
			}
		}

		// Filter by author
		if authorFilter := req.Filters["author"]; authorFilter != "" {
			if !strings.Contains(strings.ToLower(s.Author), strings.ToLower(authorFilter)) {
				continue
			}
		}

		filteredSessions = append(filteredSessions, s)
	}

	// Apply sorting
	if req.SortColumn != "" {
		sort.Slice(filteredSessions, func(i, j int) bool {
			var less bool
			switch req.SortColumn {
			case "workflow_id":
				less = filteredSessions[i].WorkflowID < filteredSessions[j].WorkflowID
			case "session_name":
				less = filteredSessions[i].SessionName < filteredSessions[j].SessionName
			case "status":
				less = filteredSessions[i].Status < filteredSessions[j].Status
			case "author":
				less = filteredSessions[i].Author < filteredSessions[j].Author
			case "start_time":
				less = filteredSessions[i].StartTime.Before(filteredSessions[j].StartTime)
			case "last_update":
				less = filteredSessions[i].LastUpdate.Before(filteredSessions[j].LastUpdate)
			default:
				less = filteredSessions[i].StartTime.After(filteredSessions[j].StartTime)
			}
			if req.SortDir == htmlutil.SortDesc {
				return !less
			}
			return less
		})
	}

	// Convert to table rows
	rows := make([]any, len(filteredSessions))
	for i, s := range filteredSessions {
		rows[i] = map[string]any{
			"workflow_id":  s.WorkflowID,
			"session_name": s.SessionName,
			"status":       s.Status,
			"author":       s.Author,
			"start_time":   s.StartTime,
			"last_update":  s.LastUpdate,
		}
	}

	// Apply pagination
	totalItems := len(rows)
	start := (req.Page - 1) * req.PageSize
	if start > len(rows) {
		start = len(rows)
	}
	end := start + req.PageSize
	if end > len(rows) {
		end = len(rows)
	}

	return htmlutil.TableData{
		Rows:       rows[start:end],
		TotalItems: totalItems,
	}, nil
}

// fetchAllREPLSessions retrieves REPL sessions from the database.
func (rs *REPLServer) fetchAllREPLSessions(ctx context.Context, r *http.Request) ([]replSessionForUI, error) {
	userID := router.UserFromRequest(r)

	// Filter by user if auth is required
	var filterUserID string
	if rs.requireAuth && userID != "" {
		filterUserID = userID
	}

	dbSessions, err := rs.store.ListREPLSessions(ctx, filterUserID)
	if err != nil {
		return nil, fmt.Errorf("failed to list REPL sessions: %w", err)
	}

	sessions := make([]replSessionForUI, 0, len(dbSessions))
	for _, s := range dbSessions {
		var lastUpdate time.Time
		if s.CompletedAt != nil {
			lastUpdate = *s.CompletedAt
		} else {
			lastUpdate = s.StartedAt
		}
		var sessionName string
		if s.SessionName != nil {
			sessionName = *s.SessionName
		}
		sessions = append(sessions, replSessionForUI{
			WorkflowID:  s.WorkflowID,
			SessionName: sessionName,
			Status:      s.Status,
			Author:      s.UserID,
			StartTime:   s.StartedAt,
			LastUpdate:  lastUpdate,
		})
	}

	return sessions, nil
}

// createREPLListTable creates the table for REPL sessions list
func (rs *REPLServer) createREPLListTable(r *http.Request) (*htmlutil.Table, error) {
	provider := &replListTableProvider{rs: rs, r: r}

	tenantSuffix := router.TenantQuerySuffix(r)

	// Field formatters for custom rendering
	fieldFormatters := map[string]htmlutil.FieldFormatter{
		"status": func(value any) template.HTML {
			status, ok := value.(string)
			if !ok {
				return template.HTML("")
			}
			return template.HTML(htmlutil.TemporalStatusTagFromString(status))
		},
		"start_time": func(value any) template.HTML {
			t, ok := value.(time.Time)
			if !ok {
				return template.HTML("")
			}
			return template.HTML(fmt.Sprintf(`<time-renderer timestamp="%s"></time-renderer>`, t.Format(time.RFC3339Nano)))
		},
		"last_update": func(value any) template.HTML {
			t, ok := value.(time.Time)
			if !ok {
				return template.HTML("")
			}
			return template.HTML(fmt.Sprintf(`<time-renderer timestamp="%s"></time-renderer>`, t.Format(time.RFC3339Nano)))
		},
		"session_name": func(value any) template.HTML {
			name, ok := value.(string)
			if !ok || name == "" {
				return template.HTML(`<span style="color: var(--nve-sys-text-muted-color)">-</span>`)
			}
			return template.HTML(template.HTMLEscapeString(name))
		},
	}

	columns := []htmlutil.Column{
		{
			ID:         "workflow_id",
			Header:     "ID",
			Field:      "workflow_id",
			Sortable:   true,
			Filterable: true,
			FilterType: "text",
			Href: func(row any) string {
				if m, ok := row.(map[string]any); ok {
					if workflowID, ok := m["workflow_id"].(string); ok && workflowID != "" {
						return "/debug/repl/" + workflowID + tenantSuffix
					}
				}
				return ""
			},
		},
		{
			ID:         "session_name",
			Header:     "Session Name",
			Field:      "session_name",
			Sortable:   true,
			Filterable: true,
			FilterType: "text",
		},
		{
			ID:          "status",
			Header:      "Status",
			Field:       "status",
			Sortable:    true,
			Filterable:  true,
			FilterType:  "select",
			EnumOptions: htmlutil.TemporalWorkflowStatusEnumOptions,
		},
		{
			ID:         "author",
			Header:     "Author",
			Field:      "author",
			Sortable:   true,
			Filterable: true,
			FilterType: "text",
		},
		{
			ID:       "start_time",
			Header:   "Created",
			Field:    "start_time",
			Sortable: true,
			Width:    htmlutil.TimestampColumnWidth,
		},
		{
			ID:       "last_update",
			Header:   "Last Activity",
			Field:    "last_update",
			Sortable: true,
			Width:    htmlutil.TimestampColumnWidth,
		},
	}

	return htmlutil.NewTable(htmlutil.TableOptions{
		ID:               "repl-sessions",
		BasePath:         "/debug/repl",
		Columns:          columns,
		PageSizes:        []int{25, 50, 100, 250},
		DefaultSort:      &htmlutil.SortOption{Column: "start_time", Direction: htmlutil.SortDesc},
		FieldFormatters:  fieldFormatters,
		ExtraQueryParams: []string{router.TenantQueryParam},
	}, provider)
}

// replListHandler handles the REPL sessions list page using the table helper
func (rs *REPLServer) replListHandler(w http.ResponseWriter, r *http.Request) {
	// Get user ID from request
	userID := router.UserFromRequest(r)

	// If auth not required and we got the default user, use local-dev instead
	if rs.requireAuth && userID == store.DefaultUser {
		http.Error(w, "Authentication required by config for REPL sessions", http.StatusUnauthorized)
		return
	}

	// Create the table
	table, err := rs.createREPLListTable(r)
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to create table: %v", err), http.StatusInternalServerError)
		return
	}

	// Render the table within the page
	pageRenderer := func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		return htmlutil.RenderTemplateBytesWithFuncs(r.Context(), templateFS, "templates/repl_list.html", htmlutil.MapPage{
			"Table": tableHTML,
			"Title": "REPL Sessions",
		}, REPLTemplateHelpers())
	}

	// Use the table's handler
	handler := table.CreateHandler(pageRenderer)
	handler(w, r)
}
