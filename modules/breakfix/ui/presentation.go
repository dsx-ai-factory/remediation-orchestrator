// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package breakfixui

import (
	"fmt"
	"html"
	"html/template"
	"sort"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/breakfix/episode"
	historysdk "github.com/dsx-ai-factory/remediation-orchestrator/sdk/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
)

// EventTypeInfo holds event type metadata for templates.
type EventTypeInfo struct {
	Name           string
	Color          string
	DefaultChecked bool
}

// AllEventTypes is the ordered list of all event types for UI display.
var AllEventTypes = []string{
	episode.ENTERED_BREAKFIX,
	episode.DIAGNOSED,
	episode.ASSIGNED_TO_ENGINEER,
	episode.ASSIGNED_TO_PROVIDER,
	episode.ASSIGNED_TO_OPERATOR,
	episode.AUTOMATED_REMEDIATION,
	episode.VALIDATION,
	episode.REPAIR,
	episode.QUARANTINE,
	episode.EXITED_BREAKFIX,
	episode.SCREENTEST,
	"ROUTED_TO_POOR_PERFORMERS",
	"SLOW_NODES_TESTING",
	"SLOW_NODES_RELEASED",
	"SLOW_NODES_TEST_FAILED",
	"SLOW_NODES_TEST_DISCARDED",
	"SLOW_NODES_REVIEW_PENDING",
	historysdk.SEEN,
	historysdk.UNSEEN,
	"GPURTM_FAILURE_PREDICTED",
}

// GetEventTypeBadgeColor returns the nve-badge color attribute value for an event type.
// These colors align with the Elements visualization categorical palette.
func GetEventTypeBadgeColor(eventType string) string {
	switch eventType {
	case episode.ENTERED_BREAKFIX:
		return "yellow-amber"
	case episode.DIAGNOSED:
		return "purple-violet"
	case episode.AUTOMATED_REMEDIATION:
		return "purple-lavender"
	case episode.VALIDATION:
		return "lime-pear"
	case episode.REPAIR:
		return "yellow-nova"
	case episode.ASSIGNED_TO_ENGINEER:
		return "pink-rose"
	case episode.ASSIGNED_TO_OPERATOR:
		return "blue-cobalt"
	case episode.ASSIGNED_TO_PROVIDER:
		return "teal-cyan"
	case episode.EXITED_BREAKFIX:
		return "green-grass"
	case episode.QUARANTINE:
		return "pink-magenta"
	case episode.SCREENTEST:
		return "gray-slate"
	case historysdk.SEEN:
		return "teal-seafoam"
	case historysdk.UNSEEN:
		return "orange-pumpkin"
	case "GPURTM_FAILURE_PREDICTED":
		return "red"
	case "ROUTED_TO_POOR_PERFORMERS":
		return "purple-plum"
	case "SLOW_NODES_TESTING":
		return "blue-indigo"
	case "SLOW_NODES_RELEASED":
		return "green-jade"
	case "SLOW_NODES_TEST_FAILED":
		return "red-tomato"
	case "SLOW_NODES_TEST_DISCARDED":
		return "gray-denim"
	case "SLOW_NODES_REVIEW_PENDING":
		return "blue-sky"
	default:
		return "gray-slate"
	}
}

// GetEventTypeInfoList returns event type info for template rendering.
func GetEventTypeInfoList() []EventTypeInfo {
	defaultChecked := map[string]bool{
		episode.ENTERED_BREAKFIX: true,
		episode.EXITED_BREAKFIX:  true,
	}

	result := make([]EventTypeInfo, len(AllEventTypes))
	for i, et := range AllEventTypes {
		result[i] = EventTypeInfo{
			Name:           et,
			Color:          GetEventTypeBadgeColor(et),
			DefaultChecked: defaultChecked[et],
		}
	}
	return result
}

// FormatEventTypeBadge formats an event type as an nve-badge element.
func FormatEventTypeBadge(eventType string) template.HTML {
	if eventType == "" {
		return template.HTML(`<span nve-text="body sm muted">N/A</span>`)
	}
	badgeColor := GetEventTypeBadgeColor(eventType)
	return template.HTML(fmt.Sprintf(`<nve-badge color="%s">%s</nve-badge>`, badgeColor, html.EscapeString(eventType)))
}

func makeTicketHrefFormatter(ticketMap map[string]TicketSettings) htmlutil.HrefFormatter {
	ticketURLResolver := NewTicketURLResolver(ticketMap)
	return func(row any) string {
		rowMap, ok := row.(map[string]any)
		if !ok {
			return ""
		}
		val, ok := rowMap["tag_ticket"].(string)
		if !ok || val == "" {
			return ""
		}
		return ticketURLResolver.URL(val)
	}
}

// CreateTagsSubRowFormatter creates a sub-row formatter for displaying tags using nve-badge elements.
// This is used by both the history events table and the node page history table.
func CreateTagsSubRowFormatter() htmlutil.SubRowFormatter {
	return CreateTagsSubRowFormatterWithExclusions(nil)
}

// CreateTagsSubRowFormatterWithExclusions creates a sub-row formatter that excludes specified tag keys.
// Use this when certain tags are already displayed in table columns and would be redundant.
func CreateTagsSubRowFormatterWithExclusions(excludeKeys []string) htmlutil.SubRowFormatter {
	// Build a set of excluded keys for fast lookup
	excludeSet := make(map[string]bool)
	for _, key := range excludeKeys {
		excludeSet[key] = true
	}

	return func(row any) template.HTML {
		rowMap, ok := row.(map[string]any)
		if !ok {
			return ""
		}
		tagsMap, ok := rowMap["tags"].(map[string]string)
		if !ok || len(tagsMap) == 0 {
			return ""
		}
		keys := []string{}
		for key := range tagsMap {
			// Skip excluded keys
			if excludeSet[key] {
				continue
			}
			keys = append(keys, key)
		}
		// If all keys were excluded, return empty
		if len(keys) == 0 {
			return ""
		}
		sort.Strings(keys)
		var tags []string
		var copyPairs []string
		for _, key := range keys {
			val := tagsMap[key]
			escapedKey := html.EscapeString(key)
			escapedVal := html.EscapeString(val)
			tagContent := fmt.Sprintf("%s: %s", escapedKey, escapedVal)
			copyPairs = append(copyPairs, tagContent)

			// Style for truncating long tag content
			tagStyle := `style="max-width: 400px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap"`

			tags = append(tags, fmt.Sprintf(`<nve-badge color="purple-plum" %s title="%s">%s</nve-badge>`,
				tagStyle, tagContent, tagContent))
		}
		copyValue := strings.Join(copyPairs, ", ")
		return template.HTML(`<div style="margin-top: -3px; display: flex; align-items: center; gap: 2px"><span>Tags:</span><nve-copy-button container="flat" size="sm" onclick="maestro.copyToClipboard(this.getAttribute('value'), { tooltipTrigger: this })" value="` + copyValue + `" aria-label="Copy all tags"></nve-copy-button></div><div style="flex: 1; min-width: 0; display: flex; flex-wrap: wrap; gap: 4px">` + strings.Join(tags, " ") + `</div>`)
	}
}
