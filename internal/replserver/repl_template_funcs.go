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
	"encoding/json"
	"fmt"
	"html/template"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/md"
)

// REPLTemplateHelpers returns template helper functions for REPL templates
func REPLTemplateHelpers() template.FuncMap {
	return template.FuncMap{
		"timeAgo": formatTimeAgo,
		"markdown": func(s string) template.HTML {
			html, err := md.ConvertToHTML(s)
			if err != nil {
				// Consider logging server-side
				return template.HTML("Error rendering markdown")
			}
			return template.HTML(html)
		},
		"json": func(v interface{}) string {
			// Handle nil input explicitly to return [] instead of null
			if v == nil {
				return "[]"
			}
			jsonBytes, err := json.Marshal(v)
			if err != nil {
				return "[]" // Return empty array string on error
			}
			return string(jsonBytes) // Return the raw JSON string
		},
	}
}

// formatTimeAgo formats a time as a relative duration (e.g., "2 minutes ago")
func formatTimeAgo(t time.Time) string {
	now := time.Now()
	diff := now.Sub(t)

	switch {
	case diff < time.Minute:
		return "just now"
	case diff < time.Hour:
		minutes := int(diff.Minutes())
		if minutes == 1 {
			return "1 minute ago"
		}
		return fmt.Sprintf("%d minutes ago", minutes)
	case diff < 24*time.Hour:
		hours := int(diff.Hours())
		if hours == 1 {
			return "1 hour ago"
		}
		return fmt.Sprintf("%d hours ago", hours)
	default:
		days := int(diff.Hours() / 24)
		if days == 1 {
			return "1 day ago"
		}
		return fmt.Sprintf("%d days ago", days)
	}
}
