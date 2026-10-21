// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package providerrecidivism

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm/slurmutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

//go:embed templates/*
var uiTemplateFS embed.FS

func (m *Module) RegisterAuthorizedRoutes(mux *authz.AuthorizedMux) {
	mux.HandleFunc("GET /provider_recidivism", rbac.ScopeNodeView, m.uiProviderRecidivism)
}

// uiProviderRecidivism renders an aggregated view of ASSIGNED_TO_PROVIDER events grouped by hostname
func (m *Module) uiProviderRecidivism(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// Optional days query param; default 2
	days := 10

	// Totals to display in the header; populated by the table data provider
	totals := &providerTotals{}

	table, err := m.createProviderRecidivismTable(ctx, days, totals)
	if err != nil {
		http.Error(w, "Failed to create provider recidivism table: "+err.Error(), http.StatusInternalServerError)
		return
	}

	pageRenderer := func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		return htmlutil.RenderTemplateBytes(r.Context(), uiTemplateFS, "templates/provider_recidivism.html", htmlutil.MapPage{
			"Table":       tableHTML,
			"Title":       "Provider Recidivism",
			"LastUpdated": time.Now(),
			"Days":        days,
			"BaseURL":     "local-db",
			"UniqueNodes": totals.UniqueNodes,
			"TotalEvents": totals.TotalEvents,
		})
	}

	handler := table.CreateHandler(pageRenderer)
	handler(w, r)
}

// minimal shape for local query result
type historyRow struct {
	Hostname   string
	Tags       map[string]string
	OccurredAt time.Time
}

type providerTotals struct {
	UniqueNodes int
	TotalEvents int
}

func (m *Module) fetchLocalHistory(ctx context.Context, from time.Time, limit int) ([]historyRow, error) {
	if m.pool == nil {
		return nil, fmt.Errorf("database pool is not configured")
	}
	// Events carry no tenant of their own; the run does. Scoping through the
	// run keeps a tenant's page to its own history, as the script indexer
	// pages do.
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	const baseQuery = `
		WITH provider_history AS (
			SELECT
				COALESCE(e.event_timestamp, e.created_at) AS occurred_at,
				e.event_data->'details'->'args'->>0      AS hostname,
				e.event_data->'details'->'args'->2       AS tags
			FROM script_workflow_events e
			INNER JOIN script_workflow_runs r ON r.id = e.workflow_run_id
			WHERE r.tenant_uuid = @tenant_uuid
				AND e.event_type = 'FunctionCall'
				AND e.function_name = 'add_history_record'
				AND e.event_data @> '{"details":{"args":["ASSIGNED_TO_PROVIDER"]}}'::jsonb
				AND jsonb_typeof(e.event_data->'details'->'args'->2) = 'object'
			UNION ALL
			SELECT
				COALESCE(e.event_timestamp, e.created_at) AS occurred_at,
				e.event_data->'details'->'args'->>1       AS hostname,
				e.event_data->'details'->'args'->3        AS tags
			FROM script_workflow_events e
			INNER JOIN script_workflow_runs r ON r.id = e.workflow_run_id
			WHERE r.tenant_uuid = @tenant_uuid
				AND e.event_type = 'FunctionCall'
				AND e.function_name = 'history.record_v2'
				AND e.event_data @> '{"details":{"args":["ASSIGNED_TO_PROVIDER"]}}'::jsonb
				AND jsonb_typeof(e.event_data->'details'->'args'->3) = 'object'
		)
		SELECT hostname, tags, occurred_at
		FROM provider_history
		WHERE occurred_at >= @from
		ORDER BY occurred_at DESC
		LIMIT @limit
	`
	rows, err := m.pool.Query(ctx, baseQuery, pgx.NamedArgs{
		"tenant_uuid": tenantUUID,
		"from":        from.UTC(),
		"limit":       limit,
	})
	if err != nil {
		return nil, fmt.Errorf("query failed: %w", err)
	}
	defer rows.Close()

	var result []historyRow
	for rows.Next() {
		var h historyRow
		var raw json.RawMessage
		if err := rows.Scan(&h.Hostname, &raw, &h.OccurredAt); err != nil {
			return nil, fmt.Errorf("scan failed: %w", err)
		}
		if len(raw) > 0 && string(raw) != "null" {
			var tags map[string]string
			if err := json.Unmarshal(raw, &tags); err == nil {
				h.Tags = tags
			}
		}
		result = append(result, h)
	}
	if rows.Err() != nil {
		return nil, fmt.Errorf("row iteration failed: %w", rows.Err())
	}
	return result, nil
}

