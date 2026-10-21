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
	"fmt"
	"slices"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
)

type RouteClass string

const (
	RouteClassOperator   RouteClass = "operator"
	RouteClassProvider   RouteClass = "provider"
	RouteClassAutomation RouteClass = "automation"
	RouteClassQuarantine RouteClass = "quarantine"
)

var AllRouteClasses = []RouteClass{
	RouteClassOperator,
	RouteClassProvider,
	RouteClassAutomation,
	RouteClassQuarantine,
}

type RouteResult string

const (
	RouteResultCorrectly   RouteResult = "correctly"
	RouteResultIncorrectly RouteResult = "incorrectly"
)

var AllRouteResults = []RouteResult{
	RouteResultCorrectly,
	RouteResultIncorrectly,
}

type NodeRoutedSummary struct {
	ClusterID string `json:"cluster_id"`

	// nodes routed gauges. Gauge reports total number of routed record in current query window.
	RoutedCount     int64 `json:"routed_count"`      // number of routed records that sent nodes to Operator, Provider or Production
	ErrorCount      int64 `json:"error_count"`       // number of routed records that sent nodes to Engineer or Agent
	NoDecisionCount int64 `json:"no_decision_count"` // number of routed records that no decision was made by automation more than X hours

	// nodes routed counters. Counter only increments for new records that occurred after the last reported time.
	CounterRouted     int64 `json:"counter_routed"`      // number of new routed records that occurred after the last reported time
	CounterError      int64 `json:"counter_error"`       // number of new error records that occurred after the last reported time
	CounterNoDecision int64 `json:"counter_no_decision"` // number of new no decision records that occurred after the last reported time

	// record the routed results for each decision point. key is the hostname:breakfix_id, value is the routed records for the decision point for the node.
	RoutedRecords map[string][]*RoutedRecord `json:"routed_records"`

	// query time range in UTC
	StartTime time.Time `json:"start_time"`
	EndTime   time.Time `json:"end_time"`
}

type RoutedRecord struct {
	HistoryEventID int         `json:"history_event_id"`
	RouteClass     RouteClass  `json:"route_class"`
	RoutedResult   RouteResult `json:"routed_result"`
	Comment        string      `json:"comment"`
	OccurredAt     time.Time   `json:"occurred_at"`
}

// calculateNodeRoutedRecords calculates the node routed records based on the node history events and automation decisions.
func (mod *Module) calculateNodeRoutedRecords(ctx context.Context, from time.Time, to time.Time, lastReportedAt time.Time) (*NodeRoutedSummary, error) {
	allEvents := []*history.NodeHistory{}
	offset := 0
	limit := 2000

	for {
		total, events, err := mod.historyModule.Query(ctx, history.QueryConditions{
			FromTime:  from,
			ToTime:    to,
			Limit:     limit,
			Offset:    offset,
			SortBy:    "occurred_at",
			SortOrder: "asc",
		})
		if err != nil {
			return nil, err
		}

		allEvents = append(allEvents, events...)

		// If we got fewer records than the limit or got all the records, we've reached the end
		if len(events) < limit || len(allEvents) >= total {
			break
		}

		offset += limit
	}

	if len(allEvents) == 0 {
		return &NodeRoutedSummary{}, nil
	}

	nodeBreakfixHistory := map[int][]*history.NodeHistory{}

	// First pass: create a map of nodes and their breakfix events
	// Use breakfix_id as key because a node may enter breakfix multiple times.
	for _, event := range allEvents {
		if event.BreakfixID > 0 {
			nodeBreakfixHistory[event.BreakfixID] = append(nodeBreakfixHistory[event.BreakfixID], event)
		}
	}

	nodeRoutedSummary := &NodeRoutedSummary{
		ClusterID:     allEvents[0].ClusterID,
		RoutedRecords: make(map[string][]*RoutedRecord),
		StartTime:     from.UTC(),
		EndTime:       to.UTC(),
	}

	// Second pass: Compute the node routed records for each node.
	for breakfixID, events := range nodeBreakfixHistory {
		err := mod.computeRoutedDecisions(breakfixID, events, nodeRoutedSummary, lastReportedAt)
		if err != nil {
			mod.logger.Error("failed to compute routed decisions for node", "node", events[0].Hostname, "error", err)
		}
	}

	return nodeRoutedSummary, nil
}

