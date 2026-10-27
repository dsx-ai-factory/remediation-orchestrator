// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"go.temporal.io/sdk/temporal"
)

// getFailureDetailsArgs identifies the failure to look up.
type getFailureDetailsArgs struct {
	FailureID int64
}

// getFailureDetailsResult is the diagnostic shape returned by getFailureDetails.
// Field set matches what the per-failure classification agent's PROMPT reads
// today; the activity itself is a neutral single-row read and is safe to reuse
// from any caller that needs the same fields.
type getFailureDetailsResult struct {
	FailureID    int64
	ErrorMessage string
	TestName     string
	TestStep     *string
	Hostname     string
	SummaryID    int64
	CreatedAt    time.Time
}

// getFailureDetails reads a single failure by its ID. Idempotent by construction
// (pure read). NotFound and invalid-input return non-retryable application errors
// so callers can short-circuit rather than retry against data that won't appear.
func (sta *screentestActivities) getFailureDetails(ctx context.Context, args getFailureDetailsArgs) (*getFailureDetailsResult, error) {
	if args.FailureID <= 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("invalid failure_id: %d", args.FailureID),
			"InvalidArgument", nil)
	}
	row, err := sta.module.classificationStore.GetFailureDetails(ctx, args.FailureID)
	if err != nil {
		return nil, fmt.Errorf("get failure details for %d: %w", args.FailureID, err)
	}
	if row == nil {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("failure not found: id=%d", args.FailureID),
			"NotFound", nil)
	}
	sta.module.logger.InfoContext(ctx, "screentest.getFailureDetails",
		slog.Int64("failure_id", args.FailureID),
		slog.Int64("summary_id", row.SummaryID),
		slog.String("hostname", row.Hostname))
	return &getFailureDetailsResult{
		FailureID:    row.FailureID,
		ErrorMessage: row.ErrorMessage,
		TestName:     row.TestName,
		TestStep:     row.TestStep,
		Hostname:     row.Hostname,
		SummaryID:    row.SummaryID,
		CreatedAt:    row.CreatedAt,
	}, nil
}

// getSimilarPastFailuresArgs identifies the test_name to search.
type getSimilarPastFailuresArgs struct {
	TestName string
}

// getSimilarPastFailuresResult wraps the list of corrected past classifications.
// Wrapped (not bare slice) so the result has a place to grow without breaking
// the binding contract.
type getSimilarPastFailuresResult struct {
	Failures []pastFailureItem
}

// pastFailureItem is one row in getSimilarPastFailuresResult — the
// per-correction row-shape the per-failure classification agent's few-shot
// input reads.
type pastFailureItem struct {
	FailureID           int64
	ErrorMessageExcerpt string
	OperatorCategory    string
	CorrectedAt         time.Time
}

// getSimilarPastFailures returns operator-corrected classifications for the
// given test_name, ordered by corrected_at DESC. Empty test_name and no-match
// both return an empty slice — neither is an error.
func (sta *screentestActivities) getSimilarPastFailures(ctx context.Context, args getSimilarPastFailuresArgs) (*getSimilarPastFailuresResult, error) {
	rows, err := sta.module.classificationStore.GetSimilarPastFailures(ctx, args.TestName)
	if err != nil {
		return nil, fmt.Errorf("get similar past failures for %q: %w", args.TestName, err)
	}
	out := &getSimilarPastFailuresResult{Failures: make([]pastFailureItem, 0, len(rows))}
	for _, r := range rows {
		out.Failures = append(out.Failures, pastFailureItem{
			FailureID:           r.FailureID,
			ErrorMessageExcerpt: r.ErrorMessageExcerpt,
			OperatorCategory:    r.OperatorCategory,
			CorrectedAt:         r.CorrectedAt,
		})
	}
	chars := 0
	for _, f := range out.Failures {
		chars += len(f.ErrorMessageExcerpt) + len(f.OperatorCategory)
	}
	sta.module.metrics.recordAgentToolReturn("get_similar_past_failures", len(out.Failures), chars)
	sta.module.logger.InfoContext(ctx, "screentest.getSimilarPastFailures",
		slog.String("test_name", args.TestName),
		slog.Int("matches", len(out.Failures)))
	return out, nil
}

