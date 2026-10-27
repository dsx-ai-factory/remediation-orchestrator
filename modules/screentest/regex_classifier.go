// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
)

// RegexRuleMatch is the result of a successful rule match. Exported for
// the sibling classifiertest accuracy gate; not a general-purpose API.
type RegexRuleMatch struct {
	FailureCategory  string
	FailureSeverity  string
	NormalizedReason string
	LikelyRootCause  string
	Confidence       float64
}

// regexRule is a single substring-match rule. A failure matches when at least
// one errorPattern occurs in either the error message or the test step, AND
// at least one testPattern occurs in the test name. Empty pattern slices
// match unconditionally (per-field wildcard).
type regexRule struct {
	errorPatterns []string
	testPatterns  []string

	category         string
	severity         string
	normalizedReason string
	rootCause        string
	// rootCauseOverrides let one rule describe different failing paths. A second
	// rule would need a second normalizedReason, and rows are write-once, so the
	// class would divide at that date and the halves stop being comparable.
	rootCauseOverrides []rootCauseOverride
	confidence         float64
}

type rootCauseOverride struct {
	testPatterns []string
	rootCause    string
}

// rootCauseFor returns the rootCause for testName, which must already be
// strings.ToLower'd. Deliberately name-only: testStep can carry the same tokens
// for a different test, and an override that fires on the wrong one exonerates
// hardware that may have failed.
func (r *regexRule) rootCauseFor(testName string) string {
	for _, o := range r.rootCauseOverrides {
		for _, p := range o.testPatterns {
			if strings.Contains(testName, p) {
				return o.rootCause
			}
		}
	}
	return r.rootCause
}

// matches checks whether the rule fires on the given lower-cased failure
// fields. errorMsg and testName must already be strings.ToLower'd; testStep
// is the optional test_step field (empty when not set).
func (r *regexRule) matches(errorMsg, testName, testStep string) bool {
	matchedError := len(r.errorPatterns) == 0
	for _, p := range r.errorPatterns {
		if strings.Contains(errorMsg, p) || (testStep != "" && strings.Contains(testStep, p)) {
			matchedError = true
			break
		}
	}
	if !matchedError {
		return false
	}
	if len(r.testPatterns) == 0 {
		return true
	}
	for _, p := range r.testPatterns {
		if strings.Contains(testName, p) {
			return true
		}
	}
	return false
}

// RegexClassifyFailure iterates regexRules in order (first-match-wins),
// using strings.Contains for matching — not the regexp package, despite
// the name. Returns nil when no rule matches.
func RegexClassifyFailure(failure *results.ScreentestTestFailure) *RegexRuleMatch {
	msg := strings.ToLower(failure.ErrorMessage)
	testName := strings.ToLower(failure.TestName)
	testStep := ""
	if failure.TestStep != nil {
		testStep = strings.ToLower(*failure.TestStep)
	}
	for _, rule := range regexRules {
		if rule.matches(msg, testName, testStep) {
			return &RegexRuleMatch{
				FailureCategory:  rule.category,
				FailureSeverity:  rule.severity,
				NormalizedReason: rule.normalizedReason,
				LikelyRootCause:  rule.rootCauseFor(testName),
				Confidence:       rule.confidence,
			}
		}
	}
	return nil
}

// runRegexClassificationArgs identifies the screen-test summary to classify.
type runRegexClassificationArgs struct {
	SummaryID int64
}

// runRegexClassificationResult reports per-outcome counts. Matched + Unmatched
// equals the number of unclassified failures at activity start.
type runRegexClassificationResult struct {
	Matched   int
	Unmatched int
}

