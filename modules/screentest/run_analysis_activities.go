// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"time"

	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/topology"
)

// getClassifiedFailuresArgs identifies the summary to read.
type getClassifiedFailuresArgs struct {
	SummaryID int64
}

type classifiedFailureItem struct {
	FailureID              int64
	Hostname               string
	TestName               string
	ErrorMessageExcerpt    string
	ClassificationCategory *string
	OperatorCategory       *string
	// Category is the label the run-level rules act on. Derived rather than
	// stored so the precedence is testable instead of restated in the prompt.
	Category            string
	EvidenceBasis       string
	ClassifierSource    *string
	Confidence          *float64
	ClassificationState string
}

// toStarItem renders the failure as the agent script's get_classified_failures
// payload. Kept as a pure function so a test can assert the keys the script
// reads by name without standing up a workflow context.
func (f classifiedFailureItem) toStarItem() map[string]any {
	return map[string]any{
		"failure_id":              f.FailureID,
		"hostname":                f.Hostname,
		"test_name":               f.TestName,
		"error_message_excerpt":   f.ErrorMessageExcerpt,
		"category":                f.Category,
		"classification_category": ptrToString(f.ClassificationCategory),
		"operator_category":       ptrToString(f.OperatorCategory),
		"evidence_basis":          f.EvidenceBasis,
		"classifier_source":       ptrToString(f.ClassifierSource),
		"confidence":              ptrToFloat64(f.Confidence),
		"classification_state":    f.ClassificationState,
	}
}

type getClassifiedFailuresResult struct {
	Failures []classifiedFailureItem
	// Pending counts the summary's failures with no settled outcome yet
	// (regex_unmatched, agent_running, budget_exhausted) — the rows Failures
	// excludes. A retried analysis adds them back so its unclassified ratio
	// covers every failure.
	Pending int
}

// getClassifiedFailures returns every classification outcome on the summary
// the run-level analysis can act on, plus the count of failures still without
// one. Pure read. Empty summary (or summary with only pending failures)
// returns an empty list (no error). Invalid summaryID is rejected at the
// boundary as InvalidArgument NonRetryable so callers short-circuit rather
// than retry against data that won't appear.
func (sta *screentestActivities) getClassifiedFailures(ctx context.Context, args getClassifiedFailuresArgs) (*getClassifiedFailuresResult, error) {
	if args.SummaryID <= 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("invalid summary_id: %d", args.SummaryID),
			"InvalidArgument", nil)
	}
	rows, err := sta.module.runAnalysisStore.GetClassifiedFailures(ctx, args.SummaryID)
	if err != nil {
		return nil, err
	}
	out := &getClassifiedFailuresResult{Failures: make([]classifiedFailureItem, 0, len(rows))}
	for _, r := range rows {
		out.Failures = append(out.Failures, classifiedFailureItem{
			FailureID:              r.FailureID,
			Hostname:               r.Hostname,
			TestName:               r.TestName,
			ErrorMessageExcerpt:    r.ErrorMessageExcerpt,
			ClassificationCategory: r.ClassificationCategory,
			OperatorCategory:       r.OperatorCategory,
			Category:               effectiveCategory(r.ClassificationCategory, r.OperatorCategory),
			EvidenceBasis:          evidenceBasis(r.NormalizedReason, r.OperatorCategory),
			ClassifierSource:       r.ClassifierSource,
			Confidence:             r.Confidence,
			ClassificationState:    r.ClassificationState,
		})
	}
	chars := 0
	for _, f := range out.Failures {
		chars += len(f.Hostname) + len(f.TestName) + len(f.ErrorMessageExcerpt) + len(f.EvidenceBasis) + len(f.Category)
		if f.ClassificationCategory != nil {
			chars += len(*f.ClassificationCategory)
		}
		if f.OperatorCategory != nil {
			chars += len(*f.OperatorCategory)
		}
	}
	pending, err := sta.module.runAnalysisStore.CountPendingClassifications(ctx, args.SummaryID)
	if err != nil {
		return nil, err
	}
	out.Pending = pending
	sta.module.metrics.recordAgentToolReturn("get_classified_failures", len(out.Failures), chars)
	sta.module.logger.InfoContext(ctx, "screentest.getClassifiedFailures",
		slog.Int64("summary_id", args.SummaryID),
		slog.Int("count", len(out.Failures)),
		slog.Int("pending", pending))
	return out, nil
}

// getTopologyContextArgs identifies the summary to map to a domain-level
// topology view.
type getTopologyContextArgs struct {
	SummaryID int64
}

// domainTopologyItem surfaces FailedHostnames + TotalHostnames per domain
// so the PROMPT can compute "X of Y nodes failed on domain D" without a
// second activity call.
type domainTopologyItem struct {
	DomainID        string
	FailedHostnames []string
	TotalHostnames  int
}