// getNodeFailureHistoryArgs identifies the hostname to look up and the
// lookback window the caller wants. LookbackDays is explicit (not defaulted
// inside the activity) so the policy choice is visible at the call site
// rather than buried in a Go constant.
type getNodeFailureHistoryArgs struct {
	Hostname     string
	LookbackDays int
}

// getNodeFailureHistoryResult is the per-node history bundle: breakfix counts
// from node_history plus recent screentest failures for the node.
type getNodeFailureHistoryResult struct {
	BreakfixCount  int64
	LastBreakfixAt *time.Time
	RecentFailures []recentFailureItem
}

// recentFailureItem is one row in getNodeFailureHistoryResult.RecentFailures —
// the per-failure row-shape the per-failure classification agent reads to
// reason over the node's recent-failure context.
type recentFailureItem struct {
	FailureID           int64
	TestName            string
	ErrorMessageExcerpt string
	CreatedAt           time.Time
	ClassificationState string
}

// getNodeFailureHistory returns the node's breakfix-event count, last breakfix
// timestamp, and recent screentest failures within the caller-supplied lookback
// window. Empty hostname or non-positive lookback is rejected at the activity
// boundary; unknown hostname returns the all-zero shape (not an error).
//
// NOTE: hostname is the only identifier currently available on
// screentest_run_results_nodes and node_history. Hostnames can be reused
// across hardware (notably on AWS), so historical lookups by hostname can
// over- or under-count when a name has been recycled. The proper fix is to
// thread datacenter_node_id through screentest schema + node_history.
// See the long-form note on
// FailureClassificationStore.GetNodeFailureHistory.
func (sta *screentestActivities) getNodeFailureHistory(ctx context.Context, args getNodeFailureHistoryArgs) (*getNodeFailureHistoryResult, error) {
	if args.Hostname == "" {
		return nil, temporal.NewNonRetryableApplicationError(
			"invalid hostname: empty",
			"InvalidArgument", nil)
	}
	if args.LookbackDays <= 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("invalid lookback_days: %d (must be > 0)", args.LookbackDays),
			"InvalidArgument", nil)
	}
	lookback := time.Duration(args.LookbackDays) * 24 * time.Hour
	bundle, err := sta.module.classificationStore.GetNodeFailureHistory(ctx, args.Hostname, lookback)
	if err != nil {
		return nil, fmt.Errorf("get node failure history for %q: %w", args.Hostname, err)
	}
	out := &getNodeFailureHistoryResult{
		BreakfixCount:  bundle.BreakfixCount,
		LastBreakfixAt: bundle.LastBreakfixAt,
		RecentFailures: make([]recentFailureItem, 0, len(bundle.RecentFailures)),
	}
	for _, r := range bundle.RecentFailures {
		out.RecentFailures = append(out.RecentFailures, recentFailureItem{
			FailureID:           r.FailureID,
			TestName:            r.TestName,
			ErrorMessageExcerpt: r.ErrorMessageExcerpt,
			CreatedAt:           r.CreatedAt,
			ClassificationState: r.ClassificationState,
		})
	}
	chars := 0
	for _, r := range out.RecentFailures {
		chars += len(r.TestName) + len(r.ErrorMessageExcerpt) + len(r.ClassificationState)
	}
	sta.module.metrics.recordAgentToolReturn("get_node_failure_history", len(out.RecentFailures), chars)
	sta.module.logger.InfoContext(ctx, "screentest.getNodeFailureHistory",
		slog.String("hostname", args.Hostname),
		slog.Int("lookback_days", args.LookbackDays),
		slog.Int64("breakfix_count", out.BreakfixCount),
		slog.Int("recent_failures", len(out.RecentFailures)))
	return out, nil
}

// markUnprocessedFailureTerminalArgs drives a regex_unmatched failure straight to
// a terminal state (agent_capped or budget_exhausted) without running the agent.
type markUnprocessedFailureTerminalArgs struct {
	FailureID int64
	State     string
}

type markUnprocessedFailureTerminalResult struct{}

// markUnprocessedFailureTerminal is the activity shim around
// FailureClassificationStore.MarkUnprocessedFailureTerminal.
func (sta *screentestActivities) markUnprocessedFailureTerminal(ctx context.Context, args markUnprocessedFailureTerminalArgs) (*markUnprocessedFailureTerminalResult, error) {
	if args.FailureID <= 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("invalid failure_id: %d", args.FailureID),
			"InvalidArgument", nil)
	}
	if err := sta.module.classificationStore.MarkUnprocessedFailureTerminal(ctx, args.FailureID, args.State); err != nil {
		return nil, err
	}
	return &markUnprocessedFailureTerminalResult{}, nil
}

