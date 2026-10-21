// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package temporalindexer

import (
	"fmt"
	"html"
	"html/template"
	"maps"
	"net/url"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
)

// temporalIndexerStatusEnumOptions extends the shared Temporal workflow status options
// with statuses specific to the temporal indexer.
func temporalIndexerStatusEnumOptions() map[string]string {
	opts := maps.Clone(htmlutil.TemporalWorkflowStatusEnumOptions)
	opts["INDEXING_ERROR"] = "Indexing Error"
	return opts
}

func temporalWorkflowHref(baseURL, wfID, runID string) string {
	if baseURL == "" || wfID == "" || runID == "" {
		return ""
	}
	return fmt.Sprintf("%sworkflows/%s/%s/history", baseURL, url.PathEscape(wfID), url.PathEscape(runID))
}

func createWorkflowRunsTableColumns(temporalUIBaseURL string) []htmlutil.Column {
	return []htmlutil.Column{
		{
			ID:                                   "workflow_id",
			Header:                               "Workflow ID",
			Field:                                "workflow_id",
			Sortable:                             true,
			Filterable:                           true,
			FilterType:                           "text",
			ShowCopyButtonWithFullContentTooltip: true,
			Href: func(row any) string {
				m, ok := row.(map[string]any)
				if !ok {
					return ""
				}
				wfID, _ := m["workflow_id"].(string)
				runID, _ := m["run_id"].(string)
				return temporalWorkflowHref(temporalUIBaseURL, wfID, runID)
			},
		},
		{
			ID:         "workflow_type",
			Header:     "Workflow Type",
			Field:      "workflow_type",
			Sortable:   true,
			Filterable: true,
			FilterType: "text",
		},
		{
			ID:       "started_at",
			Header:   "Started",
			Field:    "started_at",
			Sortable: true,
			Width:    htmlutil.TimestampColumnWidth,
		},
		{
			ID:          "status",
			Header:      "Status",
			Field:       "status",
			Sortable:    true,
			Filterable:  true,
			FilterType:  "select",
			EnumOptions: temporalIndexerStatusEnumOptions(),
			Width:       htmlutil.TemporalStatusColumnWidth,
		},
		{
			ID:         "indexing_error",
			HeaderHTML: `<nve-icon name="exclamation-triangle" appearance="solid" popovertarget="indexing-error-tooltip" data-tooltip-content="Indexing Error" style="cursor:help"></nve-icon>`,
			Field:      "indexing_error",
			Filterable: true,
			FilterType: "select",
			EnumOptions: map[string]string{
				"has_error": "Has Indexing Error",
				"no_error":  "No Indexing Error",
			},
			Width: "80px",
		},
		{
			ID:     "runtime",
			Header: "Runtime",
			Field:  "runtime",
			Width:  htmlutil.DurationColumnWidth,
		},
		{
			ID:                                   "run_id",
			Header:                               "Run ID",
			Field:                                "run_id",
			HiddenByDefault:                      true,
			ShowCopyButtonWithFullContentTooltip: true,
		},
		{
			ID:              "completed_at",
			Header:          "Completed",
			Field:           "completed_at",
			Sortable:        true,
			HiddenByDefault: true,
			Width:           htmlutil.TimestampColumnWidth,
		},
		{
			ID:              "last_analyzed_at",
			Header:          "Last Analyzed",
			Field:           "last_analyzed_at",
			Sortable:        true,
			HiddenByDefault: true,
			Width:           htmlutil.TimestampColumnWidth,
		},
		{
			ID:              "indexed_by_version",
			Header:          "Indexer Version",
			Field:           "indexed_by_version",
			HiddenByDefault: true,
			Width:           "120px",
		},
		{
			ID:              "indexing_retries",
			Header:          "Retries",
			Field:           "indexing_retries",
			HiddenByDefault: true,
			Width:           "80px",
		},
		{
			ID:                                   "parent_workflow_id",
			Header:                               "Parent Workflow ID",
			Field:                                "parent_workflow_id",
			HiddenByDefault:                      true,
			ShowCopyButtonWithFullContentTooltip: true,
			Href: func(row any) string {
				m, ok := row.(map[string]any)
				if !ok {
					return ""
				}
				wfID, _ := m["parent_workflow_id"].(string)
				runID, _ := m["parent_run_id"].(string)
				return temporalWorkflowHref(temporalUIBaseURL, wfID, runID)
			},
		},
		{
			ID:                                   "parent_run_id",
			Header:                               "Parent Run ID",
			Field:                                "parent_run_id",
			HiddenByDefault:                      true,
			ShowCopyButtonWithFullContentTooltip: true,
		},
		{
			ID:                                   "previous_run_id",
			Header:                               "Previous Run ID",
			Field:                                "previous_run_id",
			HiddenByDefault:                      true,
			ShowCopyButtonWithFullContentTooltip: true,
		},
	}
}

