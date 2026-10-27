// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Agent-classification observation metrics: the sizes of the tool returns the
// agent reads and the per-summary fan-out outcomes. Kept apart from the
// per-failure classification metrics in screentest_metrics.go since they form a
// distinct observability subset and the instruments register together.
const (
	// MetricAgentToolReturnRows records the row count of each list-returning
	// tool the classification agent reads, labelled by tool_name. Feeds the
	// shadow-window analysis that decides whether the uncapped tool returns
	// need a Starlark-layer cap.
	MetricAgentToolReturnRows = "maestro_screentest_agent_tool_return_rows"

	// MetricAgentToolReturnChars records the character size of each
	// list-returning tool return, a token proxy for the same
	// shadow-window analysis.
	MetricAgentToolReturnChars = "maestro_screentest_agent_tool_return_chars"

	// MetricAgentClassificationFanOutOutcome counts per-summary fan-out
	// outcomes, labelled by outcome (classified / errored / capped /
	// budget_exhausted / shadow_classified / shadow_errored). Run-level
	// observability for the fan-out workflow without a per-run DB row.
	MetricAgentClassificationFanOutOutcome = "maestro_screentest_agent_classification_fanout_outcome"

	// MetricRunAnalysisDispatch counts dispatches by outcome. Bounded labels only — no per-summary ids.
	MetricRunAnalysisDispatch = "maestro_screentest_run_analysis_dispatch"

	runAnalysisDispatchSucceeded      = "dispatch_succeeded"
	runAnalysisDispatchAlreadyRunning = "already_running"
	runAnalysisDispatchFailed         = "dispatch_failed"
	runAnalysisDispatchSkippedPassing = "skipped_passing"

	// Run-level recommendation agent (step=agent_recommendation) cost
	// instruments — the OTEL siblings of the per-failure
	// agent_classification_* histograms, for the run-level agent that picks
	// RETEST / ESCALATE_HARDWARE / HOLD_FOR_INVESTIGATION.
	MetricAgentRecommendationDurationSeconds = "maestro_screentest_agent_recommendation_duration_seconds"
	MetricAgentRecommendationIterations      = "maestro_screentest_agent_recommendation_iterations"
	MetricAgentRecommendationTokensInput     = "maestro_screentest_agent_recommendation_tokens_input"
	MetricAgentRecommendationTokensOutput    = "maestro_screentest_agent_recommendation_tokens_output"
)

// registerAgentObservationMetrics builds the tool-return histograms and the
// fan-out outcome counter onto m, split out of initMetrics so the instruments
// live next to the methods that record them.
func (m *ScreenTestMetrics) registerAgentObservationMetrics(meter metric.Meter) error {
	var err error
	// Buckets span the expected tool-return size distribution. Rows: a handful
	// of corrections / recent failures up to a few hundred under high
	// per-test_name or per-host cardinality. Chars: a 500-char excerpt per row
	// puts realistic returns in the low-thousands, with headroom to 100k before
	// any prompt-budget concern.
	m.agentToolReturnRowsHistogram, err = meter.Int64Histogram(
		MetricAgentToolReturnRows,
		metric.WithDescription("Row count of a list-returning tool read by the classification agent, labelled by tool_name"),
		metric.WithUnit("{rows}"),
		metric.WithExplicitBucketBoundaries(1, 2, 5, 10, 20, 50, 100, 250, 500),
	)
	if err != nil {
		return err
	}

	m.agentToolReturnCharsHistogram, err = meter.Int64Histogram(
		MetricAgentToolReturnChars,
		metric.WithDescription("Character size of a list-returning tool return read by the classification agent, a token proxy labelled by tool_name"),
		metric.WithUnit("{characters}"),
		metric.WithExplicitBucketBoundaries(100, 500, 1000, 2500, 5000, 10000, 25000, 50000, 100000),
	)
	if err != nil {
		return err
	}

	m.agentClassificationFanOutOutcomeCounter, err = meter.Int64Counter(
		MetricAgentClassificationFanOutOutcome,
		metric.WithDescription("Per-summary fan-out outcomes labelled by outcome — run-level observability for the agent classification fan-out"),
	)
	if err != nil {
		return err
	}

	m.runAnalysisDispatchCounter, err = meter.Int64Counter(
		MetricRunAnalysisDispatch,
		metric.WithDescription("Run-level analysis workflow dispatches on run completion"),
	)
	if err != nil {
		return err
	}

	// Run-level recommendation cost instruments. Buckets mirror the per-failure
	// agent_classification_* histograms.
	m.agentRecommendationDurationHistogram, err = meter.Float64Histogram(
		MetricAgentRecommendationDurationSeconds,
		metric.WithDescription("Wall-clock duration of the run-level recommendation agent in seconds"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.1, 0.5, 1.0, 2.0, 5.0, 10.0, 30.0, 60.0, 90.0, 120.0, 180.0, 300.0, 600.0),
	)
	if err != nil {
		return err
	}
	m.agentRecommendationIterationsHistogram, err = meter.Int64Histogram(
		MetricAgentRecommendationIterations,
		metric.WithDescription("Number of LLM iterations per run-level recommendation before the agent reached a choice"),
		metric.WithUnit("{iterations}"),
		metric.WithExplicitBucketBoundaries(1, 2, 3, 5, 8, 13, 20, 30),
	)
	if err != nil {
		return err
	}
	m.agentRecommendationTokensInputHistogram, err = meter.Int64Histogram(
		MetricAgentRecommendationTokensInput,
		metric.WithDescription("LLM input (prompt) tokens per run-level recommendation"),
		metric.WithUnit("{tokens}"),
		metric.WithExplicitBucketBoundaries(100, 500, 1000, 2000, 5000, 10000, 20000, 50000, 100000),
	)
	if err != nil {
		return err
	}
	m.agentRecommendationTokensOutputHistogram, err = meter.Int64Histogram(
		MetricAgentRecommendationTokensOutput,
		metric.WithDescription("LLM output (completion) tokens per run-level recommendation"),
		metric.WithUnit("{tokens}"),
		metric.WithExplicitBucketBoundaries(100, 500, 1000, 2000, 5000, 10000, 20000, 50000),
	)
	if err != nil {
		return err
	}

	return nil
}

