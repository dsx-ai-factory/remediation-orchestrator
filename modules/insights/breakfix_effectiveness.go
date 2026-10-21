// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package insights

import (
	"context"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
)

// BreakFixEffectiveness is a struct that records the effectiveness of a breakfix workflow run.
type BreakFixEffectiveness struct {
	ClusterID                         string        `json:"cluster_id"`
	Hostname                          string        `json:"hostname"`
	Success                           bool          `json:"success"`                              // the node is successfully remediated without any human intervention
	EnterTime                         time.Time     `json:"enter_time"`                           // the time when the node entered breakfix
	ExitTime                          time.Time     `json:"exit_time"`                            // the time when the node exited breakfix
	RemediationDuration               time.Duration `json:"remediation_duration"`                 // the duration of the node spent in automation until it was successfully remediated
	DrainToTriageDuration             time.Duration `json:"drain_to_triage_duration"`             // the duration from the node being drained to entering breakfix
	AssignedToOperatorCount           int           `json:"assigned_to_operator_count"`           // the number of times the node was assigned to an operator
	AssignedToEngineerCount           int           `json:"assigned_to_engineer_count"`           // the number of times the node was assigned to an engineer
	AssignedToProviderCount           int           `json:"assigned_to_provider_count"`           // the number of times the node was assigned to a provider
	FirstAssignment                   string        `json:"first_assignment"`                     // the type of the first assignment to provider, operator or engineer
	FirstAssignmentTime               time.Time     `json:"first_assignment_time"`                // the time when the node was first assigned to provider, operator or engineer
	FirstAssignmentFailureAttribution string        `json:"first_assignment_failure_attribution"` // result of get_failure_attribution_from_reason from first assignment event
	FirstAssignmentHealthcheckMessage string        `json:"first_assignment_healthcheck_msg"`     // the category of health check failure
	FirstValidationPass               int           `json:"first_validation_pass"`                // count of first validation passes after operator assignment
	FirstValidationFail               int           `json:"first_validation_fail"`                // count of first validation fails after operator assignment
	ValidationPass                    int           `json:"validation_pass"`                      // total count of validation passes
	ValidationFail                    int           `json:"validation_fail"`                      // total count of validation fails
	FirstValidationType               string        `json:"first_validation_type"`                // the validation type of the first validation after operator assignment
	FirstValidationMessage            string        `json:"first_validation_message"`             // the validation message of the first validation after operator assignment
	FirstValidationRunbook            string        `json:"first_validation_runbook"`             // the validation runbook of the first validation after operator assignment
	TimeWithOperator                  time.Duration `json:"time_with_operator"`                   // the total time spent with operator assignments
	TimeWithEngineer                  time.Duration `json:"time_with_engineer"`                   // the total time spent with engineer assignments
	TimeWithProvider                  time.Duration `json:"time_with_provider"`                   // the total time spent with provider assignments
	TimeWithAutomation                time.Duration `json:"time_with_automation"`                 // the total time spent with automation assignments
}

// calculateBreakFixEffectiveness calculates the effectiveness of a breakfix workflow run.
// It returns the next start time to run the calculation and the effectiveness records.
func calculateBreakFixEffectiveness(ctx context.Context, from time.Time, to time.Time, h *history.Module, logger *slog.Logger) (time.Time, []*BreakFixEffectiveness, error) {
	allEvents := []*history.NodeHistory{}
	offset := 0
	limit := 2000

	for {
		total, events, err := h.ExitedNodesEvents(ctx, history.QueryConditions{
			FromTime:  from,
			ToTime:    to,
			Limit:     limit,
			Offset:    offset,
			SortBy:    "occurred_at",
			SortOrder: "desc",
		})
		if err != nil {
			return from, nil, err
		}

		allEvents = append(allEvents, events...)

		// If we got fewer records than the limit or got all the records, we've reached the end
		if len(events) < limit || len(allEvents) >= total {
			break
		}

		offset += limit
	}

	exitedNodeHistory := map[int][]*history.NodeHistory{}

	// First pass: create a map of nodes and their breakfix events
	// Use breakfix_id as key because a node may enter breakfix multiple times.
	for _, event := range allEvents {
		exitedNodeHistory[event.BreakfixID] = append(exitedNodeHistory[event.BreakfixID], event)
	}

	// Second pass: Compute the effectiveness for each node.
	effectivenessRecords := []*BreakFixEffectiveness{}
	for breakfixID, events := range exitedNodeHistory {
		effectiveness := &BreakFixEffectiveness{
			ClusterID: events[0].ClusterID,
			Hostname:  events[0].Hostname,
		}

		// sort the events by occurred_at descending
		sort.Slice(events, func(i, j int) bool {
			return events[i].OccurredAt.Before(events[j].OccurredAt)
		})

		operatorTickets := map[string]bool{}
		engineerTickets := map[string]bool{}
		providerTickets := map[string]bool{}
		for _, event := range events {
			switch event.EventType {
			case history.EXITED_BREAKFIX:
				effectiveness.ExitTime = event.OccurredAt
			case history.ENTERED_BREAKFIX:
				effectiveness.EnterTime = event.OccurredAt
				effectiveness.DrainToTriageDuration = calculateDrainToTriageDuration(event.OccurredAt, event.Tags["drain_at"])
			case history.ASSIGNED_TO_OPERATOR:
				trackAssignment(effectiveness, event, operatorTickets)
			case history.ASSIGNED_TO_ENGINEER:
				trackAssignment(effectiveness, event, engineerTickets)
			case history.ASSIGNED_TO_PROVIDER:
				trackAssignment(effectiveness, event, providerTickets)
			}
		}

		// check if we have the complete data set to compute
		if effectiveness.EnterTime.IsZero() || effectiveness.ExitTime.IsZero() {
			logger.Error("Incomplete data set for breakfix effectiveness. Skipping the run.", "breakfix_id", breakfixID, "hostname", effectiveness.Hostname,
				"enter_time", effectiveness.EnterTime, "exit_time", effectiveness.ExitTime)
			continue
		}

		effectiveness.AssignedToOperatorCount = len(operatorTickets)
		effectiveness.AssignedToEngineerCount = len(engineerTickets)
		effectiveness.AssignedToProviderCount = len(providerTickets)
		effectiveness.RemediationDuration = effectiveness.ExitTime.Sub(effectiveness.EnterTime)
		effectiveness.Success = (effectiveness.AssignedToOperatorCount + effectiveness.AssignedToEngineerCount + effectiveness.AssignedToProviderCount) == 0

		// Calculate time spent with different assignees
		calculateAssigneeTime(effectiveness, events)

		// Calculate validation metrics for this breakfix entry
		calculateProviderValidationMetrics(effectiveness, events)

		effectivenessRecords = append(effectivenessRecords, effectiveness)
	}

	return to, effectivenessRecords, nil
}

