// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package classifiertest

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// GoldenFailure is one hand-labeled, anonymized failure entry in the
// golden dataset — the inputs a classifier sees plus the ground-truth
// label it's graded against. PassCriteria carries the tunable threshold
// policy separately so curator label changes and threshold-tightening
// changes can move independently. A nil PassCriteria means no policy
// gate (any confidence accepted). Source values are free-form curator
// labels (cluster-a / cluster-b / cluster-c) not enum-validated.
type GoldenFailure struct {
	ErrorMessage     string        `json:"error_message"`
	TestName         string        `json:"test_name"`
	Hostname         string        `json:"hostname"`
	ExpectedCategory string        `json:"expected_category"`
	Source           string        `json:"source"`
	Notes            string        `json:"notes,omitempty"`
	PassCriteria     *PassCriteria `json:"pass_criteria,omitempty"`
}

// PassCriteria is the curator's threshold policy for one GoldenFailure
// entry. ConfidenceMin is the minimum classifier confidence that counts
// as a recall-credit match; right-category predictions below this fold
// into the synthetic "<unclassified>" bucket. Shape mirrors the
// project's RawMetric.PassCriteria authored-JSON pattern at
// validation/schemas/2.0.0/types.go.
type PassCriteria struct {
	ConfidenceMin float64 `json:"confidence_min,omitempty"`
}

// LoadGoldenFailures reads testdata/golden/<cluster>.json and returns the
// labeled entries. When the fixture file does not exist, the test is
// skipped (path appears in the skip message) so packages can ship the
// accuracy gate before the curator finishes a particular cluster. Any
// non-NotExist error or malformed JSON aborts the test via t.Fatal.
func LoadGoldenFailures(t *testing.T, cluster string) []GoldenFailure {
	t.Helper()
	return loadGoldenFailuresFrom(t, filepath.Join("testdata", "golden"), cluster)
}

// loadGoldenFailuresFrom reads <dir>/<cluster>.json and returns the labeled
// entries. The split from LoadGoldenFailures lets harness self-tests pass
// t.TempDir() and avoid polluting the committed testdata directory with
// synthetic fixtures.
func loadGoldenFailuresFrom(t *testing.T, dir, cluster string) []GoldenFailure {
	t.Helper()
	path := filepath.Join(dir, cluster+".json")
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		t.Skipf("golden fixture %s not present yet; gate engages once it lands", path)
		return nil
	} else if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var failures []GoldenFailure
	if err := json.Unmarshal(raw, &failures); err != nil {
		t.Fatalf("unmarshal %s: %v", path, err)
	}
	return failures
}
