// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package modelrec

import (
	"context"
	"embed"
	"fmt"
	"html"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/htmlutil"
)

//go:embed templates/*
var templateFS embed.FS

const (
	defaultPageSize = 50
	maxPageSize     = 200
)

type modelrecUI struct {
	store *ModelRecStore
}

func newModelrecUI(store *ModelRecStore) *modelrecUI {
	return &modelrecUI{
		store: store,
	}
}

func (m *Module) RegisterAuthorizedRoutes(mux *authz.AuthorizedMux) {
	newModelrecUI(NewModelRecStore(m.pgxpool)).registerRoutes(mux)
}

func (ui *modelrecUI) registerRoutes(mux *authz.AuthorizedMux) {
	mux.HandleFunc("GET /debug/modelrec", rbac.ScopeNodeView, ui.modelrecOverviewEndpoint)
	mux.HandleFunc("GET /debug/modelrec/{id}", rbac.ScopeNodeView, ui.modelrecDetailEndpoint)
}

type ModelRecommendation struct {
	ID         int       `json:"id"`
	Filepath   string    `json:"filepath"`
	Prompt     string    `json:"prompt"`
	ModelName  string    `json:"model_name"`
	LLMSummary string    `json:"llm_summary"`
	CreatedAt  time.Time `json:"created_at"`
}

type modelrecTableProvider struct {
	store *ModelRecStore
}

func (p *modelrecTableProvider) GetData(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
	args := listModelRecommendationsArgs{
		Page:     req.Page,
		PageSize: req.PageSize,
	}

	if filepathFilter, ok := req.Filters["filepath"]; ok && filepathFilter != "" {
		args.PartialFilepathFilter = filepathFilter
	}

	result, err := p.store.listModelRecommendationsWithPagination(ctx, args)
	if err != nil {
		return htmlutil.TableData{}, fmt.Errorf("failed to get model recommendations: %w", err)
	}

	rows := make([]any, len(result.Recommendations))
	for i, rec := range result.Recommendations {
		rowData := map[string]any{
			"id":         rec.ID,
			"filepath":   rec.Filepath,
			"model_name": rec.ModelName,
			"created_at": rec.CreatedAt,
		}
		rows[i] = rowData
	}

	return htmlutil.TableData{
		TotalItems: result.Total,
		Rows:       rows,
	}, nil
}

func truncateString(s string, maxLength int) string {
	if len(s) <= maxLength {
		return s
	}
	return s[:maxLength-3] + "..."
}

func (ui *modelrecUI) createModelrecTable() (*htmlutil.Table, error) {
	modelrecProvider := &modelrecTableProvider{store: ui.store}

	table, err := htmlutil.NewTable(
		htmlutil.TableOptions{
			ID:        "modelrec-recommendations",
			BasePath:  "/debug/modelrec",
			PageSizes: []int{25, 50, 100, 250},
			Columns: []htmlutil.Column{
				{
					ID:         "id",
					Header:     "ID",
					Field:      "id",
					Sortable:   false,
					Filterable: false,
					Width:      "55px",
					Href: func(row any) string {
						if m, ok := row.(map[string]any); ok {
							if id, ok := m["id"].(int); ok {
								return fmt.Sprintf("/debug/modelrec/%d", id)
							}
						}
						return ""
					},
				},
				{
					ID:         "filepath",
					Header:     "Filepath",
					Field:      "filepath",
					Sortable:   false,
					Filterable: true,
				},
				{
					ID:         "model_name",
					Header:     "Model Name",
					Field:      "model_name",
					Sortable:   false,
					Filterable: false,
				},
				{
					ID:     "created_at",
					Header: "Created At",
					Field:  "created_at",
					Width:  htmlutil.TimestampColumnWidth,
				},
			},
			DefaultSort: &htmlutil.SortOption{
				Column:    "created_at",
				Direction: htmlutil.SortDesc,
			},
			FieldFormatters: map[string]htmlutil.FieldFormatter{
				"filepath": func(value any) template.HTML {
					if filepath, ok := value.(string); ok {
						// Show the full filepath without truncation
						return template.HTML(html.EscapeString(filepath))
					}
					return template.HTML(fmt.Sprintf("%v", value))
				},
				"created_at": func(value any) template.HTML {
					t, ok := value.(time.Time)
					if !ok || t.IsZero() {
						return template.HTML("")
					}
					return template.HTML(fmt.Sprintf(`<time-renderer timestamp="%s"/>`, t.Format(time.RFC3339Nano)))
				},
			},
		},
		modelrecProvider,
	)

	return table, err
}