// trackAssignment handles the common logic for tracking assignments
func trackAssignment(effectiveness *BreakFixEffectiveness, event *history.NodeHistory, tickets map[string]bool) {
	if event == nil {
		return
	}
	tickets[event.Tags["ticket"]] = true
	if effectiveness.FirstAssignment == "" {
		effectiveness.FirstAssignmentTime = event.OccurredAt
		effectiveness.FirstAssignment = event.EventType
	}
}

// calculateAssigneeTime calculates the time spent with different assignees based on event history
func calculateAssigneeTime(effectiveness *BreakFixEffectiveness, events []*history.NodeHistory) {
	// Sort events chronologically for time calculation
	sortedEvents := make([]*history.NodeHistory, len(events))
	copy(sortedEvents, events)
	sort.Slice(sortedEvents, func(i, j int) bool {
		return sortedEvents[i].OccurredAt.Before(sortedEvents[j].OccurredAt)
	})

	// Stack of unresolved assignees - top of stack is the active assignee
	assigneeStack := []string{}

	// Helper to get current assignee (top of stack or automation if empty)
	getCurrentAssignee := func() string {
		if len(assigneeStack) == 0 {
			return "automation"
		}
		return assigneeStack[len(assigneeStack)-1]
	}

	lastEventTime := effectiveness.EnterTime

	for _, event := range sortedEvents {
		// Calculate time delta from previous event and assign to current assignee
		if !lastEventTime.IsZero() {
			timeDelta := event.OccurredAt.Sub(lastEventTime)
			switch getCurrentAssignee() {
			case "operator":
				effectiveness.TimeWithOperator += timeDelta
			case "engineer":
				effectiveness.TimeWithEngineer += timeDelta
			case "provider":
				effectiveness.TimeWithProvider += timeDelta
			case "automation":
				effectiveness.TimeWithAutomation += timeDelta
			}
		}

		// Update assignee stack based on event tags
		if event.Tags != nil {
			if resolved, exists := event.Tags["resolved"]; exists {
				resolvedLower := strings.ToLower(resolved)
				switch resolvedLower {
				case "false":
					// Push new unresolved ticket onto stack
					switch event.EventType {
					case history.ASSIGNED_TO_OPERATOR:
						assigneeStack = append(assigneeStack, "operator")
					case history.ASSIGNED_TO_ENGINEER:
						assigneeStack = append(assigneeStack, "engineer")
					case history.ASSIGNED_TO_PROVIDER:
						assigneeStack = append(assigneeStack, "provider")
					}
				case "true":
					// Pop most recent ticket from stack
					if len(assigneeStack) > 0 {
						assigneeStack = assigneeStack[:len(assigneeStack)-1]
					}
				}
			}
		}

		lastEventTime = event.OccurredAt
	}

	// Calculate final time from last event to exit
	if !lastEventTime.IsZero() && !effectiveness.ExitTime.IsZero() {
		timeDelta := effectiveness.ExitTime.Sub(lastEventTime)
		switch getCurrentAssignee() {
		case "operator":
			effectiveness.TimeWithOperator += timeDelta
		case "engineer":
			effectiveness.TimeWithEngineer += timeDelta
		case "provider":
			effectiveness.TimeWithProvider += timeDelta
		case "automation":
			effectiveness.TimeWithAutomation += timeDelta
		}
	}
}

