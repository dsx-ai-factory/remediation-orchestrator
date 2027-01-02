// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"html/template"
	"net/http"

	breakfixui "github.com/dsx-ai-factory/remediation-orchestrator/modules/breakfix/ui"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
)

func (mod *Module) historyUI() *breakfixui.Server {
	return breakfixui.New(mod.pool, mod.uiBasePath, mod.ticketPrefixURLMap, mod.logger)
}

// Keep history as the registrar so existing tenant configurations retain the UI.
func (mod *Module) uiRegisterRoutes(mux *authz.AuthorizedMux) {
	mod.historyUI().RegisterAuthorizedRoutes(mux)
	for old, target := range map[string]string{
		"/history":           breakfixui.HistoryPath,
		"/history/analytics": breakfixui.AnalyticsPath,
	} {
		redirect := router.PrefixRedirectHandler(old, target)
		mux.HandleFunc("GET "+old, rbac.ScopeNodeView, func(w http.ResponseWriter, r *http.Request) {
			redirect(w, router.RequestWithTenantQuery(r))
		})
	}
}

// EventTypeInfo preserves presentation metadata for existing history callers.
type EventTypeInfo = breakfixui.EventTypeInfo

var AllEventTypes = breakfixui.AllEventTypes

func GetEventTypeBadgeColor(eventType string) string {
	return breakfixui.GetEventTypeBadgeColor(eventType)
}

func GetEventTypeInfoList() []EventTypeInfo { return breakfixui.GetEventTypeInfoList() }

func FormatEventTypeBadge(eventType string) template.HTML {
	return breakfixui.FormatEventTypeBadge(eventType)
}

func CreateTagsSubRowFormatter() htmlutil.SubRowFormatter {
	return breakfixui.CreateTagsSubRowFormatter()
}

func CreateTagsSubRowFormatterWithExclusions(excludeKeys []string) htmlutil.SubRowFormatter {
	return breakfixui.CreateTagsSubRowFormatterWithExclusions(excludeKeys)
}
