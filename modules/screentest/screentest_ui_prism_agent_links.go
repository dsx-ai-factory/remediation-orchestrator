// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"encoding/json"
	"fmt"
	"net/url"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/agent"
)

// prismAgentRunLine is one agent run: a copyable workflow ID, its verbatim
// status, and a /system/agents link. The numeric run row ID renders nowhere.
type prismAgentRunLine struct {
	WorkflowID string
	Status     string
	Href       string
}

// StatusTone picks the badge tone. Cancellation keeps both spellings: the
// hydrator writes CANCELLED, mapTemporalStatus writes CANCELED.
func (l prismAgentRunLine) StatusTone() string {
	switch l.Status {
	case "FAILED", "TIMED_OUT", "TERMINATED", "CANCELLED", "CANCELED":
		return "danger"
	case "RUNNING":
		return "warning"
	default:
		return "accent"
	}
}

// The fallback copy names each surface's mode filter, so a suppressed shadow
// row never reads as "nothing indexed". Tests and template share these.
const (
	prismCardNoRunFallback  = "— no production classification run indexed for this failure"
	prismDelibNoRunFallback = "— no recommendation run indexed for this analysis"
)

// prismFailureAgentRunLines keeps production runs only: shadow runs measure
// agent-vs-regex agreement and never wrote the card's classification.
func prismFailureAgentRunLines(runs []agent.AgentRunRow) ([]prismAgentRunLine, error) {
	return prismAgentRunLines(runs, func(mode string) bool {
		return mode == string(AgentClassificationModeProduction)
	})
}

// prismDeliberationAgentRunLines drops explicit shadow runs but keeps
// untagged rows: recommendation runs write no mode key, so a production-only
// filter would render every deliberation card as having no run.
func prismDeliberationAgentRunLines(runs []agent.AgentRunRow) ([]prismAgentRunLine, error) {
	return prismAgentRunLines(runs, func(mode string) bool {
		return mode != string(AgentClassificationModeShadow)
	})
}

func prismAgentRunLines(runs []agent.AgentRunRow, keep func(mode string) bool) ([]prismAgentRunLine, error) {
	var lines []prismAgentRunLine
	for _, run := range runs {
		mode, err := prismAgentRunMode(run)
		if err != nil {
			return nil, err
		}
		if !keep(mode) {
			continue
		}
		lines = append(lines, prismAgentRunLine{
			WorkflowID: run.WorkflowID,
			Status:     run.Status,
			// The route is keyed by WorkflowID/RunID, not the row ID.
			Href: fmt.Sprintf("/system/agents/%s?run_id=%s",
				url.PathEscape(run.WorkflowID), url.QueryEscape(run.RunID)),
		})
	}
	return lines, nil
}

func prismAgentRunMode(run agent.AgentRunRow) (string, error) {
	if len(run.DebugMetadata) == 0 {
		return "", nil
	}
	var tags struct {
		Mode string `json:"mode"`
	}
	if err := json.Unmarshal(run.DebugMetadata, &tags); err != nil {
		return "", fmt.Errorf("parse debug_metadata of agent run %d: %w", run.ID, err)
	}
	return tags.Mode, nil
}