// routingDecision is one classified outcome from walkRoutingDecisions.
type routingDecision struct {
	// Category is one of OutcomeRouted, OutcomeError, OutcomeNoDecision.
	Category string
	// OccurredAt is the terminate event's timestamp for Routed/Error and
	// `endTime` (the query window end) for NoDecision.
	OccurredAt time.Time
	// Event references the original events slice — the terminate event for
	// Routed/Error and the unmatched initial event for NoDecision.
	Event *history.NodeHistory
	// EventIndex is Event's position in the input slice for Routed/Error
	// (used by callers that walk subsequent events, e.g. getRoutedRecord).
	// -1 for NoDecision, where Event is the initial and no terminate exists.
	EventIndex int
}

// walkRoutingDecisions applies the routing state machine to one breakfix's
// events and returns every classified decision point — routed, error, and
// no_decision — in occurrence order. This is the single implementation of
// the state machine; computeRoutedDecisions, DetectAllOutcomes, and
// DetectFailureOutcomes all derive from it so an edge-case fix here lands
// everywhere.
//
// Rules (same as the original computeRoutedDecisions):
//   - A decision point requires both an initial event and a terminate event
//     within `cfg.TimeoutHours` of each other.
//   - Terminate after terminate: report the current terminate's decision.
//   - Initial with no terminate within timeout: emit NoDecision once
//     `endTime - initial.OccurredAt` exceeds the timeout.
//   - Stray terminate (no initial in scope) is ignored.
func walkRoutingDecisions(events []*history.NodeHistory, cfg NodeRoutedConfig, endTime time.Time) []routingDecision {
	var decisions []routingDecision
	var initialEvent, terminateEvent *history.NodeHistory
	timeout := time.Duration(cfg.TimeoutHours) * time.Hour

	for index, event := range events {
		if slices.Contains(cfg.InitialEvents, event.EventType) {
			initialEvent = event
			continue
		}
		if IsTerminateEvent(event, cfg) {
			terminateEvent = event
		}
		if terminateEvent == nil {
			continue
		}
		if initialEvent == nil || terminateEvent.OccurredAt.Sub(initialEvent.OccurredAt) > timeout {
			// No initial in scope or initial timed out — treat the current
			// event as a fresh initial and keep scanning.
			initialEvent = event
			terminateEvent = nil
			continue
		}

		category := OutcomeRouted
		if terminateEvent.EventType == history.ASSIGNED_TO_ENGINEER {
			category = OutcomeError
		}
		decisions = append(decisions, routingDecision{
			Category:   category,
			OccurredAt: terminateEvent.OccurredAt.UTC(),
			Event:      terminateEvent,
			EventIndex: index,
		})

		initialEvent = terminateEvent
		terminateEvent = nil
	}

	if initialEvent != nil && terminateEvent == nil && !IsTerminateEvent(initialEvent, cfg) {
		if endTime.Sub(initialEvent.OccurredAt.UTC()) > timeout {
			decisions = append(decisions, routingDecision{
				Category:   OutcomeNoDecision,
				OccurredAt: endTime,
				Event:      initialEvent,
				EventIndex: -1,
			})
		}
	}
	return decisions
}

// computeRoutedDecisions computes the routed decisions for a node and returns the routed records.
func (mod *Module) computeRoutedDecisions(breakfixID int, events []*history.NodeHistory, nodeRoutedSummary *NodeRoutedSummary, lastReportedAt time.Time) error {
	timeout := time.Duration(mod.cfg.NodeRoutedConfig.TimeoutHours) * time.Hour
	decisions := walkRoutingDecisions(events, mod.cfg.NodeRoutedConfig, nodeRoutedSummary.EndTime)

	routedRecords := []*RoutedRecord{}
	for _, d := range decisions {
		switch d.Category {
		case OutcomeRouted, OutcomeError:
			if d.Category == OutcomeError {
				nodeRoutedSummary.ErrorCount++
			} else {
				nodeRoutedSummary.RoutedCount++
			}
			if lastReportedAt.IsZero() || d.OccurredAt.After(lastReportedAt) {
				if d.Category == OutcomeError {
					nodeRoutedSummary.CounterError++
				} else {
					nodeRoutedSummary.CounterRouted++
				}
			}
			routedRecords = append(routedRecords, mod.getRoutedRecord(events, d.EventIndex))
		case OutcomeNoDecision:
			nodeRoutedSummary.NoDecisionCount++
			timeoutFiredAt := d.Event.OccurredAt.Add(timeout)
			if lastReportedAt.IsZero() || timeoutFiredAt.After(lastReportedAt) {
				routedRecords = append(routedRecords, &RoutedRecord{
					HistoryEventID: d.Event.ID,
					RouteClass:     RouteClassAutomation,
					RoutedResult:   RouteResultIncorrectly,
					Comment:        "No terminate event detected within the timeout window",
					OccurredAt:     d.OccurredAt,
				})
				nodeRoutedSummary.CounterNoDecision++
			}
		}
	}

	if len(routedRecords) > 0 {
		key := fmt.Sprintf("%s:%d", events[0].Hostname, breakfixID)
		nodeRoutedSummary.RoutedRecords[key] = routedRecords
	}
	return nil
}

