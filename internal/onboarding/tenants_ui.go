// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package onboarding

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantstore"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	"github.com/google/uuid"
)

type tenantsPageData struct {
	Title string
	Table template.HTML
}

func (d tenantsPageData) PageTitle() string { return d.Title }

type tenantDetailPageData struct {
	Title              string
	Tenant             *tenantstore.Tenant
	ActiveConfig       *tenantstore.TenantConfig
	CanDeactivate      bool
	StatusHistoryTable template.HTML
	ConfigHistoryTable template.HTML
	// SmokeTestResults is the read-only result set for the tenant's active
	// configuration: one entry per eligible smoke test, with synthetic
	// never_run rows for tests that haven't been dispatched yet. Empty when
	// the tenant has no active config (e.g. still in 'configuring') or no
	// modules with registered smoke tests.
	SmokeTestResults []smokeTestResultDTO
	// ConfigProblems lists problems found in the active config. Each entry
	// carries its own consequence so it reads on its own in the alert list,
	// which keeps the alert generic: module config problems can feed the same
	// list without the template knowing what they are about. Only [rbac] role
	// names feed it today.
	ConfigProblems []string
	// SmokeTestResultsErr signals that the smoke-test assembly failed
	// (transient DB issue, corrupted details_json, etc.). The template
	// renders a distinct error message in the Smoke Tests card instead
	// of conflating the failure with the empty-state copy. The handler
	// degrades rather than 500-ing the whole page because the
	// surrounding data (tenant identity, status history, config) is
	// still useful for diagnosis.
	SmokeTestResultsErr bool
}

func (d tenantDetailPageData) PageTitle() string { return d.Title }