// MultiDomain is derivable from len(Domains)>1 but surfaced explicitly so the
// PROMPT can branch without computing len.
type getTopologyContextResult struct {
	Domains     []domainTopologyItem
	MultiDomain bool
}

// getTopologyContext returns the domain-level grouping of failed hostnames
// for the summary's run. Pure read (DB + TopologyProvider.GetDomainName).
//
// Soft-hint: pattern unconfigured → empty domain list (no error); per-host
// pattern miss → drop the host silently and surface the rest. Domains
// sorted DESC by len(FailedHostnames), ties broken ASC by DomainID;
// FailedHostnames sorted ASC. Pinned for Temporal replay determinism.
func (sta *screentestActivities) getTopologyContext(ctx context.Context, args getTopologyContextArgs) (*getTopologyContextResult, error) {
	if args.SummaryID <= 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("invalid summary_id: %d", args.SummaryID),
			"InvalidArgument", nil)
	}
	allHosts, err := sta.module.runAnalysisStore.GetHostnamesForSummary(ctx, args.SummaryID)
	if err != nil {
		return nil, err
	}
	failedHosts, err := sta.module.runAnalysisStore.GetFailedHostnamesForSummary(ctx, args.SummaryID)
	if err != nil {
		return nil, err
	}

	empty := &getTopologyContextResult{Domains: []domainTopologyItem{}, MultiDomain: false}

	// Probe once: ErrRackNamingNotConfigured is hostname-independent, so one
	// call separates "cannot group at all" from per-hostname misses, which
	// the loops below handle.
	if len(allHosts) > 0 {
		if _, probeErr := sta.module.topologyProvider.GetDomainName(ctx, allHosts[0]); errors.Is(probeErr, topology.ErrRackNamingNotConfigured) {
			sta.module.logger.InfoContext(ctx,
				"screentest.getTopologyContext: rack naming pattern not configured; returning empty topology",
				slog.Int64("summary_id", args.SummaryID))
			return empty, nil
		}
	}

	type domainBucket struct {
		failed []string
		total  int
	}
	domains := map[string]*domainBucket{}
	for _, h := range allHosts {
		domain, err := sta.module.topologyProvider.GetDomainName(ctx, h)
		if err != nil {
			// Skip only a miss; a provider failure must fail the activity,
			// or an outage returns empty results Temporal never retries.
			if !errors.Is(err, topology.ErrNoDomainForHostname) {
				return nil, fmt.Errorf("failed to resolve domain for %s: %w", h, err)
			}
			sta.module.logger.DebugContext(ctx,
				"screentest.getTopologyContext: hostname did not map to a domain",
				slog.String("hostname", h), slog.String("err", err.Error()))
			continue
		}
		b, ok := domains[domain]
		if !ok {
			b = &domainBucket{}
			domains[domain] = b
		}
		b.total++
	}
	for _, h := range failedHosts {
		domain, err := sta.module.topologyProvider.GetDomainName(ctx, h)
		if err != nil {
			if !errors.Is(err, topology.ErrNoDomainForHostname) {
				return nil, fmt.Errorf("failed to resolve domain for %s: %w", h, err)
			}
			continue
		}
		b, ok := domains[domain]
		if !ok {
			b = &domainBucket{}
			domains[domain] = b
		}
		b.failed = append(b.failed, h)
	}

	// Normalize: TotalHostnames must be >= len(FailedHostnames) per domain.
	// Defends against the data-inconsistency case where a hostname appears
	// in screentest_run_results_nodes (failedHosts source) but not in
	// screentest_history (allHosts source). Without this, an orphan
	// failed host produces TotalHostnames=0 with non-empty FailedHostnames —
	// "X of 0 failed" — which is logically contradictory and would mislead
	// the run-level analysis PROMPT. The normalization sets total to the
	// minimum consistent value: the failed-host count itself.
	inconsistentDomainCount := 0
	for _, b := range domains {
		if b.total < len(b.failed) {
			b.total = len(b.failed)
			inconsistentDomainCount++
		}
	}
	if inconsistentDomainCount > 0 {
		sta.module.logger.DebugContext(ctx,
			"screentest.getTopologyContext: data inconsistency between screentest_run_results_nodes and screentest_history; failed host(s) absent from run participants",
			slog.Int64("summary_id", args.SummaryID),
			slog.Int("inconsistent_domains", inconsistentDomainCount))
	}

	out := &getTopologyContextResult{Domains: make([]domainTopologyItem, 0, len(domains))}
	for domain, b := range domains {
		if len(b.failed) == 0 {
			continue
		}
		sort.Strings(b.failed)
		out.Domains = append(out.Domains, domainTopologyItem{
			DomainID:        domain,
			FailedHostnames: b.failed,
			TotalHostnames:  b.total,
		})
	}
	sort.Slice(out.Domains, func(i, j int) bool {
		if len(out.Domains[i].FailedHostnames) != len(out.Domains[j].FailedHostnames) {
			return len(out.Domains[i].FailedHostnames) > len(out.Domains[j].FailedHostnames)
		}
		return out.Domains[i].DomainID < out.Domains[j].DomainID
	})
	out.MultiDomain = len(out.Domains) > 1
	sta.module.logger.InfoContext(ctx, "screentest.getTopologyContext",
		slog.Int64("summary_id", args.SummaryID),
		slog.Int("domain_count", len(out.Domains)),
		slog.Bool("multi_domain", out.MultiDomain))
	return out, nil
}