// computeAggregates converts history rows into per-host aggregates used by the table and totals.
func computeAggregates(records []historyRow) (map[string]struct {
	count        int
	failures     []string
	lastOccurred time.Time
}, providerTotals,
) {
	aggByHost := map[string]struct {
		count        int
		failures     []string
		lastOccurred time.Time
	}{}
	for _, rec := range records {
		host := rec.Hostname
		if host == "" {
			continue
		}
		a := aggByHost[host]
		a.count++
		if rec.Tags != nil {
			if f := rec.Tags["failure"]; f != "" {
				a.failures = append(a.failures, f)
			} else if f2 := rec.Tags["FAILURE"]; f2 != "" {
				a.failures = append(a.failures, f2)
			}
		}
		if !rec.OccurredAt.IsZero() && rec.OccurredAt.After(a.lastOccurred) {
			a.lastOccurred = rec.OccurredAt
		}
		aggByHost[host] = a
	}

	totals := providerTotals{UniqueNodes: len(aggByHost)}
	for _, a := range aggByHost {
		totals.TotalEvents += a.count
	}
	return aggByHost, totals
}

func (m *Module) createProviderRecidivismTable(ctx context.Context, days int, totals *providerTotals) (*htmlutil.Table, error) {
	provider := htmlutil.FuncDataProvider(func(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
		from := time.Now().Add(-time.Duration(days) * 24 * time.Hour)

		// Direct DB query
		records, err := m.fetchLocalHistory(ctx, from, 5000)
		if err != nil {
			return htmlutil.TableData{}, err
		}

		aggByHost, aggTotals := computeAggregates(records)

		// Set totals for header
		if totals != nil {
			*totals = aggTotals
		}

		hostnameFilter, err := slurmutil.NewNodeListFilter(req.Filters["hostname"])
		if err != nil {
			return htmlutil.TableData{}, err
		}

		// Build rows
		rows := make([]any, 0, len(aggByHost))
		for host, a := range aggByHost {
			if !hostnameFilter.Matches(host) {
				continue
			}
			failTotal := len(a.failures)
			distinct := 0
			if failTotal > 0 {
				seen := map[string]struct{}{}
				for _, f := range a.failures {
					seen[f] = struct{}{}
				}
				distinct = len(seen)
			}
			group := "unknown"
			if failTotal > 0 {
				if distinct <= 1 {
					group = "same"
				} else {
					group = "different"
				}
			}
			if g := req.Filters["failure_group"]; g != "" && group != g {
				continue
			}
			rows = append(rows, map[string]any{
				"hostname":              host,
				"assign_count":          a.count,
				"last_sent_to_provider": a.lastOccurred,
				"failure_csv":           strings.Join(a.failures, ","),
				"failure_total":         failTotal,
				"failure_distinct":      distinct,
				"failure_group":         group,
			})
		}

		// Sorting
		sort.Slice(rows, func(i, j int) bool {
			li := rows[i].(map[string]any)
			lj := rows[j].(map[string]any)
			hostI, _ := li["hostname"].(string)
			hostJ, _ := lj["hostname"].(string)
			assignI, _ := li["assign_count"].(int)
			assignJ, _ := lj["assign_count"].(int)
			failTotI, _ := li["failure_total"].(int)
			failTotJ, _ := lj["failure_total"].(int)
			failDistinctI, _ := li["failure_distinct"].(int)
			failDistinctJ, _ := lj["failure_distinct"].(int)
			groupI, _ := li["failure_group"].(string)
			groupJ, _ := lj["failure_group"].(string)
			lastI, _ := li["last_sent_to_provider"].(time.Time)
			lastJ, _ := lj["last_sent_to_provider"].(time.Time)
			weight := func(g string) int {
				switch g {
				case "same":
					return 0
				case "different":
					return 1
				default:
					return 2
				}
			}
			switch req.SortColumn {
			case "failure_group":
				wi, wj := weight(groupI), weight(groupJ)
				if req.SortDir == htmlutil.SortAsc {
					if wi == wj {
						// tiebreaker by assign_count then hostname
						if assignI == assignJ {
							return hostI < hostJ
						}
						return assignI < assignJ
					}
					return wi < wj
				}
				if wi == wj {
					if assignI == assignJ {
						return hostI < hostJ
					}
					return assignI > assignJ
				}
				return wi > wj
			case "hostname":
				if req.SortDir == htmlutil.SortAsc {
					return hostI < hostJ
				}
				return hostI > hostJ
			case "failure_total":
				if req.SortDir == htmlutil.SortAsc {
					if failTotI == failTotJ {
						return hostI < hostJ
					}
					return failTotI < failTotJ
				}
				if failTotI == failTotJ {
					return hostI < hostJ
				}
				return failTotI > failTotJ
			case "failure_distinct":
				if req.SortDir == htmlutil.SortAsc {
					if failDistinctI == failDistinctJ {
						return hostI < hostJ
					}
					return failDistinctI < failDistinctJ
				}
				if failDistinctI == failDistinctJ {
					return hostI < hostJ
				}
				return failDistinctI > failDistinctJ
			case "last_sent_to_provider":
				if req.SortDir == htmlutil.SortAsc {
					// ascending: older first
					if lastI.Equal(lastJ) {
						return hostI < hostJ
					}
					return lastI.Before(lastJ)
				}
				// descending: newer first
				if lastI.Equal(lastJ) {
					return hostI < hostJ
				}
				return lastJ.Before(lastI)
			default: // assign_count
				if req.SortDir == htmlutil.SortAsc {
					if assignI == assignJ {
						return hostI < hostJ
					}
					return assignI < assignJ
				}
				if assignI == assignJ {
					return hostI < hostJ
				}
				return assignI > assignJ
			}
		})

		// Pagination
		pageSize := req.PageSize
		if pageSize <= 0 {
			pageSize = 25
		}
		page := req.Page
		if page <= 0 {
			page = 1
		}
		start := (page - 1) * pageSize
		if start > len(rows) {
			start = len(rows)
		}
		end := start + pageSize
		if end > len(rows) {
			end = len(rows)
		}

		return htmlutil.TableData{Rows: rows[start:end], TotalItems: len(rows)}, nil
	})

	columns := []htmlutil.Column{
		{ID: "hostname", Header: "Hostname", Field: "hostname", Sortable: true, Filterable: true, FilterType: "text", FilterDescription: slurmutil.NodeListFilterDescription, Width: "28ch"},
		{ID: "assign_count", Header: "Assigned Count", Field: "assign_count", Sortable: true, Filterable: false, Width: "140px"},
		{ID: "last_sent_to_provider", Header: "Last Sent", Field: "last_sent_to_provider", Sortable: true, Filterable: false, Width: htmlutil.TimestampColumnWidth},
		{ID: "failure_csv", Header: "Failure Attribution(s)", Field: "failure_csv", Sortable: false, Filterable: false},
		{ID: "failure_total", Header: "Known Failure Count", Field: "failure_total", Sortable: true, Filterable: false, Width: "200px"},
		{ID: "failure_distinct", Header: "Known Distinct Failures", Field: "failure_distinct", Sortable: true, Filterable: false, Width: "200px"},
		{ID: "failure_group", Header: "Failure Group", Field: "failure_group", Sortable: true, Filterable: true, FilterType: "select", EnumOptions: map[string]string{"same": "same", "different": "different", "unknown": "unknown"}, Width: "140px"},
	}

	fieldFormatters := map[string]htmlutil.FieldFormatter{
		"last_sent_to_provider": func(value any) template.HTML {
			if t, ok := value.(time.Time); ok && !t.IsZero() {
				return template.HTML(fmt.Sprintf(`<time-renderer timestamp="%s"/>`, t.Format(time.RFC3339Nano)))
			}
			return template.HTML("")
		},
	}

	return htmlutil.NewTable(htmlutil.TableOptions{
		ID:              "provider-recidivism",
		BasePath:        "/provider_recidivism",
		Columns:         columns,
		PageSizes:       []int{25, 50, 100, 250},
		DefaultSort:     &htmlutil.SortOption{Column: "failure_group", Direction: htmlutil.SortAsc},
		FieldFormatters: fieldFormatters,
		ExportFormats: []htmlutil.ExportFormat{
			{
				Format: "CSV",
				Options: []htmlutil.ExportOption{
					{Label: "Filtered", URL: "#"},
					{Label: "Full", URL: "/provider_recidivism?format=csv"},
				},
			},
		},
	}, provider)
}
