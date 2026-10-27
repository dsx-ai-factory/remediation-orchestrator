// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package classifiertest

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestGoldenFailureJSONRoundTrip(t *testing.T) {
	in := GoldenFailure{
		ErrorMessage:     "NCCL loopback test failed - transport configuration issue",
		TestName:         "single_node_nccl_loopback",
		Hostname:         "node-001",
		ExpectedCategory: "network",
		Source:           "cluster-a",
		Notes:            "rule 4 NCCL transport hit",
		PassCriteria:     &PassCriteria{ConfidenceMin: 0.85},
	}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var out GoldenFailure
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !reflect.DeepEqual(out, in) {
		t.Errorf("round-trip mismatch: got %+v, want %+v", out, in)
	}
}

func TestLoadGoldenFailuresSkipsWhenFixtureAbsent(t *testing.T) {
	// LoadGoldenFailures must call t.Skipf for missing fixtures, which
	// invokes runtime.Goexit and unwinds the test goroutine. Goexit runs
	// deferreds during unwind, so the deferred closure below captures the
	// inner sub-test's skip state. If the loader stops honoring
	// fs.ErrNotExist (e.g., returns nil silently), the inner Errorf fires
	// and the captured Skipped() is false — both surface the regression.
	var subWasSkipped bool
	t.Run("missing-fixture", func(st *testing.T) {
		defer func() { subWasSkipped = st.Skipped() }()
		_ = LoadGoldenFailures(st, "ghost-not-present")
		st.Errorf("LoadGoldenFailures returned without invoking t.Skipf for fs.ErrNotExist")
	})
	if !subWasSkipped {
		t.Errorf("inner sub-test not skipped; LoadGoldenFailures may have stopped honoring fs.ErrNotExist")
	}
}

func TestLoadGoldenFailuresHappyPath(t *testing.T) {
	dir := t.TempDir()
	writeTestFixture(t, dir, "synthetic", []GoldenFailure{
		{TestName: "fake_test", ErrorMessage: "fake err", ExpectedCategory: "network", Source: "synthetic"},
	})
	failures := loadGoldenFailuresFrom(t, dir, "synthetic")
	if len(failures) != 1 {
		t.Fatalf("got %d failures, want 1", len(failures))
	}
	if failures[0].ExpectedCategory != "network" {
		t.Errorf("got %q, want network", failures[0].ExpectedCategory)
	}
}

func TestAccuracyReportShape(t *testing.T) {
	r := AccuracyReport{
		Overall: 0.92,
		PerCategory: map[string]CategoryMetrics{
			"network": {Precision: 0.95, Recall: 0.88, TruePositive: 8, FalsePositive: 0, FalseNegative: 1},
		},
		ConfusionMatrix: map[string]map[string]int{
			"network": {"network": 8, "memory": 1},
		},
		Total: 9,
	}
	if r.Overall < 0.9 || r.Overall > 1 {
		t.Errorf("Overall sentinel mismatch: %v", r.Overall)
	}
}

func TestClassificationShape(t *testing.T) {
	c := Classification{
		FailureCategory:  "network",
		FailureSeverity:  "high",
		NormalizedReason: "nccl_transport",
		LikelyRootCause:  "host resolution",
		Confidence:       0.85,
	}
	if c.FailureCategory == "" {
		t.Error("classification mandatory fields not exported")
	}
}

func TestMeasureAccuracyOverall(t *testing.T) {
	expected := []GoldenFailure{
		{ExpectedCategory: "network"},
		{ExpectedCategory: "network"},
		{ExpectedCategory: "memory"},
		{ExpectedCategory: "gpu"},
	}
	actual := []Classification{
		{FailureCategory: "network", Confidence: 0.85},
		{FailureCategory: "network", Confidence: 0.85},
		{FailureCategory: "gpu", Confidence: 0.85},
		{FailureCategory: "gpu", Confidence: 0.85},
	}
	r, err := MeasureAccuracy(actual, expected)
	if err != nil {
		t.Fatalf("MeasureAccuracy: %v", err)
	}
	if r.Total != 4 {
		t.Fatalf("Total = %d, want 4", r.Total)
	}
	if r.Overall != 0.75 {
		t.Errorf("Overall = %v, want 0.75", r.Overall)
	}
}

