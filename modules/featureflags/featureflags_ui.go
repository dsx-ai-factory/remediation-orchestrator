// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package featureflags

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store"
)

//go:embed templates/*
var templateFS embed.FS

var ambientStateAPIQueryTimeout = 10 * time.Second

// featureFlagsUI handles the UI for feature flags management
type featureFlagsUI struct {
	store  store.Store
	logger *slog.Logger
	module *Module
}

func (fm *Module) RegisterAuthorizedRoutes(mux *authz.AuthorizedMux) {
	ui := &featureFlagsUI{
		store:  fm.store,
		logger: fm.logger,
		module: fm,
	}
	ui.registerRoutes(mux)
}

// registerRoutes registers all UI routes for the feature flags module
func (ui *featureFlagsUI) registerRoutes(mux *authz.AuthorizedMux) {
	mux.HandleFunc("GET /system/feature-flags", rbac.ScopeFeatureFlagRead, ui.handleFeatureFlagsPage)

	mux.HandleFunc("POST /api/v1/feature-flags", rbac.ScopeFeatureFlagAdmin, ui.handleCreateFeatureFlag)
	mux.HandleFunc("PUT /api/v1/feature-flags/{flag_name}", rbac.ScopeFeatureFlagUpdate, ui.authorizeFeatureFlagUpdate(mux.Authorizer()))
	mux.HandleFunc("DELETE /api/v1/feature-flags/{flag_name}", rbac.ScopeFeatureFlagAdmin, ui.handleDeleteFeatureFlag)

	mux.HandleFunc("GET /api/v1/feature-flags/ambient-state/{workflow_id}", rbac.ScopeFeatureFlagRead, ui.handleGetAmbientState)
}

// handleFeatureFlagsPage renders the feature flags management page
func (ui *featureFlagsUI) handleFeatureFlagsPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// Create feature flags table
	table, err := ui.createFeatureFlagsTable(ctx)
	if err != nil {
		ui.logger.Error("could not create feature flags table", slog.Any("error", err))
		http.Error(w, "Failed to create feature flags table", http.StatusInternalServerError)
		return
	}

	// Get total count of flags for the header
	res, err := ui.store.GetAllFeatureFlagsWithDetails(ctx, &store.FeatureFlagsWithDetailsArgs{})
	if err != nil {
		ui.logger.Error("could not get feature flags", slog.Any("error", err))
		http.Error(w, "Failed to get feature flags", http.StatusInternalServerError)
		return
	}

	// Render the table within the page
	pageRenderer := func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		return htmlutil.RenderTemplateBytes(r.Context(), templateFS, "templates/feature_flags.html", htmlutil.MapPage{
			"Table":       tableHTML,
			"Title":       "Feature Flags",
			"TotalFlags":  res.Total,
			"LastUpdated": time.Now(),
		})
	}

	// Use the table's handler
	handler := table.CreateHandler(pageRenderer)
	handler(w, r)
}

// createFeatureFlagRequest is the request body for creating a new feature flag
type createFeatureFlagRequest struct {
	FlagName string `json:"flag_name"`
	Enabled  bool   `json:"enabled"`
}

// updateFeatureFlagRequest is the request body for updating a feature flag
type updateFeatureFlagRequest struct {
	Enabled           bool   `json:"enabled"`
	TemporalNamespace string `json:"temporal_namespace,omitempty"` // Optional: only used for tests with non-default namespaces. it is used when launching a batch signal for ambient feature flags from outside a workflow.
}

// sendJSONResponse sends a JSON response with the given status code and data.
// data can be a map[string]any, a struct with json tags, or any JSON-serializable value.
func sendJSONResponse(w http.ResponseWriter, statusCode int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	json.NewEncoder(w).Encode(data)
}

