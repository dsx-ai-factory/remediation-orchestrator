// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package v3

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser/internal/fixtures"
	schemav3 "github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/3.0.0"
)

func loadRaw(t *testing.T, file string) *schemav3.RawResult {
	t.Helper()
	data := fixtures.LoadSchemaFixture(t, "3.0.0", "results/"+file)
	var raw schemav3.RawResult
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal %s: %v", file, err)
	}
	return &raw
}

func TestMetricValue(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		in        any
		text      string
		numeric   *float64
		valueType string
		wantErr   bool
	}{
		{"number", 142.6, "142.6", ptrF(142.6), "number", false},
		{"integral number", float64(240), "240", ptrF(240), "number", false},
		{"true", true, "true", ptrF(1), "boolean", false},
		{"false", false, "false", ptrF(0), "boolean", false},
		{"string", "ok", "ok", nil, "string", false},
		{"object", map[string]any{"a": 1}, `{"a":1}`, nil, "string", false},
		{"array", []any{1.0, "x"}, `[1,"x"]`, nil, "string", false},
		{"nil", nil, "", nil, "", true},
		{"nan", math.NaN(), "", nil, "", true},
		{"inf", math.Inf(1), "", nil, "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			text, numeric, vt, err := metricValue(tc.in)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if tc.wantErr {
				return
			}
			if text != tc.text || vt != tc.valueType {
				t.Errorf("got (%q, %q), want (%q, %q)", text, vt, tc.text, tc.valueType)
			}
			if (numeric == nil) != (tc.numeric == nil) || (numeric != nil && *numeric != *tc.numeric) {
				t.Errorf("numeric = %v, want %v", numeric, tc.numeric)
			}
		})
	}
}

func ptrF(f float64) *float64 { return &f }

func TestThresholds(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		c        schemav3.Criterion
		min, max *float64
	}{
		{"GE", schemav3.Criterion{Operation: "GE", Limit: 5.0}, ptrF(5), nil},
		{"GT", schemav3.Criterion{Operation: "GT", Limit: 5.0}, ptrF(5), nil},
		{"LE", schemav3.Criterion{Operation: "LE", Limit: 7.0}, nil, ptrF(7)},
		{"LT", schemav3.Criterion{Operation: "LT", Limit: 7.0}, nil, ptrF(7)},
		{"IN", schemav3.Criterion{Operation: "IN", Min: ptrF(1), Max: ptrF(9)}, ptrF(1), ptrF(9)},
		{"EQ", schemav3.Criterion{Operation: "EQ", Limit: 3.0}, nil, nil},
		{"NE", schemav3.Criterion{Operation: "NE", Limit: 3.0}, nil, nil},
		{"OUT", schemav3.Criterion{Operation: "OUT", Min: ptrF(1), Max: ptrF(9)}, nil, nil},
		{"string limit", schemav3.Criterion{Operation: "GE", Limit: "GOOD"}, nil, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			min, max := thresholds(tc.c)
			if (min == nil) != (tc.min == nil) || (min != nil && *min != *tc.min) {
				t.Errorf("min = %v, want %v", min, tc.min)
			}
			if (max == nil) != (tc.max == nil) || (max != nil && *max != *tc.max) {
				t.Errorf("max = %v, want %v", max, tc.max)
			}
		})
	}
}

func TestResultMetrics_EmbeddedCriterionMetric(t *testing.T) {
	t.Parallel()
	raw := loadRaw(t, "veracity_mnst_bisection.json")
	r := &raw.Results[0]
	ms, err := resultMetrics(r, resultHosts(r.Targets), nil)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, m := range ms {
		if m.MetricName != "algbw" {
			continue
		}
		found = true
		if m.ThresholdMin == nil || *m.ThresholdMin != 240 || m.ThresholdMax != nil {
			t.Errorf("thresholds = %v, %v, want 240, nil", m.ThresholdMin, m.ThresholdMax)
		}
		if m.Passed == nil || *m.Passed {
			t.Errorf("Passed = %v, want false", m.Passed)
		}
		if m.Hostname != nil {
			t.Errorf("Hostname = %q, want nil", *m.Hostname)
		}
	}
	if !found {
		t.Fatal("algbw metric not found")
	}
}

func TestResultMetrics_LevelPrecedence(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		levels [2]string
		limits [2]float64
		want   float64
	}{
		{"blocking over info", [2]string{"INFO", "BLOCKING"}, [2]float64{1, 2}, 2},
		{"warning over info", [2]string{"INFO", "WARNING"}, [2]float64{1, 2}, 2},
		{"blocking over warning", [2]string{"WARNING", "BLOCKING"}, [2]float64{1, 2}, 2},
		{"missing level counts as blocking", [2]string{"WARNING", ""}, [2]float64{1, 2}, 2},
		{"first wins on tie", [2]string{"WARNING", "WARNING"}, [2]float64{1, 2}, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ev := func(level string, limit float64) schemav3.Evaluation {
				return schemav3.Evaluation{
					Outcome:   "PASS",
					Criterion: schemav3.Criterion{MetricName: "m", Operation: "GE", Limit: limit, Level: level},
				}
			}
			r := &schemav3.Result{
				Metrics: []schemav3.Metric{{Name: "m", Value: 3.0}},
				Verdict: &schemav3.Verdict{Evaluations: []schemav3.Evaluation{
					ev(tc.levels[0], tc.limits[0]), ev(tc.levels[1], tc.limits[1]),
				}},
			}
			ms, err := resultMetrics(r, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(ms) != 1 || ms[0].ThresholdMin == nil || *ms[0].ThresholdMin != tc.want {
				t.Fatalf("ThresholdMin = %v, want %v", ms[0].ThresholdMin, tc.want)
			}
		})
	}
}

func TestResultMetrics_Uncriteria(t *testing.T) {
	t.Parallel()
	raw := loadRaw(t, "veracity_snst.json")
	r := &raw.Results[0]
	ms, err := resultMetrics(r, resultHosts(r.Targets), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range ms {
		if m.MetricName != "exit_code" {
			continue
		}
		if m.Passed != nil || m.ThresholdMin != nil || m.ThresholdMax != nil {
			t.Errorf("want nil passed and thresholds, got %v %v %v", m.Passed, m.ThresholdMin, m.ThresholdMax)
		}
		if m.Hostname == nil || *m.Hostname != "n-01" {
			t.Errorf("Hostname = %v, want n-01", m.Hostname)
		}
		return
	}
	t.Fatal("exit_code metric not found")
}

func TestResultMetrics_Fields(t *testing.T) {
	t.Parallel()
	end := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	r := &schemav3.Result{Metrics: []schemav3.Metric{{Name: "m", Value: 1.5, Unit: "GB/s"}}}
	ms, err := resultMetrics(r, nil, &end)
	if err != nil {
		t.Fatal(err)
	}
	m := ms[0]
	if m.Unit == nil || *m.Unit != "GB/s" || m.OccurredAt == nil || !m.OccurredAt.Equal(end) ||
		m.ExpectedValue != nil || m.ValueDelta != nil || m.ValueText != "1.5" || m.ValueType != "number" {
		t.Errorf("unexpected metric %+v", m)
	}
	if _, err := resultMetrics(&schemav3.Result{Metrics: []schemav3.Metric{{Name: "x"}}}, nil, nil); err == nil {
		t.Error("nil value: want error")
	}
}