func createWorkflowRunsTableFormatters(temporalUIBaseURL string) map[string]htmlutil.FieldFormatter {
	return map[string]htmlutil.FieldFormatter{
		"status": func(value any) template.HTML {
			if status, ok := value.(string); ok {
				return template.HTML(htmlutil.TemporalStatusTagFromString(status))
			}
			return template.HTML(fmt.Sprintf("%v", value))
		},
		"indexing_error": func(value any) template.HTML {
			if data, ok := value.(map[string]any); ok {
				errorPtr, _ := data["error"].(*string)
				retries, _ := data["retries"].(int)
				workflowID, _ := data["workflow_id"].(string)

				if errorPtr != nil && *errorPtr != "" {
					tooltipContent := html.EscapeString(*errorPtr)
					if retries > 0 {
						tooltipContent = fmt.Sprintf("Retries: %d<br/><br/>%s", retries, tooltipContent)
					}
					contentID := fmt.Sprintf("error-content-%s", html.EscapeString(workflowID))

					return template.HTML(fmt.Sprintf(
						`<span id="%s" style="display:none">%s</span><nve-icon name="exclamation-triangle" appearance="solid" style="color:var(--nve-ref-color-red-tomato-600);cursor:help" popovertarget="workflow-error-tooltip" data-tooltip-content-id="%s"></nve-icon>`,
						contentID, tooltipContent, contentID,
					))
				}
			}
			return template.HTML("")
		},
		"started_at": func(value any) template.HTML {
			if t, ok := value.(time.Time); ok {
				return template.HTML(fmt.Sprintf(`<time-renderer timestamp="%s"/>`, t.Format(time.RFC3339Nano)))
			}
			return template.HTML("")
		},
		"completed_at": func(value any) template.HTML {
			if t, ok := value.(*time.Time); ok && t != nil {
				return template.HTML(fmt.Sprintf(`<time-renderer timestamp="%s"/>`, t.Format(time.RFC3339Nano)))
			}
			return template.HTML("")
		},
		"last_analyzed_at": func(value any) template.HTML {
			if t, ok := value.(*time.Time); ok && t != nil {
				return template.HTML(fmt.Sprintf(`<time-renderer timestamp="%s"/>`, t.Format(time.RFC3339Nano)))
			}
			return template.HTML("")
		},
		"runtime": func(value any) template.HTML {
			if runtime, ok := value.(string); ok {
				return template.HTML(html.EscapeString(runtime))
			}
			return template.HTML("")
		},
	}
}

func createWorkflowRunsRowActions(temporalUIBaseURL string, workflowLogsBaseURL string) []htmlutil.RowAction {
	return []htmlutil.RowAction{
		htmlutil.NewRowAction(htmlutil.ActionConfig{
			IconName:        "maestro-temporal",
			Label:           "Open in Temporal",
			Extract:         htmlutil.ExtractWorkflowIDs,
			HiddenFromTable: temporalUIBaseURL == "",
			HrefFn: func(wfID, runID string) string {
				return temporalWorkflowHref(temporalUIBaseURL, wfID, runID)
			},
			AttrsFn: func(_, _ string) map[string]string {
				return map[string]string{"target": "_blank", "rel": "noopener noreferrer"}
			},
			DisableFn: func(wfID, runID string) string {
				if wfID == "" || runID == "" {
					return "Unavailable: missing workflow or run ID."
				}
				return ""
			},
		}),
		htmlutil.NewRowAction(htmlutil.Grafana(workflowLogsBaseURL, htmlutil.ExtractWorkflowIDs)),
	}
}
