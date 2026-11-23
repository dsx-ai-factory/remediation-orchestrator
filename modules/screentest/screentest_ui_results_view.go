// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

const (
	showPreResetRunsParam        = "show_pre_reset_runs"
	screenTestPipelineQueryParam = "pipeline"
)

type screenTestResultsView pipeline.PipelineID

const (
	screenTestResultsViewTouchless screenTestResultsView = screenTestResultsView(pipeline.PipelineTouchless)
	screenTestResultsViewManual    screenTestResultsView = "none"

	defaultScreenTestResultsView = screenTestResultsViewTouchless
)

type screenTestResultsViewChoice struct {
	Value    screenTestResultsView
	Label    string
	Help     string
	Selected bool
}

type screenTestResultsViewSelector struct {
	Choices              []screenTestResultsViewChoice
	URL                  string
	Description          string
	SupportsResetHistory bool
}

// Render shares the selector across pages without changing the page renderer.
func (s screenTestResultsViewSelector) Render() (template.HTML, error) {
	selectorTemplate, err := template.ParseFS(templateFS, "templates/screen_test_results_view_selector.html")
	if err != nil {
		return "", fmt.Errorf("parse results view selector: %w", err)
	}
	var rendered bytes.Buffer
	if err := selectorTemplate.ExecuteTemplate(&rendered, "screen-test-results-view-selector", s); err != nil {
		return "", fmt.Errorf("render results view selector: %w", err)
	}
	return template.HTML(rendered.String()), nil
}

type screenTestResultsOption struct {
	pipeline.RegisteredPipeline
	Phases []pipeline.PhaseType
}

type screenTestResultsSelection struct {
	screenTestResultsOption
	choices []screenTestResultsOption
}

var errInvalidResultsView = errors.New("invalid ScreenTest results view")

func (m *Module) loadScreenTestResultsSelection(ctx context.Context, value string) (screenTestResultsSelection, error) {
	specs, err := pipeline.ListRegisteredSpecs(ctx, m.pool)
	if err != nil {
		return screenTestResultsSelection{}, err
	}
	return selectScreenTestResultsView(value, specs)
}

func selectScreenTestResultsView(value string, specs []pipeline.RegisteredSpec) (screenTestResultsSelection, error) {
	legacy := pipeline.RegisteredPipelines()
	choices := make([]screenTestResultsOption, 0, len(specs)+len(legacy)+1)
	specsByScope := make(map[pipeline.PipelineScope]pipeline.RegisteredSpec, len(specs))
	for _, spec := range specs {
		specsByScope[spec.Scope] = spec
	}
	for _, metadata := range legacy {
		if spec, ok := specsByScope[metadata.Scope]; ok {
			choices = append(choices, registeredResultsOption(metadata, spec))
			delete(specsByScope, metadata.Scope)
			continue
		}
		// Older scripts that have never registered still own history and state.
		// Keep their existing views until their first registration.
		phases, err := pipeline.RegisteredPhases(metadata.Scope)
		if err != nil {
			return screenTestResultsSelection{}, err
		}
		option := screenTestResultsOption{RegisteredPipeline: metadata}
		for _, phase := range phases {
			option.Phases = append(option.Phases, phase.Name)
		}
		choices = append(choices, option)
	}
	for _, spec := range specs {
		if _, ok := specsByScope[spec.Scope]; ok {
			choices = append(choices, registeredResultsOption(pipeline.RegisteredPipeline{
				ID:    pipeline.PipelineID(spec.Scope.ScriptName + "/" + spec.Scope.EntrypointName),
				Label: spec.Name,
				Help:  fmt.Sprintf("Matches runs tagged %s.", spec.Name),
				Scope: spec.Scope,
			}, spec))
		}
	}
	choices = append(choices, screenTestResultsOption{RegisteredPipeline: pipeline.RegisteredPipeline{
		ID:          pipeline.PipelineID(screenTestResultsViewManual),
		Label:       "Manual / Other",
		Description: "Showing runs that do not match any pipeline.",
		Help:        "Runs without a complete tag match for any pipeline, including untagged runs. Pipeline resets do not apply.",
	}})
	if value == "" {
		value = string(defaultScreenTestResultsView)
	}
	for _, option := range choices {
		if string(option.ID) == value {
			return screenTestResultsSelection{screenTestResultsOption: option, choices: choices}, nil
		}
	}
	return screenTestResultsSelection{}, fmt.Errorf("%w %q", errInvalidResultsView, value)
}

func registeredResultsOption(metadata pipeline.RegisteredPipeline, spec pipeline.RegisteredSpec) screenTestResultsOption {
	metadata.RunSelectionTags = []string{spec.Name}
	metadata.IncludesPipelineState = true
	metadata.SupportsResetHistory = true
	option := screenTestResultsOption{RegisteredPipeline: metadata, Phases: make([]pipeline.PhaseType, 0, len(spec.Phases))}
	for _, phase := range spec.Phases {
		option.Phases = append(option.Phases, phase.Name)
	}
	return option
}

