// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package v3

import (
	"context"
	"reflect"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser/internal/fixtures"
	schemav3 "github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/3.0.0"
)

func TestResultArtifactIDs(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		r    schemav3.Result
		want []string
	}{
		{"none", schemav3.Result{}, nil},
		{"result only", schemav3.Result{ArtifactIDs: []string{"a", "b"}}, []string{"a", "b"}},
		{
			"evidence appended and deduplicated",
			schemav3.Result{
				ArtifactIDs: []string{"a"},
				Metrics: []schemav3.Metric{
					{Name: "m1", Value: 1.0, Evidence: &schemav3.Evidence{ArtifactIDs: []string{"b", "a"}}},
					{Name: "m2", Value: 1.0, Evidence: &schemav3.Evidence{ArtifactIDs: []string{"c", "b"}}},
				},
			},
			[]string{"a", "b", "c"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := resultArtifactIDs(&tc.r); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRecordArtifacts(t *testing.T) {
	t.Parallel()
	got := recordArtifacts([]schemav3.Artifact{
		{ArtifactID: "id", Name: "n", LocationURI: "s3://b/k", ArtifactType: "LOG"},
	})
	if len(got) != 1 || got[0].ArtifactID != "id" || got[0].Name != "n" ||
		got[0].Location != "s3://b/k" || got[0].Type != "LOG" {
		t.Errorf("got %+v", got)
	}
	dup := recordArtifacts([]schemav3.Artifact{
		{ArtifactID: "id", Name: "first"},
		{ArtifactID: "other", Name: "x"},
		{ArtifactID: "id", Name: "second"},
	})
	if len(dup) != 2 || dup[0].Name != "first" || dup[1].ArtifactID != "other" {
		t.Errorf("duplicate ID: got %+v, want first kept and repeat dropped", dup)
	}
	if recordArtifacts(nil) != nil {
		t.Error("nil input should yield nil")
	}
}

func TestParse_Artifacts(t *testing.T) {
	t.Parallel()
	data := fixtures.LoadSchemaFixture(t, "3.0.0", "results/veracity_snst.json")
	res, err := NewParser().Parse(context.Background(), data, "run-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Artifacts) != 2 {
		t.Fatalf("Artifacts = %d, want 2", len(res.Artifacts))
	}
	want := "8f14e45f-ea0a-4d3b-9c1a-77b2f0c1e5a1"
	found := false
	for _, id := range res.Results[2].ArtifactIDs {
		found = found || id == want
	}
	if !found {
		t.Errorf("row 2 ArtifactIDs = %v, want to contain %s", res.Results[2].ArtifactIDs, want)
	}
	if len(res.Results[2].Metrics) == 0 {
		t.Error("row 2 has no metrics wired")
	}
}