func (s *Server) createTenantsTable() (*htmlutil.Table, error) {
	statusEnumOptions := map[string]string{
		string(tenantstore.TenantStatusConfiguring):    "Configuring",
		string(tenantstore.TenantStatusCreating):       "Creating",
		string(tenantstore.TenantStatusRegistered):     "Registered",
		string(tenantstore.TenantStatusActive):         "Active",
		string(tenantstore.TenantStatusActivated):      "Activated",
		string(tenantstore.TenantStatusPending):        "Pending",
		string(tenantstore.TenantStatusValidating):     "Validating",
		string(tenantstore.TenantStatusFailed):         "Failed",
		string(tenantstore.TenantStatusSuspended):      "Suspended",
		string(tenantstore.TenantStatusInProgress):     "In Progress",
		string(tenantstore.TenantStatusErrorCreate):    "Error (Create)",
		string(tenantstore.TenantStatusErrorFatal):     "Error (Fatal)",
		string(tenantstore.TenantStatusConnInProgress): "Conn In Progress",
		string(tenantstore.TenantStatusConnConfigured): "Conn Configured",
		string(tenantstore.TenantStatusConnError):      "Conn Error",
		string(tenantstore.TenantStatusActivateReady):  "Activate Ready",
		string(tenantstore.TenantStatusUserCancelled):  "User Cancelled",
	}

	fieldFormatters := map[string]htmlutil.FieldFormatter{
		"_switch": func(value any) template.HTML {
			m, ok := value.(map[string]string)
			if !ok {
				return ""
			}
			return template.HTML(fmt.Sprintf(
				`<a href="/tenants?tenant=%s" nve-text="link" onclick="sessionStorage.setItem('selectedTenantUUID','%s');sessionStorage.setItem('selectedTenantID','%s')">Switch</a>`,
				template.HTMLEscapeString(m["id"]),
				template.HTMLEscapeString(m["uuid"]),
				template.HTMLEscapeString(m["id"]),
			))
		},
		"status": func(value any) template.HTML {
			s, ok := value.(string)
			if !ok {
				return ""
			}
			var color string
			switch tenantstore.TenantStatus(s) {
			case tenantstore.TenantStatusActive, tenantstore.TenantStatusActivated:
				color = "success"
			case tenantstore.TenantStatusFailed, tenantstore.TenantStatusErrorCreate, tenantstore.TenantStatusErrorFatal, tenantstore.TenantStatusConnError:
				color = "error"
			case tenantstore.TenantStatusValidating, tenantstore.TenantStatusInProgress, tenantstore.TenantStatusConnInProgress, tenantstore.TenantStatusCreating, tenantstore.TenantStatusConfiguring:
				color = "warning"
			default:
				color = "info"
			}
			return template.HTML(fmt.Sprintf(`<nve-badge status="%s">%s</nve-badge>`, color, template.HTMLEscapeString(s)))
		},
		"created_at": func(value any) template.HTML {
			t, ok := value.(time.Time)
			if !ok {
				return "<nve-badge status='warning'>invalid timestamp</nve-badge>"
			}
			return htmlutil.RenderTime(t)
		},
		"updated_at": func(value any) template.HTML {
			t, ok := value.(time.Time)
			if !ok {
				return "<nve-badge status='warning'>invalid timestamp</nve-badge>"
			}
			return htmlutil.RenderTime(t)
		},
	}

	dataProvider := htmlutil.FuncDataProvider(func(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
		return s.getTenantsTableData(ctx, req)
	})

	return htmlutil.NewTable(htmlutil.TableOptions{
		ID:       "tenants-table",
		BasePath: "/tenants",
		Columns: []htmlutil.Column{
			{
				ID: "switch", Header: "", Field: "_switch", Width: "80px",
			},
			{
				ID: "id", Header: "ID", Field: "id", Sortable: true, Filterable: true,
				Width: "200px",
				Href: func(row any) string {
					if m, ok := row.(map[string]any); ok {
						if canViewConfig, _ := m["_can_view_config"].(bool); !canViewConfig {
							return ""
						}
						if u, ok := m["uuid"].(string); ok {
							if status, ok := m["status"].(string); ok && tenantstore.TenantStatus(status) == tenantstore.TenantStatusConfiguring {
								return "/onboarding?" + onboardingResumeQueryParam + "=" + u
							}
							return "/tenants/" + u
						}
					}
					return ""
				},
			},
			{
				ID: "display_name", Header: "Display Name", Field: "display_name", Sortable: true, Filterable: true,
			},
			{
				ID: "cluster_type", Header: "Cluster Type", Field: "cluster_type", Sortable: true, Filterable: true,
				Width: "150px",
			},
			{
				ID: "status", Header: "Status", Field: "status", Sortable: true,
				Width: "160px", FilterType: "select", Filterable: true, EnumOptions: statusEnumOptions,
			},
			{
				ID: "created_by", Header: "Created By", Field: "created_by", Sortable: true, Filterable: true,
				Width: "220px",
			},
			{
				ID: "created_at", Header: "Created At", Field: "created_at", Sortable: true,
				Width: htmlutil.TimestampColumnWidth,
			},
			{
				ID: "updated_at", Header: "Updated At", Field: "updated_at", Sortable: true,
				Width: htmlutil.TimestampColumnWidth,
			},
		},
		DefaultSort: &htmlutil.SortOption{
			Column:    "created_at",
			Direction: htmlutil.SortDesc,
		},
		FieldFormatters: fieldFormatters,
	}, dataProvider)
}