// convertFailureMessageToCategory converts a validation message to a category
func convertFailureMessageToCategory(message string) string {
	// Handle special cases first
	if strings.Contains(strings.ToLower(message), "nvssvt") {
		return "nvssvt"
	}
	if strings.Contains(strings.ToLower(message), "wfrun") {
		return "wfrun"
	}

	// Extract first word after opening parenthesis
	if idx := strings.Index(message, "("); idx != -1 {
		afterParen := strings.TrimSpace(message[idx+1:])
		// Find the end of the first word (first delimiter or closing paren)
		endIdx := strings.IndexAny(afterParen, ", );|")
		if endIdx != -1 {
			firstWord := strings.TrimSpace(afterParen[:endIdx])
			if firstWord != "" {
				return firstWord
			}
		}
	}

	// If all else fails, return first N characters
	defaultMessageLength := 32
	if len(message) > defaultMessageLength {
		return message[:defaultMessageLength]
	}
	return message
}

// calculateProviderValidationMetrics calculates validation metrics based on event history
// It processes validation and assigned to provider events chronologically and increments counters in-place
func calculateProviderValidationMetrics(effectiveness *BreakFixEffectiveness, events []*history.NodeHistory) {
	// Sort events chronologically for validation processing
	sortedEvents := make([]*history.NodeHistory, len(events))
	copy(sortedEvents, events)
	sort.Slice(sortedEvents, func(i, j int) bool {
		return sortedEvents[i].OccurredAt.Before(sortedEvents[j].OccurredAt)
	})

	// Track state for first validation after provider assignment
	lastProviderAssignment := time.Time{}
	firstValidationAfterProvider := false

	for _, event := range sortedEvents {
		switch event.EventType {
		case history.ASSIGNED_TO_PROVIDER:
			// Record provider assignment time
			lastProviderAssignment = event.OccurredAt
			firstValidationAfterProvider = false

			// if the first assignment category is not set, set it to the category of the failure message
			if effectiveness.FirstAssignmentFailureAttribution == "" {
				// failure tag is the category of the failure message
				effectiveness.FirstAssignmentFailureAttribution = strings.ToLower(event.Tags["failure"])
				// if this is health check failure, set the health tag to the failure message
				if strings.Contains(strings.ToLower(event.Tags["failure"]), "health") {
					// convert failure message to category
					effectiveness.FirstAssignmentHealthcheckMessage = convertFailureMessageToCategory(event.Tags["failure_message"])
				}
			}

		case history.VALIDATION, history.REPAIR:
			// Skip events without status tags
			if event.Tags == nil || event.Tags["status"] == "" {
				continue
			}

			status := event.Tags["status"]

			// Skip START events as they don't represent actual validation results
			if status == "START" {
				continue
			}

			// Increment total validation counters
			switch status {
			case "PASS":
				effectiveness.ValidationPass++
			case "FAIL":
				effectiveness.ValidationFail++
			// by default consider it failure if not PASS
			default:
				effectiveness.ValidationFail++
			}

			// Set FirstValidationType only once per breakfix cycle (the very first validation)
			if effectiveness.FirstValidationType == "" {
				if validationType := event.Tags["validation_type"]; validationType != "" {
					effectiveness.FirstValidationType = validationType
				}
				// only tag the failures
				if status != "PASS" {

					if validationMessage := event.Tags["message"]; validationMessage != "" {
						// convert message to category
						validationMessage = convertFailureMessageToCategory(validationMessage)
						effectiveness.FirstValidationMessage = validationMessage
					}
					if validationRunbook := event.Tags["runbook"]; validationRunbook != "" {
						effectiveness.FirstValidationRunbook = validationRunbook
					}
				}
			}

			// Check if this is the first validation after provider assignment
			if !lastProviderAssignment.IsZero() && !firstValidationAfterProvider {
				// This is the first validation after provider assignment
				switch status {
				case "PASS":
					effectiveness.FirstValidationPass++
				case "FAIL":
					effectiveness.FirstValidationFail++
				default:
					effectiveness.FirstValidationFail++
				}
				firstValidationAfterProvider = true
			}
		}
	}
}

func calculateDrainToTriageDuration(enteredBreakfixTime time.Time, drainAtTimestamp string) time.Duration {
	if drainAtTimestamp == "" {
		return 0
	}
	drainAt, err := time.Parse(time.RFC3339, drainAtTimestamp)
	if err != nil || drainAt.IsZero() {
		return 0
	}

	// if the drain to triage duration is more than 12 hours, this node is not in a normal workflow handled by automation.
	// skip the recording of the metric by returning 0
	duration := enteredBreakfixTime.Sub(drainAt)
	if duration > time.Hour*12 || duration < 0 {
		return 0
	}

	return enteredBreakfixTime.Sub(drainAt)
}