// handleCreateFeatureFlag handles POST requests to create a new feature flag
func (ui *featureFlagsUI) handleCreateFeatureFlag(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// Parse the request body
	var req createFeatureFlagRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	ui.logger.Info("create feature flag request received",
		slog.String("flag_name", req.FlagName),
		slog.Bool("enabled", req.Enabled))

	// Validate flag name
	if req.FlagName == "" {
		http.Error(w, "flag_name is required", http.StatusBadRequest)
		return
	}

	// Check if flag already exists (where deleted_at IS NULL)
	exists, err := ui.store.FeatureFlagExists(ctx, req.FlagName)
	if err != nil {
		ui.logger.Error("failed to check if feature flag exists",
			slog.String("flag_name", req.FlagName),
			slog.Any("error", err))
		http.Error(w, "Failed to check if feature flag exists", http.StatusInternalServerError)
		return
	}

	if exists {
		http.Error(w, fmt.Sprintf("Feature flag '%s' already exists", req.FlagName), http.StatusConflict)
		return
	}

	// Get the user who is creating the flag
	createdBy := router.UserFromRequest(r)

	// Create the flag using the existing SetFlagOutsideWorkflow method
	// Pass empty string for namespace to use the default configured namespace
	flag, err := ui.module.SetFlagOutsideWorkflow(ctx, req.FlagName, req.Enabled, createdBy, "", false)
	if err != nil {
		ui.logger.Error("failed to create feature flag",
			slog.String("flag_name", req.FlagName),
			slog.Bool("enabled", req.Enabled),
			slog.String("created_by", createdBy),
			slog.Any("error", err))
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	ui.logger.Info("feature flag created",
		slog.String("flag_name", flag.FlagName),
		slog.Bool("enabled", flag.FlagValue),
		slog.String("created_by", flag.UpdatedBy))

	sendJSONResponse(w, http.StatusCreated, map[string]any{
		"success":    true,
		"id":         flag.ID.String(),
		"flag_name":  flag.FlagName,
		"enabled":    flag.FlagValue,
		"created_by": flag.UpdatedBy,
		"created_at": flag.UpdatedAt.Format(time.RFC3339Nano),
	})
}

func (ui *featureFlagsUI) authorizeFeatureFlagUpdate(authorizer authz.Authorizer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		flags, err := ui.store.GetAllFeatureFlagsWithDetails(r.Context(), &store.FeatureFlagsWithDetailsArgs{
			ExactFlagNameFilter: r.PathValue("flag_name"),
			PageSize:            1,
		})
		if err != nil {
			ui.logger.Error("failed to load feature flag for authorization", slog.Any("error", err))
			http.Error(w, "Failed to load feature flag", http.StatusInternalServerError)
			return
		}
		if len(flags.Flags) == 0 {
			http.Error(w, "Feature flag not found", http.StatusNotFound)
			return
		}
		handler := ui.handleUpdateFeatureFlag
		if flags.Flags[0].IsSystem {
			handler = authz.RequireFunc(authorizer, rbac.ScopeFeatureFlagAdmin, handler)
		}
		handler(w, r)
	}
}

