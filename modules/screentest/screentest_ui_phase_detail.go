// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/tracker"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm/slurmutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
)

const (
	displayStatusPassed  = "passed"
	displayStatusFailed  = "failed"
	displayStatusRunning = "running"
	displayStatusQueuing = "queuing"
)

type phaseDetailUIGroup struct {
	ID              string
	Type            string
	Status          string
	Error           string
	Nodes           []string
	NodeList        string
	Size            int
	WorkflowID      string
	RunID           string
	ValidatorResult *ValidatorResult
}

type phaseDetailReasonGroup struct {
	Reason    string
	Groups    []phaseDetailUIGroup
	IsFailure bool
}

func (m *Module) handleScreenTestPhaseDetail(w http.ResponseWriter, r *http.Request) {
	workflowID := r.PathValue("workflowID")
	phaseStr := r.PathValue("phaseNum")

	phaseNum, err := strconv.Atoi(phaseStr)
	if err != nil || phaseNum <= 0 {
		http.Error(w, "invalid phase number", http.StatusBadRequest)
		return
	}

	ctx := r.Context()

	screenTestRunID, err := GetLatestScreenTestRunIDByWorkflowID(ctx, m.pool, workflowID)
	if errors.Is(err, ErrNotFound) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if err != nil {
		m.logger.Error("failed to get screen test run", "workflow_id", workflowID, "error", err)
		http.Error(w, "An internal server error occurred", http.StatusInternalServerError)
		return
	}

	phaseRun, err := GetPhaseRunByNumber(ctx, m.pool, screenTestRunID, phaseNum)
	if errors.Is(err, ErrNotFound) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if err != nil {
		m.logger.Error("failed to get phase run", "run_id", screenTestRunID, "phase_num", phaseNum, "error", err)
		http.Error(w, "An internal server error occurred", http.StatusInternalServerError)
		return
	}

	nodeGroupRuns, err := GetNodeGroupRunsByPhaseID(ctx, m.pool, GetNodeGroupRunsByPhaseIDArgs{PhaseID: phaseRun.PhaseID})
	if err != nil {
		m.logger.Error("failed to get node group runs", "phase_run_id", phaseRun.PhaseID, "error", err)
		http.Error(w, "An internal server error occurred", http.StatusInternalServerError)
		return
	}

	phaseGroups, passedNodes := m.toPhaseDetailUIGroups(nodeGroupRuns)

	var unknownSummary PhaseUnknownSummary
	if len(phaseRun.PhaseState) > 0 {
		var phaseState tracker.Phase
		if jsonErr := json.Unmarshal(phaseRun.PhaseState, &phaseState); jsonErr != nil {
			m.logger.Warn("failed to unmarshal phase state", "phase_number", phaseNum, "error", jsonErr)
		} else {
			unknownSummary = m.extractUnknownNodesInfoFromPhase(&phaseState)
		}
	}

	title := fmt.Sprintf("Screen Test Phase %d", phaseNum)
	if phaseRun.PhaseName != "" {
		title += fmt.Sprintf(": %s", phaseRun.PhaseName)
	}

	data := htmlutil.MapPage{
		"Title":            title,
		"WorkflowID":       phaseRun.WorkflowID,
		"RunID":            phaseRun.RunID,
		"ParentWorkflowID": workflowID,
		"PhaseNum":         phaseNum,
		"Groups":           buildReasonGroups(phaseGroups),
		"UnknownSummary":   unknownSummary,
		"PhaseTiming":      buildPhaseTimingFromRun(phaseRun, phaseNum),
		"Links":            m.externalLinks(),
		"PassedNodes":      slurmutil.ConvertToNodeListSyntax(passedNodes),
		"PassedNodesCount": len(passedNodes),
	}

	htmlutil.RenderTemplateWithFuncs(ctx, templateFS, "templates/screen_test_phase_detail.html", w, data, template.FuncMap{
		"formatDuration": htmlutil.FormatDuration,
		"preWrap":        htmlutil.PreWrap,
	})
}