// runRegexClassification runs the regex classifier against every failure
// without a classification row for the given summary. Matched failures get a
// classification row with state='regex_matched'
// and source='regex' plus the failure category written back to the parent.
// Unmatched failures get a classification row with state='regex_unmatched' and
// source NULL so the agent classifier can claim it next.
//
// Idempotent via the compound PK (tenant_uuid, failure_id) on the
// classifications table: a retried activity's INSERTs hit ON CONFLICT
// (tenant_uuid, failure_id) DO NOTHING and silently
// no-op for failures another classifier (or this one on a previous attempt)
// already claimed.
//
// Feature-flag gating is the caller's responsibility, consistent with the
// rest of the codebase (per-workflow checks in the runbooks module). The
// master kill-switch fires at the dispatch workflow's first step and the
// per-step toggle fires at the fan-out workflow.
func (sta *screentestActivities) runRegexClassification(ctx context.Context, args runRegexClassificationArgs) (*runRegexClassificationResult, error) {
	if args.SummaryID <= 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("invalid summary_id: %d", args.SummaryID),
			"InvalidArgument", nil)
	}

	start := time.Now()
	defer func() {
		sta.module.metrics.recordRegexClassificationDuration(time.Since(start).Seconds())
	}()

	// Startup heartbeat guards against HeartbeatTimeout cancellation when
	// GetFailuresWithoutClassifications or the first row's UPDATE is slow
	// enough that the end-of-iteration heartbeat wouldn't fire in time.
	activity.RecordHeartbeat(ctx, "starting")
	failures, err := sta.module.classificationStore.GetFailuresWithoutClassifications(ctx, args.SummaryID)
	if err != nil {
		return nil, fmt.Errorf("get failures without classifications for summary %d: %w", args.SummaryID, err)
	}

	var matched, unmatched int
	for i, failure := range failures {
		classification := RegexClassifyFailure(failure)
		if classification == nil {
			if err := sta.module.classificationStore.MarkRegexUnmatched(ctx, failure.ID); err != nil {
				return nil, err
			}
			unmatched++
			sta.module.metrics.recordRegexClassificationOutcome("unmatched", "none")
		} else {
			if err := sta.module.classificationStore.WriteRegexClassification(ctx, WriteRegexClassificationArgs{
				FailureID:        failure.ID,
				Category:         classification.FailureCategory,
				Severity:         classification.FailureSeverity,
				NormalizedReason: classification.NormalizedReason,
				LikelyRootCause:  classification.LikelyRootCause,
				Confidence:       classification.Confidence,
			}); err != nil {
				return nil, err
			}
			matched++
			sta.module.metrics.recordRegexClassificationOutcome("matched", classification.FailureCategory)
		}
		activity.RecordHeartbeat(ctx, fmt.Sprintf("classified %d/%d", i+1, len(failures)))
	}

	sta.module.logger.InfoContext(ctx, "regex classification completed",
		slog.Int64("summary_id", args.SummaryID),
		slog.Int("matched", matched),
		slog.Int("unmatched", unmatched),
		slog.Duration("duration", time.Since(start)))
	return &runRegexClassificationResult{Matched: matched, Unmatched: unmatched}, nil
}