func (ui *modelrecUI) modelrecOverviewEndpoint(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	recommendationsTable, err := ui.createModelrecTable()
	if err != nil {
		http.Error(w, fmt.Sprintf("failed to create recommendations table: %v", err), http.StatusInternalServerError)
		return
	}

	result, err := ui.store.listModelRecommendationsWithPagination(ctx, listModelRecommendationsArgs{
		Page:     1,
		PageSize: maxPageSize,
	})
	if err != nil {
		http.Error(w, fmt.Sprintf("failed to get recommendations: %v", err), http.StatusInternalServerError)
		return
	}

	pageRenderer := func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		return htmlutil.RenderTemplateBytes(r.Context(), templateFS, "templates/modelrec_overview.html", htmlutil.MapPage{
			"Table":                tableHTML,
			"Title":                "Model Recommendations",
			"LastUpdated":          time.Now(),
			"TotalRecommendations": result.Total,
		})
	}

	handler := recommendationsTable.CreateHandler(pageRenderer)
	handler(w, r)
}

func (ui *modelrecUI) modelrecDetailEndpoint(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	idStr := r.PathValue("id")
	if idStr == "" {
		http.Error(w, "ID is required", http.StatusBadRequest)
		return
	}

	id, err := strconv.Atoi(idStr)
	if err != nil {
		http.Error(w, "Invalid ID format", http.StatusBadRequest)
		return
	}

	recommendation, err := ui.store.getModelRecommendationByID(ctx, id)
	if err != nil {
		http.Error(w, fmt.Sprintf("failed to get recommendation: %v", err), http.StatusInternalServerError)
		return
	}

	if recommendation == nil {
		http.Error(w, "Recommendation not found", http.StatusNotFound)
		return
	}

	data := htmlutil.MapPage{
		"Recommendation": recommendation,
		"Title":          fmt.Sprintf("Model Recommendation #%d", recommendation.ID),
	}

	content, err := htmlutil.RenderTemplateBytes(ctx, templateFS, "templates/modelrec_detail.html", data)
	if err != nil {
		http.Error(w, fmt.Sprintf("failed to render template: %v", err), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(content)
}

type listModelRecommendationsArgs struct {
	Page                  int
	PageSize              int
	PartialFilepathFilter string
}

type listModelRecommendationsResult struct {
	Recommendations []*ModelRecommendation
	Total           int
}

type ModelRecStore struct {
	pool *pgxpool.Pool
}

func NewModelRecStore(pool *pgxpool.Pool) *ModelRecStore {
	return &ModelRecStore{pool: pool}
}

func (s *ModelRecStore) listModelRecommendationsWithPagination(ctx context.Context, args listModelRecommendationsArgs) (*listModelRecommendationsResult, error) {
	whereConditions := []string{}
	queryArgs := []interface{}{}
	argIndex := 1

	if args.PartialFilepathFilter != "" {
		whereConditions = append(whereConditions, fmt.Sprintf("filepath ILIKE $%d", argIndex))
		queryArgs = append(queryArgs, "%"+args.PartialFilepathFilter+"%")
		argIndex++
	}

	whereClause := ""
	if len(whereConditions) > 0 {
		whereClause = "WHERE " + strings.Join(whereConditions, " AND ")
	}

	countQuery := fmt.Sprintf("SELECT COUNT(*) FROM model_recommendations %s", whereClause)
	var total int
	err := s.pool.QueryRow(ctx, countQuery, queryArgs...).Scan(&total)
	if err != nil {
		return nil, fmt.Errorf("failed to count recommendations: %w", err)
	}

	offset := (args.Page - 1) * args.PageSize
	queryArgs = append(queryArgs, args.PageSize, offset)

	query := fmt.Sprintf(`
		SELECT id, filepath, prompt, model_name, llm_summary, created_at 
		FROM model_recommendations %s 
		ORDER BY created_at DESC 
		LIMIT $%d OFFSET $%d`, whereClause, argIndex, argIndex+1)

	rows, err := s.pool.Query(ctx, query, queryArgs...)
	if err != nil {
		return nil, fmt.Errorf("failed to query recommendations: %w", err)
	}
	defer rows.Close()

	var recommendations []*ModelRecommendation
	for rows.Next() {
		rec := &ModelRecommendation{}
		err := rows.Scan(&rec.ID, &rec.Filepath, &rec.Prompt, &rec.ModelName, &rec.LLMSummary, &rec.CreatedAt)
		if err != nil {
			return nil, fmt.Errorf("failed to scan recommendation: %w", err)
		}
		recommendations = append(recommendations, rec)
	}

	return &listModelRecommendationsResult{
		Recommendations: recommendations,
		Total:           total,
	}, nil
}

func (s *ModelRecStore) getModelRecommendationByID(ctx context.Context, id int) (*ModelRecommendation, error) {
	query := `
		SELECT id, filepath, prompt, model_name, llm_summary, created_at 
		FROM model_recommendations 
		WHERE id = $1`

	rec := &ModelRecommendation{}
	err := s.pool.QueryRow(ctx, query, id).Scan(&rec.ID, &rec.Filepath, &rec.Prompt, &rec.ModelName, &rec.LLMSummary, &rec.CreatedAt)
	if err != nil {
		if err.Error() == "no rows in result set" {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get recommendation: %w", err)
	}

	return rec, nil
}
