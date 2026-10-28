// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package v3

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	schemav3 "github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/3.0.0"
)

// levelRank orders criterion levels by how much a failure matters. A missing
// level counts as BLOCKING, as the schema defines.
func levelRank(level string) int {
	switch level {
	case "", schemav3.LevelBlocking:
		return 3
	case schemav3.LevelWarning:
		return 2
	default:
		return 1
	}
}

// resultMetrics maps a result's metrics. Threshold and pass/fail data come from
// the evaluation whose criterion names the metric. The hostname is set only
// when the result ran on exactly one host, since a multi-host measurement
// belongs to the group.
func resultMetrics(r *schemav3.Result, hosts []string, occurredAt *time.Time) ([]parser.ParsedMetric, error) {
	var hostname *string
	if len(hosts) == 1 {
		hostname = &hosts[0]
	}
	out := make([]parser.ParsedMetric, 0, len(r.Metrics))
	for _, m := range r.Metrics {
		text, numeric, valueType, err := metricValue(m.Value)
		if err != nil {
			return nil, fmt.Errorf("metric %q: %w", m.Name, err)
		}
		pm := parser.ParsedMetric{
			Hostname:     hostname,
			MetricName:   m.Name,
			ValueText:    text,
			ValueNumeric: numeric,
			ValueType:    valueType,
			OccurredAt:   occurredAt,
		}
		if m.Unit != "" {
			unit := m.Unit
			pm.Unit = &unit
		}
		if ev := pickEvaluation(r, m.Name); ev != nil {
			pm.ThresholdMin, pm.ThresholdMax = thresholds(ev.Criterion)
			passed := ev.Outcome == schemav3.OutcomePass
			pm.Passed = &passed
		}
		out = append(out, pm)
	}
	return out, nil
}

// pickEvaluation chooses among several criteria reading the same metric. The
// stored thresholds come from the one whose failure matters most.
func pickEvaluation(r *schemav3.Result, name string) *schemav3.Evaluation {
	if r.Verdict == nil {
		return nil
	}
	var best *schemav3.Evaluation
	for i := range r.Verdict.Evaluations {
		ev := &r.Verdict.Evaluations[i]
		if criterionMetricName(ev.Criterion) != name {
			continue
		}
		if best == nil || levelRank(ev.Criterion.Level) > levelRank(best.Criterion.Level) {
			best = ev
		}
	}
	return best
}

// criterionMetricName accepts both criterion forms. A dispatch can only name the
// metric, while a returned record embeds the measurement it read.
func criterionMetricName(c schemav3.Criterion) string {
	if c.MetricName != "" {
		return c.MetricName
	}
	if c.Metric != nil {
		return c.Metric.Name
	}
	return ""
}

// thresholds maps a criterion to the stored bounds. EQ, NE and OUT have no
// single bound that fits a min/max pair, and a non-numeric limit has none at
// all, so those leave both nil.
func thresholds(c schemav3.Criterion) (min, max *float64) {
	switch c.Operation {
	case schemav3.OperationIN:
		return c.Min, c.Max
	case schemav3.OperationGE, schemav3.OperationGT:
		if l, ok := c.Limit.(float64); ok {
			return &l, nil
		}
	case schemav3.OperationLE, schemav3.OperationLT:
		if l, ok := c.Limit.(float64); ok {
			return nil, &l
		}
	}
	return nil, nil
}

// metricValue classifies a decoded JSON metric value. Booleans store numeric 1
// or 0, matching v2. Objects and arrays are kept as compact JSON text.
func metricValue(v any) (text string, numeric *float64, valueType string, err error) {
	switch x := v.(type) {
	case nil:
		return "", nil, "", fmt.Errorf("metric value is null")
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return "", nil, "", fmt.Errorf("metric value is non-finite (%v), which cannot be stored", x)
		}
		return strconv.FormatFloat(x, 'f', -1, 64), &x, "number", nil
	case bool:
		n := 0.0
		if x {
			n = 1
		}
		return strconv.FormatBool(x), &n, "boolean", nil
	case string:
		return x, nil, "string", nil
	default:
		b, mErr := json.Marshal(x)
		if mErr != nil {
			return "", nil, "", fmt.Errorf("failed to encode metric value: %w", mErr)
		}
		return string(b), nil, "string", nil
	}
}
