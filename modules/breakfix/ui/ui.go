// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package breakfixui

import (
	"embed"
	"html/template"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	historysdk "github.com/dsx-ai-factory/remediation-orchestrator/sdk/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

//go:embed templates/*
var templateFS embed.FS

const (
	HistoryPath   = "/breakfix/history"
	AnalyticsPath = "/breakfix/analytics"
)

// Server renders history pages independently of the Break-Fix workflow runtime.
type Server struct {
	pool               *pgxpool.Pool
	store              *historysdk.Store
	uiBasePath         string
	ticketPrefixURLMap map[string]TicketSettings
	logger             *slog.Logger
}

// New uses the caller's storage and ticket configuration without registering a module.
func New(pool *pgxpool.Pool, temporalUIBasePath string, tickets map[string]TicketSettings, logger *slog.Logger) *Server {
	return &Server{pool: pool, store: historysdk.NewStore(pool), uiBasePath: temporalUIBasePath, ticketPrefixURLMap: tickets, logger: logger}
}

// RegisterAuthorizedRoutes applies the same node-view scope to both pages.
func (mod *Server) RegisterAuthorizedRoutes(mux *authz.AuthorizedMux) {
	mux.HandleFunc("GET "+HistoryPath, rbac.ScopeNodeView, mod.History)
	mux.HandleFunc("GET "+AnalyticsPath, rbac.ScopeNodeView, mod.Analytics)
}

// Navigation retains item IDs so saved navigation preferences continue to apply.
func Navigation() []tenant.NavItem {
	return []tenant.NavItem{{
		ID: tenant.NavGroupBreakFix, Label: tenant.NavGroupBreakFixLabel, Order: tenant.NavGroupBreakFixOrder,
		Children: []tenant.NavItem{
			{ID: "history-events", Label: "History Events", Path: HistoryPath, Order: 30},
			{ID: "history-analytics", Label: "History Analytics", Path: AnalyticsPath, Order: 40},
		},
	}}
}

// History renders the HTML list page.
func (mod *Server) History(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// Create node history table
	nodeHistoryTable, err := mod.createNodeHistoryTable(ctx)
	if err != nil {
		mod.logger.ErrorContext(ctx, "could not create node history table", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to create node history table")
		return
	}

	// Get total count of events for the header stats
	totalEvents, err := mod.store.TotalCount(ctx)
	if err != nil {
		mod.logger.ErrorContext(ctx, "could not get total node history events count", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to get total node history events count")
		return
	}

	// Render the table within the overview page
	pageRenderer := func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		return htmlutil.RenderTemplateBytes(r.Context(), templateFS, "templates/node_history_list.html", htmlutil.MapPage{
			"Table":              tableHTML,
			"Title":              "Node History Events",
			"TotalEvents":        totalEvents,
			"LastUpdated":        time.Now(),
			"TemporalUIBasePath": mod.uiBasePath,
		})
	}

	// Use the table's handler
	handler := nodeHistoryTable.CreateHandler(pageRenderer)
	handler(w, r)
}

// Analytics renders the analytics dashboard page.
func (mod *Server) Analytics(w http.ResponseWriter, r *http.Request) {
	templateData := htmlutil.MapPage{
		"Title":              "Break/Fix Analytics",
		"PageDescription":    "Break/Fix node and event trends over time",
		"APIBasePath":        "", // Empty for relative paths
		"TemporalUIBasePath": mod.uiBasePath,
		"EventTypes":         GetEventTypeInfoList(),
	}

	// Render the analytics page
	output, err := htmlutil.RenderTemplateBytes(r.Context(), templateFS, "templates/node_history_analytics.html", templateData)
	if err != nil {
		mod.logger.Error("failed to render analytics template", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to render page")
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(output)
}