func (s *Server) getTenantsTableData(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
	tenants, err := s.store.List(ctx, nil)
	if err != nil {
		return htmlutil.TableData{}, fmt.Errorf("listing tenants: %w", err)
	}

	var filtered []*tenantstore.Tenant
	for _, t := range tenants {
		match := true
		for key, val := range req.Filters {
			if val == "" {
				continue
			}
			switch key {
			case "id":
				if t.ID == nil || !strings.Contains(strings.ToLower(*t.ID), strings.ToLower(val)) {
					match = false
				}
			case "display_name":
				if t.DisplayName == nil || !strings.Contains(strings.ToLower(*t.DisplayName), strings.ToLower(val)) {
					match = false
				}
			case "cluster_type":
				if t.ClusterType == nil || !strings.Contains(strings.ToLower(*t.ClusterType), strings.ToLower(val)) {
					match = false
				}
			case "status":
				if string(t.Status) != val {
					match = false
				}
			case "created_by":
				if t.CreatedBy == nil || !strings.Contains(strings.ToLower(*t.CreatedBy), strings.ToLower(val)) {
					match = false
				}
			}
		}
		if match {
			filtered = append(filtered, t)
		}
	}

	if req.SortColumn != "" {
		sort.Slice(filtered, func(i, j int) bool {
			var less bool
			switch req.SortColumn {
			case "id":
				less = derefStr(filtered[i].ID) < derefStr(filtered[j].ID)
			case "display_name":
				less = derefStr(filtered[i].DisplayName) < derefStr(filtered[j].DisplayName)
			case "cluster_type":
				less = derefStr(filtered[i].ClusterType) < derefStr(filtered[j].ClusterType)
			case "status":
				less = string(filtered[i].Status) < string(filtered[j].Status)
			case "created_by":
				less = derefStr(filtered[i].CreatedBy) < derefStr(filtered[j].CreatedBy)
			case "created_at":
				less = filtered[i].CreatedAt.Before(filtered[j].CreatedAt)
			case "updated_at":
				less = filtered[i].UpdatedAt.Before(filtered[j].UpdatedAt)
			default:
				less = filtered[i].CreatedAt.Before(filtered[j].CreatedAt)
			}
			if req.SortDir == htmlutil.SortDesc {
				return !less
			}
			return less
		})
	}

	total := len(filtered)

	start := (req.Page - 1) * req.PageSize
	if start > total {
		start = total
	}
	end := start + req.PageSize
	if end > total {
		end = total
	}
	page := filtered[start:end]

	var rows []any
	for _, t := range page {
		targetCtx, err := s.targetTenantAuthorizationContextForTenant(ctx, t)
		if err != nil {
			return htmlutil.TableData{}, fmt.Errorf("resolving access to tenant %s: %w", t.UUID, err)
		}

		canSwitch := s.authorizer.Authorize(targetCtx, rbac.ScopeTenantList) == nil
		canViewConfig := s.authorizer.Authorize(targetCtx, rbac.ScopeTenantRead) == nil

		var switchLinkData any
		if canSwitch {
			switchLinkData = map[string]string{"id": derefStr(t.ID), "uuid": t.UUID.String()}
		}
		rows = append(rows, map[string]any{
			"uuid":             t.UUID.String(),
			"id":               derefStr(t.ID),
			"_switch":          switchLinkData,
			"_can_view_config": canViewConfig,
			"display_name":     derefStr(t.DisplayName),
			"cluster_type":     derefStr(t.ClusterType),
			"status":           string(t.Status),
			"created_by":       derefStr(t.CreatedBy),
			"created_at":       t.CreatedAt,
			"updated_at":       t.UpdatedAt,
		})
	}

	return htmlutil.TableData{
		Rows:       rows,
		TotalItems: total,
	}, nil
}

func (s *Server) handleTenantsPage(w http.ResponseWriter, r *http.Request) {
	table, err := s.createTenantsTable()
	if err != nil {
		s.logger.Error("failed to create tenants table", "error", err)
		http.Error(w, "Failed to create tenants table", http.StatusInternalServerError)
		return
	}

	pageRenderer := func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		return htmlutil.RenderTemplateBytes(r.Context(), templateFS, "templates/tenants.html", tenantsPageData{
			Title: "Tenants",
			Table: tableHTML,
		})
	}

	handler := table.CreateHandler(pageRenderer)
	handler(w, r)
}