// toPhaseDetailUIGroups converts raw node group runs into UI groups and collects passed node hostnames.
func (m *Module) toPhaseDetailUIGroups(ngrs []NodeGroupRun) ([]phaseDetailUIGroup, []string) {
	var passedNodes []string
	groups := make([]phaseDetailUIGroup, 0, len(ngrs))

	for _, ngr := range ngrs {
		status := nodeGroupRunStatus(ngr)

		var vr *ValidatorResult
		if len(ngr.ValidatorResult) > 0 {
			var v ValidatorResult
			if jsonErr := json.Unmarshal(ngr.ValidatorResult, &v); jsonErr != nil {
				m.logger.Warn("failed to unmarshal validator result", "group_id", ngr.GroupID, "error", jsonErr)
			} else {
				vr = &v
			}
		}

		errStr := ""
		if ngr.Error != nil {
			errStr = *ngr.Error
		}

		groups = append(groups, phaseDetailUIGroup{
			ID:              ngr.GroupID,
			Type:            ngr.GroupType,
			Status:          status,
			Error:           errStr,
			Nodes:           ngr.NodeHostnames,
			NodeList:        slurmutil.ConvertToNodeListSyntax(ngr.NodeHostnames),
			Size:            len(ngr.NodeHostnames),
			WorkflowID:      ngr.WorkflowID,
			RunID:           ngr.RunID,
			ValidatorResult: vr,
		})

		if status == displayStatusPassed {
			passedNodes = append(passedNodes, ngr.NodeHostnames...)
		}
	}

	return groups, passedNodes
}

// buildReasonGroups buckets phase UI groups by their failure reason (or status) and sorts them
// so passed groups come first, followed by running, queuing, then failures grouped by error message.
func buildReasonGroups(groups []phaseDetailUIGroup) []phaseDetailReasonGroup {
	reasonMap := make(map[string][]phaseDetailUIGroup)
	for _, g := range groups {
		key := g.Status
		if g.Status == displayStatusFailed && g.Error != "" {
			key = g.Error
		}
		reasonMap[key] = append(reasonMap[key], g)
	}

	reasonGroups := make([]phaseDetailReasonGroup, 0, len(reasonMap))
	for reason, gs := range reasonMap {
		reasonGroups = append(reasonGroups, phaseDetailReasonGroup{
			Reason:    reason,
			Groups:    gs,
			IsFailure: gs[0].Status == displayStatusFailed,
		})
	}

	sort.Slice(reasonGroups, func(i, j int) bool {
		pi, pj := phaseDetailReasonPriority(reasonGroups[i].Reason), phaseDetailReasonPriority(reasonGroups[j].Reason)
		if pi != pj {
			return pi < pj
		}
		return reasonGroups[i].Reason < reasonGroups[j].Reason
	})

	return reasonGroups
}

func phaseDetailReasonPriority(reason string) int {
	switch reason {
	case displayStatusPassed:
		return 1
	case displayStatusRunning:
		return 2
	case displayStatusQueuing:
		return 3
	case displayStatusFailed:
		return 4
	default:
		return 5
	}
}

// nodeGroupRunStatus maps a NodeGroupRun's persisted status fields to the display status string
// used by the template. The node-groups API returns these same strings as its outcome field,
// so they are a wire contract, not just display text.
func nodeGroupRunStatus(ngr NodeGroupRun) string {
	switch ngr.Status {
	case ScreenTestRunStatusCompleted:
		if ngr.TestStatus != nil && *ngr.TestStatus == HostStatusPassed {
			return displayStatusPassed
		}
		return displayStatusFailed
	case ScreenTestRunStatusFailed:
		return displayStatusFailed
	case ScreenTestRunStatusNotStarted:
		return displayStatusQueuing
	case ScreenTestRunStatusRunning:
		return displayStatusRunning
	case ScreenTestRunStatusCanceled:
		return "canceled"
	case ScreenTestRunStatusTerminated:
		return "terminated"
	case ScreenTestRunStatusTimedOut:
		return "timed_out"
	default:
		return strings.ToLower(string(ngr.Status))
	}
}

// buildPhaseTimingFromRun constructs a PhaseTimingInfo from the persisted phase run fields.
func buildPhaseTimingFromRun(phaseRun *ScreenTestPhaseRun, phaseNum int) *PhaseTimingInfo {
	pt := &PhaseTimingInfo{PhaseNumber: phaseNum}

	if phaseRun.StartedAt != nil {
		pt.StartTime = *phaseRun.StartedAt
	}
	if phaseRun.CompletedAt != nil {
		pt.EndTime = *phaseRun.CompletedAt
	}
	if !pt.StartTime.IsZero() && !pt.EndTime.IsZero() {
		pt.Duration = pt.EndTime.Sub(pt.StartTime)
	}

	pt.Status = strings.ToLower(string(phaseRun.Status))

	return pt
}