// regexRules are ordered most-specific-first; first-match-wins. Rules that
// combine both a specific errorPattern and a testPattern scope come before
// rules with only errorPatterns, so a narrow match wins over a broader one.
// The generic-fallback entry ({testPatterns: "healthcheck"}, no errorPatterns)
// must be the last healthcheck rule. Confidence values are heuristic, not
// calibrated probabilities — higher values indicate the substring uniquely
// identifies the cause; lower values indicate catch-all fallback rules.
var regexRules = []regexRule{
	{
		// Healthcheck-scoped. Precedes the broader ECC and hw_drv_gpu rules so
		// a healthcheck cascade that reports a row-remapping sub-check routes
		// to MEMORY rather than the generic GPU bucket.
		errorPatterns:    []string{"remapped_rows"},
		testPatterns:     []string{"healthcheck", "health_check"},
		category:         ClassificationCategoryMemory,
		severity:         "high",
		normalizedReason: "GPU row-remapping events detected",
		rootCause:        "GPU memory row-remapping (ECC event) indicates memory subsystem degradation",
		confidence:       0.85,
	},
	{
		// Healthcheck-scoped. Precedes the NVLink/NCCL rule so a healthcheck
		// cascade that co-mentions sw_sys_logs_nvlink alongside
		// nvidia_persistenced routes to GPU rather than the NCCL/NVLink bucket.
		errorPatterns:    []string{"nvidia_persistenced"},
		testPatterns:     []string{"healthcheck", "health_check"},
		category:         ClassificationCategoryGPU,
		severity:         "high",
		normalizedReason: "nvidia-persistenced daemon error",
		rootCause:        "GPU driver persistence daemon failure; often correlates with GPU availability issues",
		confidence:       0.85,
	},
	{
		// Healthcheck-scoped. Precedes the sw_sys catch-all so an isolated
		// nvidia_xid sub-check routes to GPU rather than infrastructure.
		// Placed after remapped_rows and nvidia_persistenced so cascades
		// that co-mention those tokens keep their existing routing.
		errorPatterns:    []string{"nvidia_xid"},
		testPatterns:     []string{"healthcheck", "health_check"},
		category:         ClassificationCategoryGPU,
		severity:         "high",
		normalizedReason: "GPU driver Xid event in health check",
		rootCause:        "GPU driver Xid error code; deterministic GPU routing for healthcheck nvidia_xid sub-check",
		confidence:       0.85,
	},
	{
		// Healthcheck-scoped. Precedes the generic sw_sys infrastructure rule
		// so an isolated sw_sys_mem sub-check routes to MEMORY rather than
		// being absorbed into the infrastructure bucket.
		errorPatterns:    []string{"sw_sys_mem"},
		testPatterns:     []string{"healthcheck", "health_check"},
		category:         ClassificationCategoryMemory,
		severity:         "medium",
		normalizedReason: "Memory sub-check failure in health check",
		rootCause:        "System memory issue detected by health check",
		confidence:       0.80,
	},
	{
		// Healthcheck-scoped. Precedes the broader nccl/nvlink rule so a
		// healthcheck row containing nvlink as a substring of a sw_sys_logs
		// sub-check name routes to infrastructure rather than network. Low
		// severity: secondary signal alongside infrastructure causes, not
		// a direct hit.
		errorPatterns:    []string{"sw_sys_logs_nvlink", "sw_sys_logs_nvrm_nvlink"},
		testPatterns:     []string{"healthcheck", "health_check"},
		category:         ClassificationCategoryInfrastructure,
		severity:         "low",
		normalizedReason: "NVLink log sub-check failure in health check",
		rootCause:        "NVLink status sub-check fired inside healthcheck; secondary signal alongside infrastructure causes",
		confidence:       0.80,
	},
	{
		errorPatterns:    []string{"gpu memory error", "ecc error", "gpu failed diagnostic", "gpu diagnostic", "memtest"},
		category:         ClassificationCategoryGPU,
		severity:         "critical",
		normalizedReason: "GPU memory/diagnostic failure",
		rootCause:        "GPU hardware degradation",
		confidence:       0.85,
	},
	{
		errorPatterns:    []string{"temperature threshold exceeded", "thermal throttl"},
		category:         ClassificationCategoryGPU,
		severity:         "high",
		normalizedReason: "GPU thermal issue",
		rootCause:        "Cooling system or workload thermal issue",
		confidence:       0.80,
	},
	{
		errorPatterns:    []string{"numerical accuracy below threshold", "computation error", "fma test detected"},
		category:         ClassificationCategoryGPU,
		severity:         "high",
		normalizedReason: "GPU compute accuracy failure",
		rootCause:        "GPU ALU or floating point unit error",
		confidence:       0.80,
	},
	{
		errorPatterns:    []string{"nccl", "nvlink", "allreduce", "collective communication", "nvssvt_nccl"},
		category:         ClassificationCategoryNetwork,
		severity:         "high",
		normalizedReason: "NVLink/NCCL communication failure",
		rootCause:        "NVLink or NVSwitch connectivity issue",
		// Both runners that emit these names disable P2P, SHM and multi-node NVLink,
		// so NVLink is out of the path whichever phase the test runs in. They differ
		// in what carries the collective instead, so the text exonerates rather than
		// naming a transport.
		rootCauseOverrides: []rootCauseOverride{{
			testPatterns: []string{"single_node_nccl_loopback", "nccl_loopback"},
			rootCause:    "Collective communication failed with the intra-node transports disabled; the failing path does not use NVLink or NVSwitch",
		}},
		confidence: 0.85,
	},
	{
		errorPatterns:    []string{"cross-rack", "network fabric", "bandwidth below threshold"},
		testPatterns:     []string{"multinccl", "multiperf"},
		category:         ClassificationCategoryNetwork,
		severity:         "critical",
		normalizedReason: "Multi-node network failure",
		rootCause:        "Network fabric or cross-rack connectivity issue",
		confidence:       0.80,
	},
	{
		errorPatterns:    []string{"memory bandwidth", "stream test failed", "pcie degraded", "pcie gen"},
		category:         ClassificationCategoryMemory,
		severity:         "medium",
		normalizedReason: "Memory/PCIe bandwidth degradation",
		rootCause:        "Memory subsystem or PCIe link degradation",
		confidence:       0.75,
	},
	{
		// "l1" / "l3" are CPU cache tokens from stream / pointer_chase
		// microbenchmark output. testPatterns scopes the rule to memory-
		// latency suites so the 2-char tokens can't false-positive on
		// unrelated error messages that contain "l1" / "l3" as substrings
		// (e.g., "null1", "col3", "control1"). STREAM operations are
		// enumerated explicitly because "stream_" appears as a substring in
		// unrelated names (livestream_*, upstream_*, downstream_*). The rule
		// only fires when test_step is populated with the variant.
		errorPatterns:    []string{"memory latency", "cache performance", "l1", "l3", "pointer chase"},
		testPatterns:     []string{"stream_triad", "stream_copy", "stream_add", "stream_scale", "pointer_chase", "multichase", "lat_mem_rd", "l1l3latency"},
		category:         ClassificationCategoryMemory,
		severity:         "medium",
		normalizedReason: "Memory latency degradation",
		rootCause:        "Memory controller or cache issue",
		confidence:       0.75,
	},
	{
		errorPatterns:    []string{"cuda-capable device(s) is/are busy", "cuda runtime sanity check failed"},
		category:         ClassificationCategoryInfrastructure,
		severity:         "medium",
		normalizedReason: "GPU device busy or unavailable",
		rootCause:        "GPU occupied by another process, not hardware damage",
		confidence:       0.90,
	},
	{
		// "node_scheduling" is a healthcheck sub-check token owned by the
		// healthcheck infrastructure rule; keep it out of this rule so
		// healthcheck failures route there with the right normalized_reason.
		//
		// The literal slurmjob* substrings are needed alongside the generic tokens:
		// the real error text is the CamelCase exception class name, which "slurm
		// timeout"/"scheduler" miss, leaving a Slurm-cancelled job mislabeled
		// network by the NCCL test-name rule.
		errorPatterns:    []string{"scheduler", "slurm scheduling", "slurm timeout", "job allocation", "slurmjobtimeouterror", "slurmjobfinishedunexpectedly"},
		category:         ClassificationCategoryInfrastructure,
		severity:         "low",
		normalizedReason: "Scheduler/infrastructure error",
		rootCause:        "Job scheduling or resource allocation issue",
		confidence:       0.90,
	},
	{
		errorPatterns:    []string{"timeout exceeded", "connection refused", "connection reset"},
		category:         ClassificationCategoryInfrastructure,
		severity:         "low",
		normalizedReason: "Infrastructure connectivity timeout",
		rootCause:        "Network infrastructure or service availability",
		confidence:       0.85,
	},
	{
		// The image never downloaded, so the test never started and the message
		// describes the registry rather than the node. The registry is an
		// external dependency that recovers, which is what makes a retest worth
		// recommending. Above the test-name fallback, which would otherwise
		// claim the nccl-named ones as network on the name alone.
		errorPatterns:    []string{"error importing", "image import timed out"},
		category:         ClassificationCategoryInfrastructure,
		severity:         "low",
		normalizedReason: "Container image import failure",
		rootCause:        "Image registry unreachable or download failed",
		confidence:       0.90,
	},
	{
		errorPatterns:    []string{"driver version mismatch", "driver incompatible", "module load"},
		category:         ClassificationCategorySoftware,
		severity:         "medium",
		normalizedReason: "Driver/software version mismatch",
		rootCause:        "Driver or software configuration issue",
		confidence:       0.85,
	},
	{
		errorPatterns:    []string{"storage", "fio", "iops below", "disk", "filesystem"},
		category:         ClassificationCategoryInfrastructure,
		severity:         "low",
		normalizedReason: "Storage performance issue",
		rootCause:        "Storage subsystem or I/O contention",
		confidence:       0.80,
	},
	{
		errorPatterns:    []string{"power supply", "power insufficient"},
		category:         ClassificationCategoryInfrastructure,
		severity:         "medium",
		normalizedReason: "Power supply issue",
		rootCause:        "Power delivery or capacity problem",
		confidence:       0.80,
	},
	{
		// Emitted when the harness produced no results at all: timeout, crash,
		// or missing results file. That is a test-harness fault, which the
		// canonical taxonomy files under software, and it does not clear on a
		// retest — the property the run-level rules key on. Not infrastructure,
		// which reads as an external dependency that recovers and answers
		// RETEST. Above the test-name fallback, which would claim these as
		// network on the name alone; below the specific-error rules so a real
		// hardware signal still wins.
		errorPatterns:    []string{"0/0 tests passed"},
		category:         ClassificationCategorySoftware,
		severity:         "medium",
		normalizedReason: "Screen test returned no test results",
		rootCause:        "Test harness failed to produce results; timeout or crash in the test framework",
		confidence:       0.90,
	},
	{
		// Test-name fallback for NCCL/NVLink/AllReduce when error_message
		// lacks the signal. Below the specific-error rules so
		// they claim co-occurring inputs first. Confidence 0.75 vs the
		// error-pattern NCCL rule's 0.85 because test_name alone is weaker.
		testPatterns:     []string{"nccl", "nvlink", "allreduce"},
		category:         ClassificationCategoryNetwork,
		severity:         "high",
		normalizedReason: "NCCL/NVLink communication test failure",
		rootCause:        "Test name indicates NCCL/NVLink/AllReduce communication; specific signal absent from error_message",
		confidence:       0.75,
	},
	{
		// Do not tighten — the test-name-only rule above owns the bare-exit-
		// code NCCL case; narrowing here re-introduces the
		// network → software regression.
		errorPatterns:    []string{"exit code: 1", "failed with exit code"},
		category:         ClassificationCategorySoftware,
		severity:         "medium",
		normalizedReason: "Test process exited with error",
		rootCause:        "Software error or misconfiguration",
		confidence:       0.60,
	},
	{
		errorPatterns:    []string{"output mismatch", "validation failed", "inference validation"},
		category:         ClassificationCategoryGPU,
		severity:         "high",
		normalizedReason: "Output validation failure",
		rootCause:        "GPU compute error during validation",
		confidence:       0.70,
	},
	{
		errorPatterns:    []string{"hw_drv_gpu", "gpu_compute_apps", "bar1", "gpu failed health", "gpu_temperature"},
		testPatterns:     []string{"healthcheck", "health_check"},
		category:         ClassificationCategoryGPU,
		severity:         "high",
		normalizedReason: "GPU sub-check failure in health check",
		rootCause:        "GPU hardware issue detected by health check",
		confidence:       0.80,
	},
	{
		errorPatterns:    []string{"hw_drv_net", "ib_devinfo", "ib_ber", "ib_port", "infiniband"},
		testPatterns:     []string{"healthcheck", "health_check"},
		category:         ClassificationCategoryNetwork,
		severity:         "high",
		normalizedReason: "Network hardware sub-check failure in health check",
		rootCause:        "InfiniBand/network hardware issue detected by health check",
		confidence:       0.80,
	},
	{
		// Short tokens "fs_" / "sw_sys" intentionally match healthcheck
		// sub-check name prefixes (sw_sys_fs_lustre, sw_sys_config_*,
		// fs_lustre, etc.) inside error text. Safe here because the rule is
		// gated on the healthcheck testPatterns below — outside that test
		// context the substrings would be too broad.
		errorPatterns:    []string{"sw_sys_fs_lustre", "lustre_network", "lustre mount", "scheduling", "node_scheduling", "fs_", "sw_sys"},
		testPatterns:     []string{"healthcheck", "health_check"},
		category:         ClassificationCategoryInfrastructure,
		severity:         "low",
		normalizedReason: "Infrastructure sub-check failure in health check",
		rootCause:        "Infrastructure issue, not hardware",
		confidence:       0.80,
	},
	{
		testPatterns:     []string{"healthcheck", "health_check"},
		category:         ClassificationCategoryHealth,
		severity:         "medium",
		normalizedReason: "Health check failure",
		rootCause:        "Health check failed, specific cause unclear",
		confidence:       0.60,
	},
	{
		// Last in the table: nothing else matches this input, so the rule
		// needs no priority (position is semantic in a first-match-wins list).
		// "DCGMI diag already running" is lock contention from overlapping
		// diagnostic invocations (concurrent validation/breakfix runs on the
		// same node) — an orchestration collision, never a hardware fault.
		// INFRASTRUCTURE for the same reason as the CUDA device-busy rule:
		// process contention is environment state, not node damage.
		errorPatterns:    []string{"dcgmi diag already running"},
		testPatterns:     []string{"dcgmi"},
		category:         ClassificationCategoryInfrastructure,
		severity:         "medium",
		normalizedReason: "DCGM diagnostic lock contention",
		rootCause:        "Another DCGM diagnostic held the node lock (overlapping validation or breakfix runs); retest after the concurrent run drains",
		confidence:       0.90,
	},
}