// writeShadowClassificationArgs records the agent's shadow category and reasoning
// on a regex-won row for accuracy comparison against the regex winner.
type writeShadowClassificationArgs struct {
	FailureID int64
	Category  string
	Reasoning string
}

type writeShadowClassificationResult struct{}

// writeShadowClassification is the activity shim around
// FailureClassificationStore.WriteShadowClassification.
func (sta *screentestActivities) writeShadowClassification(ctx context.Context, args writeShadowClassificationArgs) (*writeShadowClassificationResult, error) {
	if args.FailureID <= 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("invalid failure_id: %d", args.FailureID),
			"InvalidArgument", nil)
	}
	if err := sta.module.classificationStore.WriteShadowClassification(ctx, args.FailureID, args.Category, args.Reasoning); err != nil {
		return nil, err
	}
	return &writeShadowClassificationResult{}, nil
}

// sumAgentClassificationTokensArgs identifies the summary to total token spend for.
type sumAgentClassificationTokensArgs struct {
	SummaryID int64
}

type sumAgentClassificationTokensResult struct {
	Total int64
}

// sumAgentClassificationTokens is the activity shim around
// FailureClassificationStore.SumAgentClassificationTokensForSummary.
func (sta *screentestActivities) sumAgentClassificationTokens(ctx context.Context, args sumAgentClassificationTokensArgs) (*sumAgentClassificationTokensResult, error) {
	if args.SummaryID <= 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("invalid summary_id: %d", args.SummaryID),
			"InvalidArgument", nil)
	}
	total, err := sta.module.classificationStore.SumAgentClassificationTokensForSummary(ctx, args.SummaryID)
	if err != nil {
		return nil, err
	}
	return &sumAgentClassificationTokensResult{Total: total}, nil
}

// getCanonicalCategoryArgs identifies the failure whose persisted category to read.
type getCanonicalCategoryArgs struct {
	FailureID int64
}

type getCanonicalCategoryResult struct {
	Category string
}

// getCanonicalCategory is the activity shim around
// FailureClassificationStore.GetCanonicalCategoryForFailure. Empty Category means
// no category has been persisted (the failure isn't classified).
func (sta *screentestActivities) getCanonicalCategory(ctx context.Context, args getCanonicalCategoryArgs) (*getCanonicalCategoryResult, error) {
	if args.FailureID <= 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("invalid failure_id: %d", args.FailureID),
			"InvalidArgument", nil)
	}
	category, err := sta.module.classificationStore.GetCanonicalCategoryForFailure(ctx, args.FailureID)
	if err != nil {
		return nil, err
	}
	return &getCanonicalCategoryResult{Category: category}, nil
}

// getFailuresByStateArgs selects the summary's failures in a given classification state.
type getFailuresByStateArgs struct {
	SummaryID int64
	State     string
}

// getFailuresByStateResult carries only the failure IDs, not the full rows —
// only the IDs are needed downstream, keeping the activity boundary small.
type getFailuresByStateResult struct {
	FailureIDs []int64
}

// getFailuresByState is the activity shim around
// FailureClassificationStore.GetFailuresByState. The store rejects an unknown
// state as a non-retryable InvalidArgument.
func (sta *screentestActivities) getFailuresByState(ctx context.Context, args getFailuresByStateArgs) (*getFailuresByStateResult, error) {
	if args.SummaryID <= 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("invalid summary_id: %d", args.SummaryID),
			"InvalidArgument", nil)
	}
	failures, err := sta.module.classificationStore.GetFailuresByState(ctx, args.SummaryID, args.State)
	if err != nil {
		return nil, err
	}
	out := &getFailuresByStateResult{FailureIDs: make([]int64, 0, len(failures))}
	for _, f := range failures {
		out.FailureIDs = append(out.FailureIDs, f.ID)
	}
	sta.module.logger.InfoContext(ctx, "screentest.getFailuresByState",
		slog.Int64("summary_id", args.SummaryID),
		slog.String("state", args.State),
		slog.Int("count", len(out.FailureIDs)))
	return out, nil
}