func TestMeasureAccuracyPerCategoryPrecisionRecall(t *testing.T) {
	expected := []GoldenFailure{
		{ExpectedCategory: "network"},
		{ExpectedCategory: "network"},
		{ExpectedCategory: "network"},
		{ExpectedCategory: "memory"},
	}
	actual := []Classification{
		{FailureCategory: "network", Confidence: 0.85},
		{FailureCategory: "network", Confidence: 0.85},
		{FailureCategory: "memory", Confidence: 0.85},
		{FailureCategory: "memory", Confidence: 0.85},
	}
	r, err := MeasureAccuracy(actual, expected)
	if err != nil {
		t.Fatalf("MeasureAccuracy: %v", err)
	}
	netw := r.PerCategory["network"]
	if netw.TruePositive != 2 || netw.FalseNegative != 1 || netw.FalsePositive != 0 {
		t.Errorf("network TP/FN/FP = %d/%d/%d, want 2/1/0",
			netw.TruePositive, netw.FalseNegative, netw.FalsePositive)
	}
	if netw.Precision != 1.0 {
		t.Errorf("network Precision = %v, want 1.0", netw.Precision)
	}
	if got := netw.Recall; math.Abs(got-2.0/3.0) > 1e-9 {
		t.Errorf("network Recall = %v, want %v (within 1e-9)", got, 2.0/3.0)
	}
}

func TestMeasureAccuracyConfidenceGate(t *testing.T) {
	expected := []GoldenFailure{
		{ExpectedCategory: "network", PassCriteria: &PassCriteria{ConfidenceMin: 0.80}},
	}
	actual := []Classification{
		{FailureCategory: "network", Confidence: 0.50},
	}
	r, err := MeasureAccuracy(actual, expected)
	if err != nil {
		t.Fatalf("MeasureAccuracy: %v", err)
	}
	if r.Overall != 0 {
		t.Errorf("Overall = %v, want 0 (confidence below floor)", r.Overall)
	}
	if got := r.ConfusionMatrix["network"]["<unclassified>"]; got != 1 {
		t.Errorf("<unclassified> count under confidence floor = %d, want 1", got)
	}
}

func TestMeasureAccuracyRejectsLengthMismatch(t *testing.T) {
	expected := []GoldenFailure{
		{ExpectedCategory: "network"},
		{ExpectedCategory: "memory"},
		{ExpectedCategory: "gpu"},
	}
	actual := []Classification{
		{FailureCategory: ""},
	}
	_, err := MeasureAccuracy(actual, expected)
	if err == nil {
		t.Fatal("expected error for length mismatch, got nil")
	}
	if !strings.Contains(err.Error(), "1") || !strings.Contains(err.Error(), "3") {
		t.Errorf("error must name both lengths: %v", err)
	}
}

func TestMeasureAccuracyEmptyFailureCategory(t *testing.T) {
	expected := []GoldenFailure{
		{ExpectedCategory: "network"},
	}
	actual := []Classification{
		{FailureCategory: ""},
	}
	r, err := MeasureAccuracy(actual, expected)
	if err != nil {
		t.Fatalf("MeasureAccuracy: %v", err)
	}
	if got := r.ConfusionMatrix["network"]["<unclassified>"]; got != 1 {
		t.Errorf("network empty-string unclassified count = %d, want 1", got)
	}
}

func TestMeasureAccuracyEmptyInput(t *testing.T) {
	r, err := MeasureAccuracy(nil, nil)
	if err != nil {
		t.Fatalf("MeasureAccuracy: %v", err)
	}
	if r.Total != 0 || r.Overall != 0 {
		t.Errorf("empty input: Total=%d Overall=%v, want 0/0", r.Total, r.Overall)
	}
}

// writeTestFixture writes a JSON fixture under <dir>/<cluster>.json,
// keyed off <dir> so synthetic fixtures land in t.TempDir() rather than
// the committed testdata/golden directory.
func writeTestFixture(t *testing.T, dir, cluster string, entries []GoldenFailure) {
	t.Helper()
	path := filepath.Join(dir, cluster+".json")
	raw, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
}