// Evidence bases for a classified failure. The exemption keys on these tokens
// rather than reason strings because the rule worth exempting reads
// "NCCL/NVLink communication test failure" while one that must keep vetoing
// reads "NVLink/NCCL communication failure": the same five words, reordered.
const (
	evidenceBasisAgent        = "agent"
	evidenceBasisErrorPattern = "error_pattern"
	evidenceBasisTestNameOnly = "test_name_only"
	evidenceBasisOperator     = "operator"
)

// effectiveCategory returns the category the run-level rules act on: the
// operator's when one has corrected the failure, the classifier's otherwise.
// Both columns are uppercase by CHECK constraint, so no normalisation.
func effectiveCategory(classificationCategory, operatorCategory *string) string {
	if operatorCategory != nil && *operatorCategory != "" {
		return *operatorCategory
	}
	if classificationCategory == nil {
		return ""
	}
	return *classificationCategory
}

// evidenceBasis reports how the category the rules act on was reached. An
// operator correction outranks any classifier evidence, so the weak-label
// exemption needs no separate clause carving corrections back out. A nil
// reason means the agent classified it and no rule fired.
func evidenceBasis(normalizedReason, operatorCategory *string) string {
	if operatorCategory != nil && *operatorCategory != "" {
		return evidenceBasisOperator
	}
	if normalizedReason == nil {
		return evidenceBasisAgent
	}
	for _, retired := range testNameOnlyHardwareReasonHistory {
		if *normalizedReason == retired {
			return evidenceBasisTestNameOnly
		}
	}
	return evidenceBasisErrorPattern
}

// testNameOnlyHardwareReasonHistory lists every normalizedReason the
// test-name-only hardware rule above has carried, oldest first, current last.
// All of them resolve to evidenceBasisTestNameOnly: classification rows are
// write-once and never backfilled, so a row labelled under a previous name
// keeps it forever and is the same weak test-name-only evidence.
//
// Renaming that rule means APPENDING here, never editing an entry in place.
// Editing one leaves the rows that still carry it resolving to
// evidenceBasisErrorPattern, which reads as evidence the rule never had.
var testNameOnlyHardwareReasonHistory = []string{
	"Multi-node communication test failure",
	"NCCL/NVLink communication test failure",
}