// getRoutedRecord checks if the routed path is correct based on the queued events.
func (mod *Module) getRoutedRecord(events []*history.NodeHistory, terminateEventIndex int) *RoutedRecord {
	if len(events) == 0 {
		return nil
	}
	terminatedEvent := events[terminateEventIndex]
	switch terminatedEvent.EventType {
	case history.ASSIGNED_TO_ENGINEER:
		return &RoutedRecord{
			HistoryEventID: terminatedEvent.ID,
			RouteClass:     RouteClassAutomation,
			RoutedResult:   RouteResultIncorrectly,
			Comment:        "Automation failed",
			OccurredAt:     terminatedEvent.OccurredAt.UTC(),
		}
	case history.ASSIGNED_TO_PROVIDER:
		decisionResult, comment := determineDecisionCorrectness(events, terminateEventIndex, RouteClassProvider, mod.cfg.NodeRoutedConfig)
		return &RoutedRecord{
			HistoryEventID: terminatedEvent.ID,
			RouteClass:     RouteClassProvider,
			RoutedResult:   decisionResult,
			Comment:        comment,
			OccurredAt:     terminatedEvent.OccurredAt.UTC(),
		}
	case history.ASSIGNED_TO_OPERATOR:
		decisionResult, comment := determineDecisionCorrectness(events, terminateEventIndex, RouteClassOperator, mod.cfg.NodeRoutedConfig)
		return &RoutedRecord{
			HistoryEventID: terminatedEvent.ID,
			RouteClass:     RouteClassOperator,
			RoutedResult:   decisionResult,
			Comment:        comment,
			OccurredAt:     terminatedEvent.OccurredAt.UTC(),
		}
	case history.QUARANTINE:
		decisionResult, comment := determineDecisionCorrectness(events, terminateEventIndex, RouteClassQuarantine, mod.cfg.NodeRoutedConfig)
		return &RoutedRecord{
			HistoryEventID: terminatedEvent.ID,
			RouteClass:     RouteClassQuarantine,
			RoutedResult:   decisionResult,
			Comment:        comment,
			OccurredAt:     terminatedEvent.OccurredAt.UTC(),
		}
	case history.EXITED_BREAKFIX:
		return &RoutedRecord{
			HistoryEventID: terminatedEvent.ID,
			RouteClass:     RouteClassAutomation,
			RoutedResult:   RouteResultCorrectly,
			Comment:        "Exited breakfix correctly",
			OccurredAt:     terminatedEvent.OccurredAt.UTC(),
		}
	default:
		return &RoutedRecord{
			HistoryEventID: terminatedEvent.ID,
			RouteClass:     RouteClassAutomation,
			RoutedResult:   RouteResultIncorrectly,
			Comment:        "Unexpected event type: " + terminatedEvent.EventType,
			OccurredAt:     terminatedEvent.OccurredAt.UTC(),
		}
	}
}

type RouteClassDecision struct {
	EventType    string
	Optional     bool
	MaximumCount int
	RequiredTags map[string]string
}