// recordAgentRecommendationMetrics records the run-level recommendation agent's
// duration, iteration count, and token usage — the run-level OTEL sibling of
// recordAgentClassification*. No mode label: the recommendation runs only in
// the full chain, never shadow.
func (m *ScreenTestMetrics) recordAgentRecommendationMetrics(durationSeconds float64, iterations int, tokensInput, tokensOutput int64) {
	if m == nil {
		return
	}
	attrs := metric.WithAttributes(attribute.String("datacenter_name", m.datacenter))
	if m.agentRecommendationDurationHistogram != nil {
		m.agentRecommendationDurationHistogram.Record(context.Background(), durationSeconds, attrs)
	}
	if m.agentRecommendationIterationsHistogram != nil {
		m.agentRecommendationIterationsHistogram.Record(context.Background(), int64(iterations), attrs)
	}
	if m.agentRecommendationTokensInputHistogram != nil {
		m.agentRecommendationTokensInputHistogram.Record(context.Background(), tokensInput, attrs)
	}
	if m.agentRecommendationTokensOutputHistogram != nil {
		m.agentRecommendationTokensOutputHistogram.Record(context.Background(), tokensOutput, attrs)
	}
}

// recordAgentToolReturn records the row count and character size of one
// list-returning tool the classification agent read, labelled by tool_name
// (a bounded 3-value enum). Emitted unconditionally at the tool activity:
// the agent path is default-off in production, so during a shadow window these
// observations capture only shadow traffic — exactly the input the
// tool-return-size distribution analysis needs.
func (m *ScreenTestMetrics) recordAgentToolReturn(toolName string, rows int, chars int) {
	if m == nil {
		return
	}
	attrs := metric.WithAttributes(
		attribute.String("datacenter_name", m.datacenter),
		attribute.String("tool_name", toolName),
	)
	if m.agentToolReturnRowsHistogram != nil {
		m.agentToolReturnRowsHistogram.Record(context.Background(), int64(rows), attrs)
	}
	if m.agentToolReturnCharsHistogram != nil {
		m.agentToolReturnCharsHistogram.Record(context.Background(), int64(chars), attrs)
	}
}

// recordFanOutOutcome adds count to the per-summary fan-out outcome counter for
// the given outcome (classified / errored / capped / budget_exhausted /
// shadow_classified / shadow_errored). Run-level observability without a
// per-run DB row.
func (m *ScreenTestMetrics) recordFanOutOutcome(outcome string, count int) {
	if m == nil || m.agentClassificationFanOutOutcomeCounter == nil || count == 0 {
		return
	}
	m.agentClassificationFanOutOutcomeCounter.Add(
		context.Background(),
		int64(count),
		metric.WithAttributes(
			attribute.String("datacenter_name", m.datacenter),
			attribute.String("outcome", outcome),
		),
	)
}

func (m *ScreenTestMetrics) recordRunAnalysisDispatch(outcome string) {
	if m == nil || m.runAnalysisDispatchCounter == nil {
		return
	}
	m.runAnalysisDispatchCounter.Add(
		context.Background(),
		1,
		metric.WithAttributes(
			attribute.String("datacenter_name", m.datacenter),
			attribute.String("outcome", outcome),
		),
	)
}
