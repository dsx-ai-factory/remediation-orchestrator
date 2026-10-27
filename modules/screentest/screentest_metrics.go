// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
)

// Metrics bundles every OTEL handle owned by the screentest module and its
// sub-packages. Constructors get one from InitMetrics instead of reaching into
// screentest/results to construct parser/store handles directly.
type Metrics struct {
	ScreenTest *ScreenTestMetrics
	Parser     *results.ParserMetrics
	Store      *results.StoreMetrics
}

// InitMetrics registers every OTEL instrument owned by the screentest module
// and its sub-packages on the global MeterProvider, returning a bundled handle
// that labels under datacenter. The SDK returns the already registered
// instrument for a repeated name, so each constructor calls it. Registration
// errors include the datacenter for attribution.
func InitMetrics(datacenter string) (*Metrics, error) {
	// An empty datacenter_name is never useful on a dashboard, so a tenant
	// whose config has no datacenter is labeled multitenancy.
	if datacenter == "" {
		datacenter = "multitenancy"
	}
	screenTest, err := InitScreenTestMetrics(datacenter)
	if err != nil {
		return nil, fmt.Errorf("failed to init screentest metrics for datacenter %q: %w", datacenter, err)
	}
	parser, err := results.NewParserMetrics(datacenter)
	if err != nil {
		return nil, fmt.Errorf("failed to init screentest parser metrics for datacenter %q: %w", datacenter, err)
	}
	store, err := results.InitStoreMetrics(datacenter)
	if err != nil {
		return nil, fmt.Errorf("failed to init screentest store metrics for datacenter %q: %w", datacenter, err)
	}
	return &Metrics{
		ScreenTest: screenTest,
		Parser:     parser,
		Store:      store,
	}, nil
}

// Metric Names for Screen Test module
const (
	// MetricScreenTestPhaseDurationSeconds tracks the duration of individual screen test phases
	MetricScreenTestPhaseDurationSeconds = "maestro_screen_test_phase_duration_seconds"

	// MetricScreenTestTotalDurationSeconds tracks the total duration of entire screen test runs
	MetricScreenTestTotalDurationSeconds = "maestro_screen_test_total_duration_seconds"

	// MetricScreenTestCount tracks the total number of screen test orchestration runs
	MetricScreenTestCount = "maestro_screen_test_orchestration_count"

	// MetricScreenTestOrchestrationVersionCount tracks completed orchestration runs by
	// orchestrator workflow version, so old versions can be confirmed drained before deletion.
	MetricScreenTestOrchestrationVersionCount = "maestro_screen_test_orchestration_version_count"

	// MetricScreenTestNodeLocksCleaned tracks the number of inactive node locks cleaned up
	MetricScreenTestNodeLocksCleanedCount = "maestro_screen_test_node_locks_cleaned_count"

	// MetricScreenTestSummariesTruncatedCount tracks workflows whose summary list was
	// cut short by the maxSummariesPages cap, meaning users may be seeing incomplete data.
	MetricScreenTestSummariesTruncatedCount = "maestro_screen_test_summaries_truncated_count"

	// MetricRegexClassificationCount counts regex-classification outcomes per
	// failure, labelled by result ("matched" / "unmatched") and matched category.
	MetricRegexClassificationCount = "maestro_screentest_regex_classification_count"

	// MetricRegexClassificationDurationSeconds measures the wall-clock duration
	// of the regex classification activity end-to-end.
	MetricRegexClassificationDurationSeconds = "maestro_screentest_regex_classification_duration_seconds"

	// MetricAgentClassificationCount counts per-failure agent classification
	// outcomes, labelled by terminal state and chosen category.
	MetricAgentClassificationCount = "maestro_screentest_agent_classification_count"

	// MetricAgentClassificationDurationSeconds measures the wall-clock duration
	// of a per-failure agent classification workflow end-to-end, including the
	// Starlark child workflow, the LLM iteration loop, and the DB writes.
	MetricAgentClassificationDurationSeconds = "maestro_screentest_agent_classification_duration_seconds"

	// MetricAgentClassificationIterations measures the number of LLM iterations
	// taken to reach a terminal choice. Module-level cap is 20; the distribution
	// reveals which classifications converge quickly vs which approach the cap.
	MetricAgentClassificationIterations = "maestro_screentest_agent_classification_iterations"

	// MetricAgentClassificationTokensInput sums LLM input (prompt) tokens
	// across all iterations of one per-failure agent classification.
	MetricAgentClassificationTokensInput = "maestro_screentest_agent_classification_tokens_input"

	// MetricAgentClassificationTokensOutput sums LLM output (completion) tokens
	// across all iterations of one per-failure agent classification.
	MetricAgentClassificationTokensOutput = "maestro_screentest_agent_classification_tokens_output"

	// MetricAgentClassificationRecoveryCount counts same-RunID orphan
	// recoveries by AcquireAgentLock. A reclaim event is invisible to the
	// updated_at trigger (no-op state transition) — this counter is the
	// alertable signal for operators monitoring worker-crash recovery rate.
	MetricAgentClassificationRecoveryCount = "maestro_screentest_agent_classification_recovery_count"
)