// routeClassDecisionMap defines the valid next terminate events for each route class.
// A routing decision is considered correct if the next terminate event is in this list.
// Any other terminate event (e.g., ASSIGNED_TO_ENGINEER) indicates a routing incorrectly.
var routeClassDecisionMap = map[RouteClass][]string{
	RouteClassOperator: {
		history.EXITED_BREAKFIX,      // node fixed by operator
		history.ASSIGNED_TO_PROVIDER, // escalated to provider for further troubleshooting
		history.ASSIGNED_TO_OPERATOR, // node is not fixed by operator, automation triaged again and routed the node back to operator
	},
	RouteClassProvider: {
		history.EXITED_BREAKFIX,      // node fixed by provider
		history.ASSIGNED_TO_OPERATOR, // returned to operator (e.g., needs more info)
	},
	RouteClassQuarantine: {
		history.EXITED_BREAKFIX,      // problem resolved during quarantine
		history.ASSIGNED_TO_OPERATOR, // escalated to operator after quarantine
		history.ASSIGNED_TO_PROVIDER, // escalated to provider after quarantine
		history.QUARANTINE,           // re-quarantined after further triage
	},
}

// determineDecisionCorrectness determines the correctness of the decision for a given route class and the events.
func determineDecisionCorrectness(events []*history.NodeHistory, index int, routeClass RouteClass, cfg NodeRoutedConfig) (RouteResult, string) {
	// find the next terminate event
	nextTerminateEventIndex := -1
	for i := index + 1; i < len(events); i++ {
		if IsTerminateEvent(events[i], cfg) {
			nextTerminateEventIndex = i
			break
		}
	}

	if nextTerminateEventIndex == -1 {
		// When there is no next terminate event, the ticket is still open. Treat operator/provider assignments and quarantine as correct routing decisions.
		if routeClass == RouteClassQuarantine {
			return RouteResultCorrectly, "Node held in quarantine"
		}
		if routeClass == RouteClassOperator || routeClass == RouteClassProvider {
			return RouteResultCorrectly, fmt.Sprintf("Waiting for %s to fix the node", routeClass)
		}
		return RouteResultIncorrectly, "No next terminate event found"
	}

	// check if the decision path is valid
	decisionPath := routeClassDecisionMap[routeClass]
	if slices.Contains(decisionPath, string(events[nextTerminateEventIndex].EventType)) {
		return RouteResultCorrectly, fmt.Sprintf("Routed to %s correctly", routeClass)
	}
	return RouteResultIncorrectly, fmt.Sprintf("Routed to %s incorrectly", routeClass)
}

// Outcome category values returned by walkRoutingDecisions / DetectAllOutcomes
// / DetectFailureOutcomes.
const (
	OutcomeRouted     = "routed"
	OutcomeError      = "error"
	OutcomeNoDecision = "no_decision"
)

// Outcome is one classified decision point produced by DetectAllOutcomes
// / DetectFailureOutcomes. Category is one of OutcomeRouted,
// OutcomeError, or OutcomeNoDecision.
type Outcome struct {
	Category   string
	OccurredAt time.Time
}

// DetectAllOutcomes returns every classified routing decision point for a
// single breakfix's events — routed, error, and no_decision — in occurrence
// order. Thin wrapper around walkRoutingDecisions; see that function for the
// state-machine rules.
func DetectAllOutcomes(events []*history.NodeHistory, cfg NodeRoutedConfig, endTime time.Time) []Outcome {
	decisions := walkRoutingDecisions(events, cfg, endTime)
	results := make([]Outcome, len(decisions))
	for i, d := range decisions {
		results[i] = Outcome{Category: d.Category, OccurredAt: d.OccurredAt}
	}
	return results
}

// DetectFailureOutcomes returns the failure outcomes (error, no_decision)
// from one breakfix's events. Public for the nodeaudit module; insights uses
// DetectAllOutcomes / walkRoutingDecisions directly.
func DetectFailureOutcomes(events []*history.NodeHistory, cfg NodeRoutedConfig, endTime time.Time) []Outcome {
	var results []Outcome
	for _, d := range walkRoutingDecisions(events, cfg, endTime) {
		if d.Category == OutcomeRouted {
			continue
		}
		results = append(results, Outcome{
			Category:   d.Category,
			OccurredAt: d.OccurredAt,
		})
	}
	return results
}

// NodeRoutedBucket aggregates routing outcomes whose OccurredAt fell into a
// fixed-width time bucket starting at BucketStart.
type NodeRoutedBucket struct {
	BucketStart     time.Time `json:"bucket_start"`
	RoutedCount     int64     `json:"routed_count"`
	ErrorCount      int64     `json:"error_count"`
	NoDecisionCount int64     `json:"no_decision_count"`
}