// Keep the table's filter-form URLs and the selector's page URLs on the same
// view, including when a table-only request rebuilds the columns and rows.
func normalizeScreenTestResultsFilters(r *http.Request) url.Values {
	query := r.URL.Query()
	changed := false
	for _, param := range []string{screenTestPipelineQueryParam, showPreResetRunsParam} {
		key := "filter_" + param
		values, ok := query[key]
		if !ok {
			continue
		}
		if !query.Has(param) {
			query[param] = values
		}
		query.Del(key)
		if r.Form != nil {
			r.Form[param] = query[param]
			r.Form.Del(key)
		}
		changed = true
	}
	if changed {
		r.URL.RawQuery = query.Encode()
	}
	return query
}

func (m *Module) screenTestResultsSelectionFromRequest(w http.ResponseWriter, r *http.Request) (screenTestResultsSelection, bool) {
	query := normalizeScreenTestResultsFilters(r)
	resultsView, err := m.loadScreenTestResultsSelection(r.Context(), query.Get(screenTestPipelineQueryParam))
	if err != nil {
		if errors.Is(err, errInvalidResultsView) {
			http.Error(w, "Select an available ScreenTest pipeline", http.StatusBadRequest)
		} else {
			m.logger.ErrorContext(r.Context(), "failed to load ScreenTest pipelines", "error", err)
			htmlutil.WriteInternalServerError(w, r, "Failed to load ScreenTest pipelines")
		}
		return screenTestResultsSelection{}, false
	}
	return resultsView, true
}

func (v screenTestResultsSelection) pipelineScope() (pipeline.PipelineScope, bool) {
	return v.Scope, v.IncludesPipelineState
}

func (v screenTestResultsSelection) showsPreResetRuns(r *http.Request) bool {
	return v.SupportsResetHistory && r.FormValue(showPreResetRunsParam) == "true"
}

func (v screenTestResultsSelection) selector(r *http.Request) screenTestResultsViewSelector {
	viewURL := *r.URL
	query := viewURL.Query()
	query.Del("page")
	query.Del("sort")
	query.Del("dir")
	query.Del(screenTestPipelineQueryParam)
	query.Del(showPreResetRunsParam)
	viewURL.RawQuery = query.Encode()

	choices := make([]screenTestResultsViewChoice, 0, len(v.choices))
	for _, choice := range v.choices {
		choices = append(choices, screenTestResultsViewChoice{
			Value:    screenTestResultsView(choice.ID),
			Label:    choice.Label,
			Help:     choice.Help,
			Selected: choice.ID == v.ID,
		})
	}

	return screenTestResultsViewSelector{
		Choices:              choices,
		URL:                  viewURL.String(),
		Description:          v.Description,
		SupportsResetHistory: v.SupportsResetHistory,
	}
}

func (v screenTestResultsSelection) historyOptions(showPreResetRuns bool) history.HistoryQueryOptions {
	if v.ID == pipeline.PipelineID(screenTestResultsViewManual) {
		// Exclude complete pipeline selections so partially tagged runs remain visible.
		options := history.HistoryQueryOptions{}
		for _, option := range v.choices {
			if len(option.RunSelectionTags) > 0 {
				options.ExcludedTagGroups = append(options.ExcludedTagGroups, option.RunSelectionTags)
			}
		}
		return options
	}
	options := history.HistoryQueryOptions{
		Tags: v.RunSelectionTags,
	}
	if showPreResetRuns {
		return options
	}
	if v.SupportsResetHistory {
		options.ApplyResets = true
		options.ResetScopes = []history.PipelineResetScope{{
			Tags:                   v.RunSelectionTags,
			PipelineScriptName:     v.Scope.ScriptName,
			PipelineEntrypointName: v.Scope.EntrypointName,
		}}
	}
	return options
}

func resultsViewPath(path string, resultsView screenTestResultsView, showPreResetRuns bool) string {
	parsed, err := url.Parse(path)
	if err != nil {
		panic(fmt.Sprintf("parse ScreenTest results path %q: %v", path, err))
	}
	query := parsed.Query()
	query.Set(screenTestPipelineQueryParam, string(resultsView))
	if showPreResetRuns && resultsView != screenTestResultsViewManual {
		query.Set(showPreResetRunsParam, "true")
	} else {
		query.Del(showPreResetRunsParam)
	}
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

// tenantScopedPath carries the tenant in the link itself. Copied links, browser
// context-menu navigation, and opening a link in a new tab never reach the
// layout's click handler, which is what otherwise appends the tenant, so a
// server-rendered href has to be scoped before it is written.
func tenantScopedPath(path, tenantID string) string {
	if tenantID == "" {
		return path
	}
	parsed, err := url.Parse(path)
	if err != nil {
		panic(fmt.Sprintf("parse ScreenTest tenant path %q: %v", path, err))
	}
	query := parsed.Query()
	if query.Has(tenant.QueryParam) {
		return path
	}
	query.Set(tenant.QueryParam, tenantID)
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

func rowResultsView(row map[string]any) screenTestResultsView {
	value, _ := row[screenTestPipelineQueryParam].(string)
	if value == "" {
		return defaultScreenTestResultsView
	}
	return screenTestResultsView(value)
}

func rowShowsPreResetRuns(row map[string]any) bool {
	showPreResetRuns, _ := row[showPreResetRunsParam].(bool)
	return showPreResetRuns
}