// handleUpdateFeatureFlag handles PUT requests to update a feature flag value
func (ui *featureFlagsUI) handleUpdateFeatureFlag(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	flagName := r.PathValue("flag_name")

	if flagName == "" {
		http.Error(w, "flag_name is required", http.StatusBadRequest)
		return
	}

	// Parse the request body
	var req updateFeatureFlagRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	// Get the user who is making the update
	updatedBy := router.UserFromRequest(r)

	// Update the flag in the store
	flag, err := ui.module.SetFlagOutsideWorkflow(ctx, flagName, req.Enabled, updatedBy, req.TemporalNamespace, false)
	if err != nil {
		ui.logger.Error("failed to update feature flag",
			slog.String("flag_name", flagName),
			slog.Bool("enabled", req.Enabled),
			slog.String("updated_by", updatedBy),
			slog.Any("error", err))
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	ui.logger.Info("feature flag updated",
		slog.String("flag_name", flag.FlagName),
		slog.Bool("enabled", flag.FlagValue),
		slog.String("updated_by", flag.UpdatedBy))

	sendJSONResponse(w, http.StatusOK, map[string]any{
		"success":    true,
		"id":         flag.ID.String(),
		"flag_name":  flag.FlagName,
		"enabled":    flag.FlagValue,
		"updated_by": flag.UpdatedBy,
		"updated_at": flag.UpdatedAt.Format(time.RFC3339Nano),
	})
}

// handleDeleteFeatureFlag handles DELETE requests to delete a feature flag
func (ui *featureFlagsUI) handleDeleteFeatureFlag(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	flagName := r.PathValue("flag_name")

	if flagName == "" {
		http.Error(w, "flag_name is required", http.StatusBadRequest)
		return
	}

	// Get the user who is making the deletion
	deletedBy := router.UserFromRequest(r)

	// Check if the flag exists and is disabled before allowing deletion
	isEnabled, err := ui.store.GetFeatureFlag(ctx, flagName)
	if err != nil {
		ui.logger.Error("failed to get feature flag",
			slog.String("flag_name", flagName),
			slog.Any("error", err))
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	if isEnabled {
		ui.logger.Warn("attempted to delete enabled feature flag",
			slog.String("flag_name", flagName),
			slog.String("deleted_by", deletedBy))
		http.Error(w, "Cannot delete an enabled feature flag. Please disable it first.", http.StatusBadRequest)
		return
	}

	// Delete the flag (soft delete)
	err = ui.store.DeleteFeatureFlag(ctx, flagName, deletedBy)
	if err != nil {
		if errors.Is(err, store.ErrSystemFlagNotDeletable) {
			http.Error(w, "System feature flags cannot be deleted.", http.StatusForbidden)
			return
		}
		ui.logger.Error("failed to delete feature flag",
			slog.String("flag_name", flagName),
			slog.String("deleted_by", deletedBy),
			slog.Any("error", err))
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	ui.logger.Info("feature flag deleted",
		slog.String("flag_name", flagName),
		slog.String("deleted_by", deletedBy))

	sendJSONResponse(w, http.StatusOK, map[string]any{
		"success":    true,
		"flag_name":  flagName,
		"deleted_by": deletedBy,
	})
}

// handleGetAmbientState handles GET requests to get the ambient state of a workflow.
// workflow_id may be path-encoded (e.g. slashes as %2F) since IDs can contain slashes.
func (ui *featureFlagsUI) handleGetAmbientState(w http.ResponseWriter, r *http.Request) {
	rawWorkflowID := r.PathValue("workflow_id")
	if rawWorkflowID == "" {
		ui.logger.Warn("missing workflow_id in request")
		http.Error(w, "workflow_id is required", http.StatusBadRequest)
		return
	}
	// Unescape the workflow ID to handle path-encoded slashes
	workflowID, err := url.PathUnescape(rawWorkflowID)
	if err != nil {
		ui.logger.Warn("invalid workflow_id encoding", slog.String("workflow_id", rawWorkflowID), slog.Any("error", err))
		http.Error(w, "invalid workflow_id", http.StatusBadRequest)
		return
	}

	// Set a timeout for the query in case the workflow is blocked or unresponsive
	ctx, cancel := context.WithTimeout(r.Context(), ambientStateAPIQueryTimeout)
	defer cancel()
	res, err := ui.module.GetAmbientState(ctx, workflowID)
	if err != nil {
		statusCode, errorMessage := ambientStateErrorStatus(err)

		if statusCode == http.StatusBadRequest {
			ui.logger.Warn(errorMessage,
				slog.String("workflow_id", workflowID),
			)
		} else {
			ui.logger.Error(errorMessage,
				slog.String("workflow_id", workflowID),
				slog.Any("error", err),
			)
		}

		http.Error(w, errorMessage, statusCode)
		return
	}

	ui.logger.Info("queried ambient state",
		slog.String("workflow_id", res.WorkflowID),
		slog.String("run_id", res.RunID),
		slog.Int("flags_len", len(res.Flags)),
	)
	sendJSONResponse(w, http.StatusOK, res)
}

// ambientStateErrorStatus returns the HTTP status code and error message for an ambient state API error
func ambientStateErrorStatus(err error) (statusCode int, errorMessage string) {
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return http.StatusRequestTimeout, "ambient state query timed out"
	case errors.Is(err, ErrWorkflowNotFound):
		return http.StatusNotFound, "workflow not found"
	case errors.Is(err, ErrNoAmbientHandlers):
		return http.StatusBadRequest, "workflow does not expose ambient flag query handlers"
	default:
		return http.StatusInternalServerError, "failed to get ambient state"
	}
}

// featureFlagsTableProvider implements htmlutil.DataProvider
type featureFlagsTableProvider struct {
	store store.Store
}

// toggleData holds the data needed to render a toggle switch
type toggleData struct {
	FlagName string
	Enabled  bool
	IsSystem bool
}

// flagNameData holds the data needed to render the flag name cell
type flagNameData struct {
	FlagName    string
	IsSystem    bool
	Description string
}

// GetData fetches feature flags data based on the provided request
func (p *featureFlagsTableProvider) GetData(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
	if err := req.ValidateRegexFilters("flag_name", "updated_by"); err != nil {
		return htmlutil.TableData{}, err
	}

	args := store.FeatureFlagsWithDetailsArgs{
		PageSize:               req.PageSize,
		Page:                   req.Page,
		PartialFlagNameFilter:  req.Filters["flag_name"],
		PartialUpdatedByFilter: req.Filters["updated_by"],
	}
	res, err := p.store.GetAllFeatureFlagsWithDetails(ctx, &args)
	if err != nil {
		return htmlutil.TableData{}, fmt.Errorf("failed to get feature flags: %w", err)
	}

	// Format the data for the table
	tableRows := make([]any, len(res.Flags))
	for i, flag := range res.Flags {
		rowData := map[string]any{
			"flag_name":  flagNameData{FlagName: flag.FlagName, IsSystem: flag.IsSystem, Description: flag.Description},
			"flag_value": toggleData{FlagName: flag.FlagName, Enabled: flag.FlagValue, IsSystem: flag.IsSystem},
			"updated_by": flag.UpdatedBy,
			"updated_at": flag.UpdatedAt,
		}
		tableRows[i] = rowData
	}

	return htmlutil.TableData{
		TotalItems: res.Total,
		Rows:       tableRows,
	}, nil
}

// createFeatureFlagsTable creates an htmlutil.Table for feature flags
func (ui *featureFlagsUI) createFeatureFlagsTable(ctx context.Context) (*htmlutil.Table, error) {
	columns := []htmlutil.Column{
		{
			ID:                "flag_name",
			Header:            "Flag Name",
			Field:             "flag_name",
			Sortable:          false,
			Filterable:        true,
			FilterDescription: htmlutil.RegexFilterDescription,
		},
		{
			ID:       "flag_value",
			Header:   "Enabled",
			Field:    "flag_value",
			Sortable: false,
		},
		{
			ID:                "updated_by",
			Header:            "Last Updated By",
			Field:             "updated_by",
			Sortable:          false,
			Filterable:        true,
			FilterDescription: htmlutil.RegexFilterDescription,
		},
		{
			ID:       "updated_at",
			Header:   "Last Updated At",
			Field:    "updated_at",
			Sortable: false,
			Width:    htmlutil.TimestampColumnWidth,
		},
	}

	provider := &featureFlagsTableProvider{
		store: ui.store,
	}

	// System flags are infrastructure-managed and must be visually distinguishable
	// from tenant-created flags so operators don't mistake them for mutable entries.
	flagNameFormatter := func(value any) template.HTML {
		data, ok := value.(flagNameData)
		if !ok {
			return template.HTML("")
		}
		name := template.HTMLEscapeString(data.FlagName)
		if !data.IsSystem {
			return template.HTML(name)
		}
		desc := template.HTMLEscapeString(data.Description)
		return template.HTML(fmt.Sprintf(
			`<span nve-layout="row gap:xs align:center">%s<nve-tag size="xs" readonly>system</nve-tag><nve-icon-button icon-name="information-circle-stroke" container="inline" interestfor="system-flag-tooltip" data-tooltip-content="%s"></nve-icon-button></span>`,
			name, desc,
		))
	}

	// Custom formatter for the toggle switch using the nve-switch element
	// nve-switch wraps a native checkbox input, similar to how nve-select wraps a native select
	canUpdate := rbac.Allowed(ctx, rbac.ScopeFeatureFlagUpdate)
	canAdmin := rbac.Allowed(ctx, rbac.ScopeFeatureFlagAdmin)
	toggleFormatter := func(value any) template.HTML {
		if data, ok := value.(toggleData); ok && data.IsSystem {
			return formatFeatureFlagToggle(value, canUpdate && canAdmin)
		}
		return formatFeatureFlagToggle(value, canUpdate)
	}

	// Formatter for updated_by with data attribute
	updatedByFormatter := func(value any) template.HTML {
		if s, ok := value.(string); ok {
			return template.HTML(fmt.Sprintf(`<span data-field="updated_by">%s</span>`, template.HTMLEscapeString(s)))
		}
		return template.HTML("")
	}

	// Formatter for updated_at with time-renderer
	updatedAtFormatter := func(value any) template.HTML {
		t, ok := value.(time.Time)
		if !ok || t.IsZero() {
			return template.HTML("")
		}
		return template.HTML(fmt.Sprintf(`<time-renderer timestamp="%s" data-field="updated_at"/>`, t.Format(time.RFC3339Nano)))
	}

	var rowContextMenuActions []htmlutil.RowAction
	if rbac.Allowed(ctx, rbac.ScopeFeatureFlagAdmin) {
		rowContextMenuActions = []htmlutil.RowAction{
			{
				IconName: "delete",
				Label:    "Delete",
				Status:   htmlutil.RowActionStatusDanger,
				HtmlAttrs: func(row any) map[string]string {
					m, ok := row.(map[string]any)
					if !ok {
						return nil
					}
					td, ok := m["flag_value"].(toggleData)
					if !ok {
						return nil
					}
					if td.IsSystem {
						return nil
					}
					return map[string]string{
						"data-delete-flag": "",
						"data-flag-name":   td.FlagName,
						"data-endpoint":    "/api/v1/feature-flags/" + url.PathEscape(td.FlagName),
					}
				},
				DisableReason: func(row any) string {
					m, ok := row.(map[string]any)
					if !ok {
						return ""
					}
					td, ok := m["flag_value"].(toggleData)
					if !ok {
						return ""
					}
					if td.IsSystem {
						return "System flags cannot be deleted."
					}
					return ""
				},
			},
		}
	}

	table, err := htmlutil.NewTable(htmlutil.TableOptions{
		ID:        "feature-flags-table",
		BasePath:  "/system/feature-flags",
		Columns:   columns,
		PageSizes: []int{25, 50, 100},
		FieldFormatters: map[string]htmlutil.FieldFormatter{
			"flag_name":  flagNameFormatter,
			"flag_value": toggleFormatter,
			"updated_by": updatedByFormatter,
			"updated_at": updatedAtFormatter,
		},
		RowContextMenuActions: rowContextMenuActions,
	}, provider)
	if err != nil {
		return nil, fmt.Errorf("failed to create table: %w", err)
	}

	return table, nil
}

func formatFeatureFlagToggle(value any, canUpdate bool) template.HTML {
	data, ok := value.(toggleData)
	if !ok {
		return template.HTML("")
	}

	if !canUpdate {
		if data.Enabled {
			return template.HTML(`<nve-badge status="success">Enabled</nve-badge>`)
		}
		return template.HTML(`<nve-badge>Disabled</nve-badge>`)
	}

	checkedAttr := ""
	if data.Enabled {
		checkedAttr = " checked"
	}

	return template.HTML(fmt.Sprintf(`<nve-switch data-feature-flag data-flag-name="%s" data-endpoint="/api/v1/feature-flags/%s"><input type="checkbox"%s></nve-switch>`,
		template.HTMLEscapeString(data.FlagName), template.HTMLEscapeString(url.PathEscape(data.FlagName)), checkedAttr))
}