func (s *Server) handleTenantDetailPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	uuidStr := r.PathValue("uuid")
	tenantUUID, err := uuid.Parse(uuidStr)
	if err != nil {
		http.Error(w, "Invalid tenant UUID", http.StatusBadRequest)
		return
	}

	tenant, err := s.store.GetByUUID(ctx, tenantUUID)
	if errors.Is(err, tenantstore.ErrTenantNotFound) {
		http.Error(w, "Tenant not found", http.StatusNotFound)
		return
	}
	if err != nil {
		s.logger.Error("failed to get tenant", "error", err, "uuid", uuidStr)
		http.Error(w, "Failed to load tenant", http.StatusInternalServerError)
		return
	}

	activeConfig, _ := s.store.GetActiveConfig(ctx, tenantUUID)

	// Smoke-test results are a secondary surface; if the assembly fails
	// (transient DB error, corrupt details_json, etc.) we'd rather show
	// the rest of the page than 500 the whole detail view. The template
	// branches on SmokeTestResultsErr to render a distinct error marker
	// in the Smoke Tests card.
	smokeResults, smokeErr := s.loadSmokeTestResultsForDetail(ctx, tenantUUID, activeConfig)
	if smokeErr != nil {
		s.logger.Error("failed to load smoke test results for detail page", "error", smokeErr, "uuid", uuidStr)
	}

	statusTable, err := s.createStatusHistoryTable(tenantUUID)
	if err != nil {
		s.logger.Error("failed to create status history table", "error", err, "uuid", uuidStr)
		http.Error(w, "Failed to load status history", http.StatusInternalServerError)
		return
	}

	statusTableHTML, err := statusTable.RenderWithRequest(r)
	if err != nil {
		s.logger.Error("failed to render status history table", "error", err, "uuid", uuidStr)
		http.Error(w, "Failed to render status history", http.StatusInternalServerError)
		return
	}

	configTable, err := s.createConfigHistoryTable(tenantUUID)
	if err != nil {
		s.logger.Error("failed to create config history table", "error", err, "uuid", uuidStr)
		http.Error(w, "Failed to load configuration history", http.StatusInternalServerError)
		return
	}

	configTableHTML, err := configTable.RenderWithRequest(r)
	if err != nil {
		s.logger.Error("failed to render config history table", "error", err, "uuid", uuidStr)
		http.Error(w, "Failed to render configuration history", http.StatusInternalServerError)
		return
	}

	title := "Tenant Detail"
	if tenant.ID != nil {
		title = *tenant.ID
	}

	// tenant_detail.html defines the {{template "smoke_test_status"}}
	// sub-template inline (at the bottom of the file) and invokes it
	// inside the Smoke Tests card, so a single ParseFS call wires up
	// the whole template set.
	htmlutil.RenderTemplate(ctx, templateFS, "templates/tenant_detail.html", w, tenantDetailPageData{
		Title:               title,
		Tenant:              tenant,
		ActiveConfig:        activeConfig,
		CanDeactivate:       s.canDeactivateTenant(ctx, activeConfig),
		StatusHistoryTable:  statusTableHTML,
		ConfigHistoryTable:  configTableHTML,
		SmokeTestResults:    smokeResults,
		SmokeTestResultsErr: smokeErr != nil,
		ConfigProblems:      rbacProblemsForConfig(activeConfig),
	})
}

// rbacProblemsForConfig reports [rbac] role names in a config that do not
// resolve. Defined outside handleTenantDetailPage, which shadows the tenant
// package with a local variable.
//
// A config that does not decode has no role names to check, so it yields
// nothing here rather than a warning the page cannot substantiate. That is
// not a config failing quietly: every request routed to such a tenant is
// already refused with the parse error, and this page still renders the raw
// TOML. The decode error is logged so the empty warning list is never the
// only trace.
func rbacProblemsForConfig(activeConfig *tenantstore.TenantConfig) []string {
	if activeConfig == nil || strings.TrimSpace(activeConfig.ConfigTOML) == "" {
		return nil
	}
	var parsed tenant.ParsedConfig
	if _, err := toml.Decode(activeConfig.ConfigTOML, &parsed); err != nil {
		slog.Warn("tenant config does not parse, so its role names were not checked",
			"tenantUUID", activeConfig.TenantUUID,
			"configVersion", activeConfig.Version,
			"error", err)
		return nil
	}
	return rbac.ProblemStrings(tenant.RoleNameProblemsFromParsedConfig(&parsed))
}

func (s *Server) canDeactivateTenant(ctx context.Context, _ *tenantstore.TenantConfig) bool {
	return s.authorizer.Authorize(ctx, rbac.ScopeSiteAdmin) == nil
}