// ScreenTestMetrics holds the OpenTelemetry metric instruments for the
// screentest module. The type is exported so the platform loader can build
// an instance via InitScreenTestMetrics and thread it into NewModule; the
// recording methods stay package-private and are not part of the external
// API. A nil *ScreenTestMetrics is safe — every recording method is a
// no-op against a nil receiver.
type ScreenTestMetrics struct {
	phaseDurationHistogram                   metric.Float64Histogram
	totalDurationHistogram                   metric.Float64Histogram
	orchestrationCounter                     metric.Int64Counter
	orchestrationVersionCounter              metric.Int64Counter
	nodeLocksCleanedCounter                  metric.Int64Counter
	summariesTruncatedCounter                metric.Int64Counter
	regexClassificationCounter               metric.Int64Counter
	regexClassificationDurationHistogram     metric.Float64Histogram
	agentClassificationCounter               metric.Int64Counter
	agentClassificationDurationHistogram     metric.Float64Histogram
	agentClassificationIterationsHistogram   metric.Int64Histogram
	agentClassificationTokensInputHistogram  metric.Int64Histogram
	agentClassificationTokensOutputHistogram metric.Int64Histogram
	agentClassificationRecoveryCounter       metric.Int64Counter
	agentToolReturnRowsHistogram             metric.Int64Histogram
	agentToolReturnCharsHistogram            metric.Int64Histogram
	agentClassificationFanOutOutcomeCounter  metric.Int64Counter
	runAnalysisDispatchCounter               metric.Int64Counter
	agentRecommendationDurationHistogram     metric.Float64Histogram
	agentRecommendationIterationsHistogram   metric.Int64Histogram
	agentRecommendationTokensInputHistogram  metric.Int64Histogram
	agentRecommendationTokensOutputHistogram metric.Int64Histogram
	correctionsWrittenCounter                metric.Int64Counter
	correctionsWriteErrorsCounter            metric.Int64Counter
	correctionWriteDurationHistogram         metric.Float64Histogram
	datacenter                               string
}

// InitScreenTestMetrics registers the screentest OTEL instruments on the
// global MeterProvider and returns a handle, which is threaded into
// NewModule. Recording methods are nil-safe, so passing nil disables
// recording.
func InitScreenTestMetrics(datacenter string) (*ScreenTestMetrics, error) {
	mp := otel.GetMeterProvider()
	meter := mp.Meter(
		"maestro-screentest-metrics",
		metric.WithInstrumentationVersion("1.0.0"),
	)

	return initMetrics(meter, datacenter)
}