// calculateNodeRoutedTimeSeries walks the same history events as
// calculateNodeRoutedRecords and assigns each outcome to a fixed-width bucket.
// Buckets are emitted for the full [from, to) range; empty buckets surface
// as zero-count entries so the caller can choose how to render gaps.
//
// TODO(scale): this loads every routing-related history event in [from, to)
// into memory before bucketing.
//
// Reference point (measured): one prod cluster reported ~102K events over
// 30 days, which at ~500B/NodeHistory works out to ~51 MB allocated per
// dashboard render and ~52 sequential DB roundtrips at limit=2000. Tolerable
// but not free. Cost scales linearly with cluster size and event rate.
//
// The cliff is around 5–10× this cluster's volume: a 5000-node cluster with
// the same per-node event rate would land near ~730K events / ~365 MB / ~365
// roundtrips, which is where page-load latency stops being acceptable.
//
// Fix when needed is non-trivial: the routing logic is a per-breakfix state
// machine (initial→terminate pairing with a timeout window), not a self-join,
// so the SQL would require window functions (~80–100 lines) and would have
// to be kept behavior-equivalent with computeRoutedDecisions, which shares
// the same walkRoutingDecisions state machine. Bucket sizes in
// chartRangeSpecs are aligned to hour boundaries so the eventual
// date_trunc('hour', occurred_at) GROUP BY has a clean boundary.
func (mod *Module) calculateNodeRoutedTimeSeries(
	ctx context.Context,
	from time.Time,
	to time.Time,
	bucketSize time.Duration,
) ([]NodeRoutedBucket, error) {
	if bucketSize <= 0 {
		return nil, fmt.Errorf("bucketSize must be positive, got %v", bucketSize)
	}

	allEvents := []*history.NodeHistory{}
	offset := 0
	limit := 2000
	for {
		total, events, err := mod.historyModule.Query(ctx, history.QueryConditions{
			FromTime:  from,
			ToTime:    to,
			Limit:     limit,
			Offset:    offset,
			SortBy:    "occurred_at",
			SortOrder: "asc",
		})
		if err != nil {
			return nil, err
		}
		allEvents = append(allEvents, events...)
		if len(events) < limit || len(allEvents) >= total {
			break
		}
		offset += limit
	}

	bucketStart := from.UTC().Truncate(bucketSize)
	endUTC := to.UTC()
	buckets := []NodeRoutedBucket{}
	for t := bucketStart; t.Before(endUTC); t = t.Add(bucketSize) {
		buckets = append(buckets, NodeRoutedBucket{BucketStart: t})
	}
	if len(buckets) == 0 {
		return buckets, nil
	}

	nodeBreakfixHistory := map[int][]*history.NodeHistory{}
	for _, event := range allEvents {
		if event.BreakfixID > 0 {
			nodeBreakfixHistory[event.BreakfixID] = append(nodeBreakfixHistory[event.BreakfixID], event)
		}
	}

	for _, events := range nodeBreakfixHistory {
		for _, outcome := range DetectAllOutcomes(events, mod.cfg.NodeRoutedConfig, to) {
			idx := int(outcome.OccurredAt.Sub(bucketStart) / bucketSize)
			if idx < 0 || idx >= len(buckets) {
				continue
			}
			switch outcome.Category {
			case OutcomeRouted:
				buckets[idx].RoutedCount++
			case OutcomeError:
				buckets[idx].ErrorCount++
			case OutcomeNoDecision:
				buckets[idx].NoDecisionCount++
			}
		}
	}
	return buckets, nil
}

// IsTerminateEvent checks if the event is a terminate event.
// Rules:
// - must be a terminate event type
// - must not be a closed ticket
// - must not be a resolved ticket
func IsTerminateEvent(event *history.NodeHistory, cfg NodeRoutedConfig) bool {
	if slices.Contains(cfg.TerminateEvents, event.EventType) {
		if status, ok := event.Tags["status"]; ok && status == "CLOSED" {
			return false
		}
		if resolved, ok := event.Tags["resolved"]; ok && resolved == "true" {
			return false
		}
		return true
	}
	return false
}