// loadSmokeTestResultsForDetail builds the read-only smoke-test result set
// for the detail page. Returns nil (no results row) when the tenant
// has no active config OR the server was constructed without a smoke-test
// store (legacy single-shot tenants and tests that don't wire one), OR
// when no eligible smoke tests are registered for any module in the
// active config's TOML. Otherwise delegates to assembleSmokeTestResults
// — the same builder the GET /smoketest list endpoint uses, so the wire
// shape can't drift between the two surfaces.
func (s *Server) loadSmokeTestResultsForDetail(ctx context.Context, tenantUUID uuid.UUID, activeConfig *tenantstore.TenantConfig) ([]smokeTestResultDTO, error) {
	if activeConfig == nil || s.smokeStore == nil {
		return nil, nil
	}
	results, err := s.assembleSmokeTestResults(ctx, tenantUUID, activeConfig.ID, activeConfig.ConfigTOML)
	if err != nil {
		return nil, err
	}
	if len(results) == 0 {
		return nil, nil
	}
	return results, nil
}

func (s *Server) createStatusHistoryTable(tenantUUID uuid.UUID) (*htmlutil.Table, error) {
	fieldFormatters := map[string]htmlutil.FieldFormatter{
		"status": func(value any) template.HTML {
			str, ok := value.(string)
			if !ok {
				return ""
			}
			var color string
			switch tenantstore.TenantStatus(str) {
			case tenantstore.TenantStatusActive, tenantstore.TenantStatusActivated:
				color = "success"
			case tenantstore.TenantStatusFailed, tenantstore.TenantStatusErrorCreate, tenantstore.TenantStatusErrorFatal, tenantstore.TenantStatusConnError:
				color = "error"
			case tenantstore.TenantStatusValidating, tenantstore.TenantStatusInProgress, tenantstore.TenantStatusConnInProgress, tenantstore.TenantStatusCreating, tenantstore.TenantStatusConfiguring:
				color = "warning"
			default:
				color = "neutral"
			}
			display := cases.Title(language.English).String(strings.ReplaceAll(str, "_", " "))
			return template.HTML(fmt.Sprintf(`<nve-badge status="%s">%s</nve-badge>`, color, template.HTMLEscapeString(display)))
		},
		"created_at": func(value any) template.HTML {
			t, ok := value.(time.Time)
			if !ok {
				return ""
			}
			return htmlutil.RenderTime(t)
		},
	}

	dataProvider := htmlutil.FuncDataProvider(func(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
		history, err := s.store.ListStatusHistory(ctx, tenantUUID)
		if err != nil {
			return htmlutil.TableData{}, fmt.Errorf("listing status history: %w", err)
		}
		var rows []any
		for i, h := range history {
			rows = append(rows, map[string]any{
				"status":     string(h.Status),
				"created_at": h.CreatedAt,
				"created_by": derefStr(h.CreatedBy),
				"_current":   i == 0,
			})
		}
		return htmlutil.TableData{
			Rows:       rows,
			TotalItems: len(rows),
		}, nil
	})

	return htmlutil.NewTable(htmlutil.TableOptions{
		ID:       "status-history-table",
		Title:    "Status History",
		BasePath: "/tenants/" + tenantUUID.String() + "/status-history",
		Columns: []htmlutil.Column{
			{ID: "status", Header: "Status", Field: "status", Width: "160px"},
			{ID: "created_at", Header: "Created At", Field: "created_at", Sortable: true, Width: htmlutil.TimestampColumnWidth},
			{ID: "created_by", Header: "Created By", Field: "created_by"},
		},
		HidePagination:  true,
		FieldFormatters: fieldFormatters,
		RowClassFormatter: func(row any, _ []any) string {
			if m, ok := row.(map[string]any); ok {
				if current, ok := m["_current"].(bool); ok && current {
					return "current-row"
				}
			}
			return ""
		},
	}, dataProvider)
}