type getNodeFailureHistoryBySummaryArgs struct {
	SummaryID int64
}

// LastBreakfixAt is *time.Time because node_history can have no events
// for a host; the Starlark binding collapses nil via ptrToTime.
type hostNodeHistoryItem struct {
	Hostname       string
	BreakfixCount  int64
	LastBreakfixAt *time.Time
	RecentFailures []recentFailureItem
	// RecentFailureCount exceeds len(RecentFailures) for a host whose window
	// holds more than the read returns, which is how a host that fails far
	// more than its peers stays distinguishable from one at the cap.
	RecentFailureCount int64
}

type getNodeFailureHistoryBySummaryResult struct {
	Nodes []hostNodeHistoryItem
}

// getNodeFailureHistoryBySummary fans the per-host history bundle across
// every hostname in the summary's run. Pure read. Lookback is 30 days
// inside the store; the binding doesn't take a window param — callers
// needing a different window call the per-hostname get_node_failure_history.
func (sta *screentestActivities) getNodeFailureHistoryBySummary(ctx context.Context, args getNodeFailureHistoryBySummaryArgs) (*getNodeFailureHistoryBySummaryResult, error) {
	if args.SummaryID <= 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("invalid summary_id: %d", args.SummaryID),
			"InvalidArgument", nil)
	}
	rows, err := sta.module.runAnalysisStore.GetNodeFailureHistoryBySummary(ctx, args.SummaryID)
	if err != nil {
		return nil, err
	}
	out := &getNodeFailureHistoryBySummaryResult{Nodes: make([]hostNodeHistoryItem, 0, len(rows))}
	for _, b := range rows {
		recent := make([]recentFailureItem, 0, len(b.History.RecentFailures))
		for _, r := range b.History.RecentFailures {
			recent = append(recent, recentFailureItem{
				FailureID:           r.FailureID,
				TestName:            r.TestName,
				ErrorMessageExcerpt: r.ErrorMessageExcerpt,
				CreatedAt:           r.CreatedAt,
				ClassificationState: r.ClassificationState,
			})
		}
		out.Nodes = append(out.Nodes, hostNodeHistoryItem{
			Hostname:           b.Hostname,
			BreakfixCount:      b.History.BreakfixCount,
			LastBreakfixAt:     b.History.LastBreakfixAt,
			RecentFailures:     recent,
			RecentFailureCount: b.History.RecentFailureCount,
		})
	}
	rowCount, chars := 0, 0
	for _, n := range out.Nodes {
		rowCount += len(n.RecentFailures)
		for _, f := range n.RecentFailures {
			chars += len(f.ErrorMessageExcerpt) + len(f.TestName)
		}
	}
	sta.module.metrics.recordAgentToolReturn("get_node_failure_history_by_summary", rowCount, chars)
	sta.module.logger.InfoContext(ctx, "screentest.getNodeFailureHistoryBySummary",
		slog.Int64("summary_id", args.SummaryID),
		slog.Int("node_count", len(out.Nodes)))
	return out, nil
}

type upsertRunAnalysisResult struct{}

// upsertRunAnalysis is the activity shim around RunAnalysisStore.UpsertRunAnalysis.
// The store validates summary_id, status, and recommendation (NonRetryable on bad
// input), so the shim only delegates and propagates the store error unchanged.
func (sta *screentestActivities) upsertRunAnalysis(ctx context.Context, args UpsertRunAnalysisArgs) (*upsertRunAnalysisResult, error) {
	if err := sta.module.runAnalysisStore.UpsertRunAnalysis(ctx, args); err != nil {
		return nil, err
	}
	return &upsertRunAnalysisResult{}, nil
}

type writeRunRecommendationMetricsResult struct{}

// writeRunRecommendationMetrics is the activity shim around
// FailureClassificationStore.WriteRunRecommendationMetrics — the run-level
// (step='agent_recommendation') sibling of writeAgentClassificationMetrics.
func (sta *screentestActivities) writeRunRecommendationMetrics(ctx context.Context, args WriteAgentClassificationMetricsArgs) (*writeRunRecommendationMetricsResult, error) {
	if args.SummaryID <= 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("invalid summary_id: %d", args.SummaryID), "InvalidArgument", nil)
	}
	if err := sta.module.classificationStore.WriteRunRecommendationMetrics(ctx, args); err != nil {
		return nil, err
	}
	return &writeRunRecommendationMetricsResult{}, nil
}
