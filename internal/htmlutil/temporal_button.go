// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package htmlutil

import (
	"context"
	"fmt"
	"html"
	"html/template"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
)

// TemporalButtonOptions contains options for creating a temporal button
type TemporalButtonOptions struct {
	WorkflowID        string
	RunID             string
	TemporalBase      string
	GrafanaBase       string
	NotScriptWorkflow bool
	Small             bool
}

// AuthorizedTemporalUIBaseURL prevents shared Temporal namespaces from exposing cross-tenant links to non-site-administrators.
func AuthorizedTemporalUIBaseURL(ctx context.Context) string {
	if !rbac.Allowed(ctx, rbac.ScopeSiteAdmin) {
		return ""
	}
	tc := tenant.FromContext(ctx)
	if tc == nil {
		return ""
	}
	return tc.TemporalUIBaseURL
}

// CreateTemporalButton creates a temporal-button component HTML for workflow information
func CreateTemporalButton(workflowID, runID, temporalBase, grafanaBase string) template.HTML {
	return CreateTemporalButtonWithOptions(TemporalButtonOptions{
		WorkflowID:   workflowID,
		RunID:        runID,
		TemporalBase: temporalBase,
		GrafanaBase:  grafanaBase,
	})
}

// CreateTemporalButtonWithOptions creates a temporal-button component HTML with additional options
func CreateTemporalButtonWithOptions(opts TemporalButtonOptions) template.HTML {
	// Escape all values for safe HTML attribute insertion
	workflowIDEscaped := html.EscapeString(opts.WorkflowID)
	runIDEscaped := html.EscapeString(opts.RunID)
	temporalBaseEscaped := html.EscapeString(opts.TemporalBase)
	grafanaBaseEscaped := html.EscapeString(opts.GrafanaBase)

	// Build the temporal-button component HTML
	htmlStr := fmt.Sprintf(
		`<temporal-button workflow-id="%s"`,
		workflowIDEscaped,
	)

	if opts.RunID != "" {
		htmlStr += fmt.Sprintf(` run-id="%s"`, runIDEscaped)
	}

	if opts.TemporalBase != "" {
		htmlStr += fmt.Sprintf(` temporal-ui-base-path="%s"`, temporalBaseEscaped)
	}

	if opts.GrafanaBase != "" {
		htmlStr += fmt.Sprintf(` grafana-base-path="%s"`, grafanaBaseEscaped)
	}

	if opts.NotScriptWorkflow {
		htmlStr += ` not-script-workflow`
	}

	if opts.Small {
		htmlStr += ` small`
	}

	htmlStr += `></temporal-button>`

	return template.HTML(htmlStr)
}