func (s *Server) handleTenantStatusHistoryTable(w http.ResponseWriter, r *http.Request) {
	uuidStr := r.PathValue("uuid")
	tenantUUID, err := uuid.Parse(uuidStr)
	if err != nil {
		http.Error(w, "Invalid tenant UUID", http.StatusBadRequest)
		return
	}

	table, err := s.createStatusHistoryTable(tenantUUID)
	if err != nil {
		http.Error(w, "Failed to create status history table", http.StatusInternalServerError)
		return
	}

	table.ServeHTTP(w, r)
}

func (s *Server) createConfigHistoryTable(tenantUUID uuid.UUID) (*htmlutil.Table, error) {
	fieldFormatters := map[string]htmlutil.FieldFormatter{
		"version": func(value any) template.HTML {
			v, ok := value.(int)
			if !ok {
				return ""
			}
			return template.HTML(fmt.Sprintf(`<nve-badge color="gray-denim">v%d</nve-badge>`, v))
		},
		"created_at": func(value any) template.HTML {
			t, ok := value.(time.Time)
			if !ok {
				return ""
			}
			return htmlutil.RenderTime(t)
		},
		"validation_status": func(value any) template.HTML {
			str, ok := value.(string)
			if !ok {
				return ""
			}
			var status string
			switch tenantstore.ConfigValidationStatus(str) {
			case tenantstore.ConfigValidationPassed, tenantstore.ConfigValidationActive:
				status = "success"
			case tenantstore.ConfigValidationFailed:
				status = "error"
			default:
				status = "neutral"
			}
			display := cases.Title(language.English).String(strings.ReplaceAll(str, "_", " "))
			return template.HTML(fmt.Sprintf(`<nve-badge status="%s">%s</nve-badge>`, status, template.HTMLEscapeString(display)))
		},
	}

	dataProvider := htmlutil.FuncDataProvider(func(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
		configs, err := s.store.ListConfigs(ctx, tenantUUID)
		if err != nil {
			return htmlutil.TableData{}, fmt.Errorf("listing configs: %w", err)
		}
		var rows []any
		for _, c := range configs {
			rows = append(rows, map[string]any{
				"version":           c.Version,
				"created_at":        c.CreatedAt,
				"created_by":        derefStr(c.CreatedBy),
				"validation_status": string(c.ValidationStatus),
				"change_reason":     derefStr(c.ChangeReason),
				"_current":          c.ValidationStatus == tenantstore.ConfigValidationActive,
			})
		}
		return htmlutil.TableData{
			Rows:       rows,
			TotalItems: len(rows),
		}, nil
	})

	return htmlutil.NewTable(htmlutil.TableOptions{
		ID:       "config-history-table",
		Title:    "Configuration History",
		BasePath: "/tenants/" + tenantUUID.String() + "/configs",
		Columns: []htmlutil.Column{
			{ID: "version", Header: "Version", Field: "version", Width: "100px"},
			{ID: "created_at", Header: "Created At", Field: "created_at", Sortable: true, Width: htmlutil.TimestampColumnWidth},
			{ID: "created_by", Header: "Created By", Field: "created_by"},
			{ID: "validation_status", Header: "Status", Field: "validation_status", Width: "120px"},
			{ID: "change_reason", Header: "Change Reason", Field: "change_reason"},
		},
		HidePagination:  true,
		FieldFormatters: fieldFormatters,
		RowClassFormatter: func(row any, _ []any) string {
			if m, ok := row.(map[string]any); ok {
				if current, ok := m["_current"].(bool); ok && current {
					return "current-row"
				}
			}
			return ""
		},
	}, dataProvider)
}

func (s *Server) handleTenantConfigsTable(w http.ResponseWriter, r *http.Request) {
	uuidStr := r.PathValue("uuid")
	tenantUUID, err := uuid.Parse(uuidStr)
	if err != nil {
		http.Error(w, "Invalid tenant UUID", http.StatusBadRequest)
		return
	}

	table, err := s.createConfigHistoryTable(tenantUUID)
	if err != nil {
		http.Error(w, "Failed to create config history table", http.StatusInternalServerError)
		return
	}

	table.ServeHTTP(w, r)
}

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