func initMetrics(meter metric.Meter, datacenter string) (*ScreenTestMetrics, error) {
	phaseDurationHistogram, err := meter.Float64Histogram(
		MetricScreenTestPhaseDurationSeconds,
		metric.WithDescription("Duration of individual screen test phases in seconds"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(
			60,    // 1 minute
			300,   // 5 minutes
			600,   // 10 minutes
			1800,  // 30 minutes
			3600,  // 1 hour
			7200,  // 2 hours
			14400, // 4 hours
			28800, // 8 hours
			43200, // 12 hours
			86400, // 24 hours
		),
	)
	if err != nil {
		return nil, err
	}

	totalDurationHistogram, err := meter.Float64Histogram(
		MetricScreenTestTotalDurationSeconds,
		metric.WithDescription("Total duration of entire screen test runs in seconds"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(
			300,    // 5 minutes
			600,    // 10 minutes
			1800,   // 30 minutes
			3600,   // 1 hour
			7200,   // 2 hours
			14400,  // 4 hours
			28800,  // 8 hours
			43200,  // 12 hours
			86400,  // 24 hours
			172800, // 48 hours
		),
	)
	if err != nil {
		return nil, err
	}

	orchestrationCounter, err := meter.Int64Counter(
		MetricScreenTestCount,
		metric.WithDescription("Total number of screen test orchestration runs"),
	)
	if err != nil {
		return nil, err
	}

	orchestrationVersionCounter, err := meter.Int64Counter(
		MetricScreenTestOrchestrationVersionCount,
		metric.WithDescription("Completed screen test orchestration runs labeled by orchestrator workflow version"),
	)
	if err != nil {
		return nil, err
	}

	nodeLocksCleanedCounter, err := meter.Int64Counter(
		MetricScreenTestNodeLocksCleanedCount,
		metric.WithDescription("Number of inactive node locks cleaned up"),
	)
	if err != nil {
		return nil, err
	}

	summariesTruncatedCounter, err := meter.Int64Counter(
		MetricScreenTestSummariesTruncatedCount,
		metric.WithDescription("Number of times getSummaries was cut short by the page cap, indicating a workflow with more summaries than the system fetches"),
	)
	if err != nil {
		return nil, err
	}

	regexClassificationCounter, err := meter.Int64Counter(
		MetricRegexClassificationCount,
		metric.WithDescription("Count of regex classification outcomes, labelled by result and category"),
	)
	if err != nil {
		return nil, err
	}

	regexClassificationDurationHistogram, err := meter.Float64Histogram(
		MetricRegexClassificationDurationSeconds,
		metric.WithDescription("Wall-clock duration of the regex classification activity in seconds"),
		metric.WithUnit("s"),
		// Buckets cover the full span from typical runs (tens of ms) to the
		// activity's ScheduleToClose retry ceiling (30 min). Without the
		// upper buckets, any run beyond 30s falls into +Inf and p95/p99
		// distributions are lossy.
		metric.WithExplicitBucketBoundaries(0.01, 0.05, 0.1, 0.5, 1.0, 2.0, 5.0, 10.0, 30.0, 60.0, 120.0, 180.0, 300.0, 600.0, 900.0, 1800.0),
	)
	if err != nil {
		return nil, err
	}

	agentClassificationCounter, err := meter.Int64Counter(
		MetricAgentClassificationCount,
		metric.WithDescription("Count of per-failure agent classification outcomes, labelled by terminal state and category"),
	)
	if err != nil {
		return nil, err
	}

	agentClassificationDurationHistogram, err := meter.Float64Histogram(
		MetricAgentClassificationDurationSeconds,
		metric.WithDescription("Wall-clock duration of per-failure agent classification (including LLM iteration loop) in seconds"),
		metric.WithUnit("s"),
		// Buckets cover sub-second test mocks through the per-failure p95
		// target (90 seconds per techspec) up to the workflow timeout
		// ceiling (5 minutes). Tail behavior beyond the ceiling indicates
		// runaway iteration or LLM stall.
		metric.WithExplicitBucketBoundaries(0.1, 0.5, 1.0, 2.0, 5.0, 10.0, 30.0, 60.0, 90.0, 120.0, 180.0, 300.0, 600.0),
	)
	if err != nil {
		return nil, err
	}

	agentClassificationIterationsHistogram, err := meter.Int64Histogram(
		MetricAgentClassificationIterations,
		metric.WithDescription("Number of LLM iterations per per-failure agent classification before the agent reached a terminal choice"),
		metric.WithUnit("{iterations}"),
		// Buckets cover the full module-level cap range (20) plus a tail
		// for runaway-iteration debugging.
		metric.WithExplicitBucketBoundaries(1, 2, 3, 5, 8, 13, 20, 30),
	)
	if err != nil {
		return nil, err
	}

	agentClassificationTokensInputHistogram, err := meter.Int64Histogram(
		MetricAgentClassificationTokensInput,
		metric.WithDescription("LLM input (prompt) tokens per per-failure agent classification"),
		metric.WithUnit("{tokens}"),
		metric.WithExplicitBucketBoundaries(100, 500, 1000, 2000, 5000, 10000, 20000, 50000, 100000),
	)
	if err != nil {
		return nil, err
	}

	agentClassificationTokensOutputHistogram, err := meter.Int64Histogram(
		MetricAgentClassificationTokensOutput,
		metric.WithDescription("LLM output (completion) tokens per per-failure agent classification"),
		metric.WithUnit("{tokens}"),
		metric.WithExplicitBucketBoundaries(100, 500, 1000, 2000, 5000, 10000, 20000, 50000),
	)
	if err != nil {
		return nil, err
	}

	agentClassificationRecoveryCounter, err := meter.Int64Counter(
		MetricAgentClassificationRecoveryCount,
		metric.WithDescription("Same-RunID orphan recoveries by AcquireAgentLock — alertable signal for worker-crash recovery rate"),
	)
	if err != nil {
		return nil, err
	}

	m := &ScreenTestMetrics{
		phaseDurationHistogram:                   phaseDurationHistogram,
		totalDurationHistogram:                   totalDurationHistogram,
		orchestrationCounter:                     orchestrationCounter,
		orchestrationVersionCounter:              orchestrationVersionCounter,
		nodeLocksCleanedCounter:                  nodeLocksCleanedCounter,
		summariesTruncatedCounter:                summariesTruncatedCounter,
		regexClassificationCounter:               regexClassificationCounter,
		regexClassificationDurationHistogram:     regexClassificationDurationHistogram,
		agentClassificationCounter:               agentClassificationCounter,
		agentClassificationDurationHistogram:     agentClassificationDurationHistogram,
		agentClassificationIterationsHistogram:   agentClassificationIterationsHistogram,
		agentClassificationTokensInputHistogram:  agentClassificationTokensInputHistogram,
		agentClassificationTokensOutputHistogram: agentClassificationTokensOutputHistogram,
		agentClassificationRecoveryCounter:       agentClassificationRecoveryCounter,
		datacenter:                               datacenter,
	}
	if err := m.registerAgentObservationMetrics(meter); err != nil {
		return nil, err
	}
	if err := m.registerCorrectionCaptureMetrics(meter); err != nil {
		return nil, err
	}
	return m, nil
}

// recordPhaseDuration records a phase duration metric with appropriate labels.
// Phase names are emitted as-is without normalization to allow flexible dashboard-side filtering.
func (m *ScreenTestMetrics) recordPhaseDuration(phaseName, scriptName, entrypointName string, durationSeconds float64, status string) {
	if m == nil || m.phaseDurationHistogram == nil {
		return
	}

	m.phaseDurationHistogram.Record(
		context.Background(),
		durationSeconds,
		metric.WithAttributes(
			attribute.String("phase_name", phaseName),
			attribute.String("script_name", scriptName),
			attribute.String("entrypoint_name", entrypointName),
			attribute.String("datacenter_name", m.datacenter),
			attribute.String("status", status),
		),
	)
}

// recordTotalDuration records a total screen test duration metric with appropriate labels.
func (m *ScreenTestMetrics) recordTotalDuration(scriptName, entrypointName string, durationSeconds float64, status string) {
	if m == nil || m.totalDurationHistogram == nil {
		return
	}

	m.totalDurationHistogram.Record(
		context.Background(),
		durationSeconds,
		metric.WithAttributes(
			attribute.String("script_name", scriptName),
			attribute.String("entrypoint_name", entrypointName),
			attribute.String("datacenter_name", m.datacenter),
			attribute.String("status", status),
		),
	)
}

// recordOrchestrationCount increments the screen test orchestration counter with appropriate labels.
func (m *ScreenTestMetrics) recordOrchestrationCount(scriptName, entrypointName, status string) {
	if m == nil || m.orchestrationCounter == nil {
		return
	}

	m.orchestrationCounter.Add(
		context.Background(),
		1,
		metric.WithAttributes(
			attribute.String("script_name", scriptName),
			attribute.String("entrypoint_name", entrypointName),
			attribute.String("datacenter_name", m.datacenter),
			attribute.String("status", status),
		),
	)
}

// recordOrchestrationVersion increments a counter labeled by orchestrator workflow version.
// The dispatcher records it once per run at completion (non-replay), so a version's series
// flatlining at zero across the metrics retention window means that version has drained and
// is safe to delete.
func (m *ScreenTestMetrics) recordOrchestrationVersion(version string) {
	if m == nil || m.orchestrationVersionCounter == nil {
		return
	}

	m.orchestrationVersionCounter.Add(
		context.Background(),
		1,
		metric.WithAttributes(
			attribute.String("version", version),
			attribute.String("datacenter_name", m.datacenter),
		),
	)
}

// recordNodeLocksCleaned records the number of inactive node locks that were cleaned up.
func (m *ScreenTestMetrics) recordNodeLocksCleaned(count int64) {
	if m == nil || m.nodeLocksCleanedCounter == nil {
		return
	}

	m.nodeLocksCleanedCounter.Add(
		context.Background(),
		count,
		metric.WithAttributes(
			attribute.String("datacenter_name", m.datacenter),
		),
	)
}

// recordSummariesTruncated increments the counter when getSummaries exits due to
// the maxSummariesPages cap rather than exhausting all available summaries.
// workflow_id is intentionally excluded — it is unbounded cardinality and is
// already captured in the accompanying structured Warn log for debugging.
func (m *ScreenTestMetrics) recordSummariesTruncated() {
	if m == nil || m.summariesTruncatedCounter == nil {
		return
	}

	m.summariesTruncatedCounter.Add(
		context.Background(),
		1,
		metric.WithAttributes(
			attribute.String("datacenter_name", m.datacenter),
		),
	)
}

// recordRegexClassificationOutcome increments the classification counter for a
// single failure. result is "matched" / "unmatched"; category is the matched
// failure category, or "none" on miss.
func (m *ScreenTestMetrics) recordRegexClassificationOutcome(result, category string) {
	if m == nil || m.regexClassificationCounter == nil {
		return
	}

	m.regexClassificationCounter.Add(
		context.Background(),
		1,
		metric.WithAttributes(
			attribute.String("datacenter_name", m.datacenter),
			attribute.String("result", result),
			attribute.String("category", category),
		),
	)
}

// recordRegexClassificationDuration records duration in seconds matching the
// metric's _seconds suffix. Caller uses defer to capture both success and
// error-path latencies; tail behavior visible in dashboards.
func (m *ScreenTestMetrics) recordRegexClassificationDuration(seconds float64) {
	if m == nil || m.regexClassificationDurationHistogram == nil {
		return
	}

	m.regexClassificationDurationHistogram.Record(
		context.Background(),
		seconds,
		metric.WithAttributes(
			attribute.String("datacenter_name", m.datacenter),
		),
	)
}

// recordAgentClassificationOutcome increments the per-failure agent
// classification counter. state is the terminal state ('agent_classified',
// 'agent_errored', 'agent_capped', 'unclassifiable', or 'already_claimed' for
// the no-op replay path); category is the upper-cased LLM choice on
// agent_classified, empty string otherwise.
func (m *ScreenTestMetrics) recordAgentClassificationOutcome(state, category string, mode AgentClassificationMode) {
	if m == nil || m.agentClassificationCounter == nil {
		return
	}

	m.agentClassificationCounter.Add(
		context.Background(),
		1,
		metric.WithAttributes(
			attribute.String("datacenter_name", m.datacenter),
			attribute.String("state", state),
			attribute.String("category", category),
			attribute.String("mode", string(mode)),
		),
	)
}

// recordAgentClassificationDuration records the wall-clock duration of the
// per-failure agent classification workflow. Caller uses workflow.Now-based
// timing across the claim, LLM iteration loop, and terminal write so the
// histogram captures end-to-end latency, not just the LLM call.
func (m *ScreenTestMetrics) recordAgentClassificationDuration(seconds float64, mode AgentClassificationMode) {
	if m == nil || m.agentClassificationDurationHistogram == nil {
		return
	}

	m.agentClassificationDurationHistogram.Record(
		context.Background(),
		seconds,
		metric.WithAttributes(
			attribute.String("datacenter_name", m.datacenter),
			attribute.String("mode", string(mode)),
		),
	)
}

// recordAgentClassificationIterations records how many LLM iterations the
// agent took to reach a terminal choice for one classification. Module-level
// cap is 20; samples near the cap indicate runaway iteration.
func (m *ScreenTestMetrics) recordAgentClassificationIterations(iterations int, mode AgentClassificationMode) {
	if m == nil || m.agentClassificationIterationsHistogram == nil {
		return
	}

	m.agentClassificationIterationsHistogram.Record(
		context.Background(),
		int64(iterations),
		metric.WithAttributes(
			attribute.String("datacenter_name", m.datacenter),
			attribute.String("mode", string(mode)),
		),
	)
}

// recordAgentClassificationTokens records LLM input + output token counts
// summed across all iterations of one per-failure agent classification.
func (m *ScreenTestMetrics) recordAgentClassificationTokens(input, output int64, mode AgentClassificationMode) {
	if m == nil {
		return
	}
	if m.agentClassificationTokensInputHistogram != nil {
		m.agentClassificationTokensInputHistogram.Record(
			context.Background(),
			input,
			metric.WithAttributes(
				attribute.String("datacenter_name", m.datacenter),
				attribute.String("mode", string(mode)),
			),
		)
	}
	if m.agentClassificationTokensOutputHistogram != nil {
		m.agentClassificationTokensOutputHistogram.Record(
			context.Background(),
			output,
			metric.WithAttributes(
				attribute.String("datacenter_name", m.datacenter),
				attribute.String("mode", string(mode)),
			),
		)
	}
}

// recordAgentClassificationRecovery increments the orphan-recovery
// counter once per same-RunID reclaim. The row's updated_at trigger
// doesn't fire on no-op state transitions, so this counter is the
// primary alertable signal for operators monitoring recovery rate.
func (m *ScreenTestMetrics) recordAgentClassificationRecovery() {
	if m == nil || m.agentClassificationRecoveryCounter == nil {
		return
	}
	m.agentClassificationRecoveryCounter.Add(
		context.Background(),
		1,
		metric.WithAttributes(
			attribute.String("datacenter_name", m.datacenter),
		),
	)
}
