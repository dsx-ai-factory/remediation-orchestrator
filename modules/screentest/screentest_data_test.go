// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

func TestInsertScreenTestRun(t *testing.T) {
	t.Parallel()

	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()

	tests := []struct {
		name    string
		run     ScreenTestRun
		wantErr bool
	}{
		{
			name: "valid run",
			run: ScreenTestRun{
				WorkflowID:     "test-workflow-id",
				RunID:          "test-run-id",
				ScriptName:     "test-script-name",
				EntrypointName: "test-entrypoint-name",
				NodeSelection: &NodeSelectionConfig{
					ExplicitNodes: []string{"test-node-1", "test-node-2"},
				},
				MaxParallelTests: 10,
				FixedPhaseConfigs: []FixedPhaseConfig{
					{
						PhaseName: "test-phase-name",
						PhaseType: "test-phase-type",
						PhaseSettings: map[string]any{
							"test-setting": "test-value",
						},
					},
				},
				SieveConfig: &SieveConfig{
					SieveEnabled: true,
				},
				LaunchArgs: map[string]any{
					"test-arg": "test-value",
				},
				Tags:        []string{"test-tag-1", "test-tag-2"},
				RequestedBy: "test-user",
				CreatedAt:   time.Now(),
				UpdatedAt:   time.Now(),
			},
			wantErr: false,
		},
		{
			name: "too many tags",
			run: ScreenTestRun{
				WorkflowID:     "test-workflow-id-2",
				RunID:          "test-run-id-2",
				ScriptName:     "test-script-name",
				EntrypointName: "test-entrypoint-name",
				NodeSelection:  &NodeSelectionConfig{ExplicitNodes: []string{"test-node"}},
				RequestedBy:    "test-user",
				Tags:           makeTags(MaxTagsPerRun + 1),
			},
			wantErr: true,
		},
		{
			name: "exactly at tag limit",
			run: ScreenTestRun{
				WorkflowID:     "test-workflow-id-3",
				RunID:          "test-run-id-3",
				ScriptName:     "test-script-name",
				EntrypointName: "test-entrypoint-name",
				NodeSelection:  &NodeSelectionConfig{ExplicitNodes: []string{"test-node"}},
				RequestedBy:    "test-user",
				Tags:           makeTags(MaxTagsPerRun),
			},
			wantErr: false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := Insert(t.Context(), db, &test.run)
			if test.wantErr {
				if err == nil {
					t.Fatal("expected error but got none")
				}
				return
			}

			if err != nil {
				t.Fatalf("expected no error but got: %v", err)
			}

			got, err := GetScreenTestRun(t.Context(), db, test.run.RunID)
			if err != nil {
				t.Fatalf("failed to get screentest run: %v", err)
			}

			if got.WorkflowID != test.run.WorkflowID {
				t.Fatalf("expected workflow ID %s but got %s", test.run.WorkflowID, got.WorkflowID)
			}
			if got.RunID != test.run.RunID {
				t.Fatalf("expected run ID %s but got %s", test.run.RunID, got.RunID)
			}
			if got.ScriptName != test.run.ScriptName {
				t.Fatalf("expected script name %s but got %s", test.run.ScriptName, got.ScriptName)
			}
			if got.EntrypointName != test.run.EntrypointName {
				t.Fatalf("expected entrypoint name %s but got %s", test.run.EntrypointName, got.EntrypointName)
			}
			if got.MaxParallelTests != test.run.MaxParallelTests {
				t.Fatalf("expected max parallel tests %d but got %d", test.run.MaxParallelTests, got.MaxParallelTests)
			}
			if !reflect.DeepEqual(got.NodeSelection, test.run.NodeSelection) {
				t.Errorf("expected node selection %+v but got %+v", test.run.NodeSelection, got.NodeSelection)
			}
			if !reflect.DeepEqual(got.FixedPhaseConfigs, test.run.FixedPhaseConfigs) {
				t.Errorf("expected fixed phase configs %+v but got %+v", test.run.FixedPhaseConfigs, got.FixedPhaseConfigs)
			}
			if !reflect.DeepEqual(got.SieveConfig, test.run.SieveConfig) {
				t.Errorf("expected sieve config %+v but got %+v", test.run.SieveConfig, got.SieveConfig)
			}
			if !reflect.DeepEqual(got.LaunchArgs, test.run.LaunchArgs) {
				t.Errorf("expected launch args %+v but got %+v", test.run.LaunchArgs, got.LaunchArgs)
			}
			if !reflect.DeepEqual(got.Tags, test.run.Tags) {
				t.Fatalf("expected tags %+v but got %+v", test.run.Tags, got.Tags)
			}
			if got.RequestedBy != test.run.RequestedBy {
				t.Fatalf("expected requested_by %s but got %s", test.run.RequestedBy, got.RequestedBy)
			}
			if got.CreatedAt.Sub(test.run.CreatedAt).Abs() > time.Second {
				t.Fatalf("expected created at %s but got %s", test.run.CreatedAt, got.CreatedAt)
			}
			if got.UpdatedAt.Sub(test.run.UpdatedAt).Abs() > time.Second {
				t.Fatalf("expected updated at %s but got %s", test.run.UpdatedAt, got.UpdatedAt)
			}
		})
	}
}

func getAllTags(t *testing.T, db pgConn) []string {
	t.Helper()

	rows, err := db.Query(t.Context(), "SELECT value FROM screentest_tags ORDER BY value")
	if err != nil {
		t.Error(err)
	}
	tags, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Error(err)
	}
	return tags
}

func TestCaseInsensitiveTags(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	ctx := t.Context()

	// insert some tags
	insertTagsQry := `INSERT INTO screentest_tags (tenant_uuid, value) VALUES ($1, $2)`
	_, err := db.Exec(ctx, insertTagsQry, tenant.DefaultTenantUUID, "test-tag-1")
	if err != nil {
		t.Fatalf("failed to insert tags: %v", err)
	}

	// get the tags
	getTagsQry := `SELECT value FROM screentest_tags WHERE value = $1`
	rows, err := db.Query(ctx, getTagsQry, "TeSt-TaG-1")
	if err != nil {
		t.Fatalf("failed to get tags: %v", err)
	}
	defer rows.Close()

	if !rows.Next() {
		t.Fatalf("tag not found")
	}
	var readTag string
	err = rows.Scan(&readTag)
	if err != nil {
		t.Fatalf("failed to scan tag: %v", err)
	}
	if readTag != "test-tag-1" {
		t.Fatalf("expected tag to be test-tag-1 but got %s", readTag)
	}
}

func DeleteScreenTestRun(ctx context.Context, db *pgxpool.Pool, runID string) error {
	if runID == "" {
		return errors.New("runID is required")
	}

	query := `
		DELETE FROM screentest_runs WHERE run_id = $1
	`
	_, err := db.Exec(ctx, query, runID)
	return err
}

func TestUpdateTags(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	ctx := t.Context()

	// insert a screen test run
	run := &ScreenTestRun{
		WorkflowID:  "test-workflow-id",
		RunID:       "test-run-id",
		Tags:        []string{"tag1", "tag2"},
		RequestedBy: "test-user",
		NodeSelection: &NodeSelectionConfig{
			ExplicitNodes: []string{"test-node"},
		},
	}
	err := Insert(ctx, db, run)
	if err != nil {
		t.Fatalf("failed to insert screen test run: %v", err)
	}

	retrievedRun, err := GetScreenTestRun(ctx, db, run.RunID)
	if err != nil {
		t.Fatalf("failed to get screen test run: %v", err)
	}
	if !slices.Equal(retrievedRun.Tags, []string{"tag1", "tag2"}) {
		t.Fatalf("expected tags %v, got %v", []string{"tag1", "tag2"}, retrievedRun.Tags)
	}

	// update the tags
	err = UpdateScreenTestRunTags(ctx, db, run.RunID, []string{"tag3", "tag4"})
	if err != nil {
		t.Fatalf("failed to update screen test run tags: %v", err)
	}

	retrievedRun, err = GetScreenTestRun(ctx, db, run.RunID)
	if err != nil {
		t.Fatalf("failed to get screen test run: %v", err)
	}
	if !slices.Equal(retrievedRun.Tags, []string{"tag3", "tag4"}) {
		t.Fatalf("expected tags %v, got %v", []string{"tag3", "tag4"}, retrievedRun.Tags)
	}
}

func TestOrphanedTagCleanup_MultipleRunsShareTag(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	ctx := t.Context()

	// Create 3 runs that all share a common tag
	runs := []*ScreenTestRun{
		{WorkflowID: "wf-1", RunID: "run-1", Tags: []string{"common-tag", "unique-1"}, RequestedBy: "test-user", NodeSelection: &NodeSelectionConfig{ExplicitNodes: []string{"test-node"}}},
		{WorkflowID: "wf-2", RunID: "run-2", Tags: []string{"common-tag", "unique-2"}, RequestedBy: "test-user", NodeSelection: &NodeSelectionConfig{ExplicitNodes: []string{"test-node"}}},
		{WorkflowID: "wf-3", RunID: "run-3", Tags: []string{"common-tag", "unique-3"}, RequestedBy: "test-user", NodeSelection: &NodeSelectionConfig{ExplicitNodes: []string{"test-node"}}},
	}

	for _, run := range runs {
		if err := Insert(ctx, db, run); err != nil {
			t.Fatalf("failed to insert run %s: %v", run.RunID, err)
		}
	}

	// Remove common-tag from run-1 only
	err := UpdateScreenTestRunTags(ctx, db, "run-1", []string{"unique-1"})
	if err != nil {
		t.Fatalf("failed to update tags: %v", err)
	}

	// common-tag should still exist (referenced by run-2 and run-3)
	allTags := getAllTags(t, db)

	if !slices.Contains(allTags, "common-tag") {
		t.Fatalf("common-tag should still exist since run-2 and run-3 reference it, got: %v", allTags)
	}

	// Remove common-tag from run-2
	err = UpdateScreenTestRunTags(ctx, db, "run-2", []string{"unique-2"})
	if err != nil {
		t.Fatalf("failed to update tags: %v", err)
	}

	// common-tag should still exist (referenced by run-3)
	allTags = getAllTags(t, db)

	if !slices.Contains(allTags, "common-tag") {
		t.Fatalf("common-tag should still exist since run-3 references it, got: %v", allTags)
	}

	// Remove common-tag from run-3 (last reference)
	err = UpdateScreenTestRunTags(ctx, db, "run-3", []string{"unique-3"})
	if err != nil {
		t.Fatalf("failed to update tags: %v", err)
	}

	// Now common-tag should be garbage collected
	allTags = getAllTags(t, db)

	if slices.Contains(allTags, "common-tag") {
		t.Fatalf("common-tag should have been garbage collected, got: %v", allTags)
	}

	// unique tags should still exist
	for _, tag := range []string{"unique-1", "unique-2", "unique-3"} {
		if !slices.Contains(allTags, tag) {
			t.Fatalf("tag %s should still exist, got: %v", tag, allTags)
		}
	}
}

func TestOrphanedTagCleanup_UpdateTags(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	ctx := t.Context()

	// Create a run with initial tags
	run := &ScreenTestRun{
		WorkflowID:    "wf-1",
		RunID:         "run-1",
		Tags:          []string{"keep-tag", "remove-tag"},
		RequestedBy:   "test-user",
		NodeSelection: &NodeSelectionConfig{ExplicitNodes: []string{"test-node"}},
	}

	if err := Insert(ctx, db, run); err != nil {
		t.Fatalf("failed to insert run: %v", err)
	}

	// Update to keep one tag and add a new one
	err := UpdateScreenTestRunTags(ctx, db, "run-1", []string{"keep-tag", "add-tag"})
	if err != nil {
		t.Fatalf("failed to update tags: %v", err)
	}

	allTags := getAllTags(t, db)

	if len(allTags) != 2 {
		t.Fatalf("expected 2 tags, got %d: %v", len(allTags), allTags)
	}

	if slices.Contains(allTags, "remove-tag") {
		t.Fatalf("remove-tag should have been garbage collected, got: %v", allTags)
	}

	for _, tag := range []string{"keep-tag", "add-tag"} {
		if !slices.Contains(allTags, tag) {
			t.Fatalf("tag %s should exist, got: %v", tag, allTags)
		}
	}
}

func TestAddHostnamesToRun(t *testing.T) {
	t.Parallel()

	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	ctx := context.Background()

	// Create a test run to use for successful cases
	testRun := &ScreenTestRun{
		WorkflowID:     "test-workflow-id",
		RunID:          "test-run-id",
		ScriptName:     "test-script",
		EntrypointName: "test-entrypoint",
		NodeSelection: &NodeSelectionConfig{
			ExplicitNodes: []string{"test-node"},
		},
		RequestedBy:      "test-user",
		MaxParallelTests: 1,
		CreatedAt:        time.Now(),
		UpdatedAt:        time.Now(),
	}

	if err := Insert(ctx, db, testRun); err != nil {
		t.Fatalf("failed to insert test run: %v", err)
	}

	tests := []struct {
		name      string
		runID     string
		hostnames []string
		wantErr   bool
	}{
		{
			name:      "single hostname",
			runID:     testRun.RunID,
			hostnames: []string{"host1"},
			wantErr:   false,
		},
		{
			name:      "multiple hostnames",
			runID:     testRun.RunID,
			hostnames: []string{"host2", "host3", "host4"},
			wantErr:   false,
		},
		{
			name:      "empty hostnames slice",
			runID:     testRun.RunID,
			hostnames: []string{},
			wantErr:   false,
		},
		{
			name:      "non-existent run ID",
			runID:     "non-existent-run-id",
			hostnames: []string{"host5"},
			wantErr:   true,
		},
		{
			name:      "duplicate hostnames -- violates pkey constraint",
			runID:     testRun.RunID,
			hostnames: []string{"host1", "host1"},
			wantErr:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := AddNodesToRun(ctx, db, tt.runID, tt.hostnames)

			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error but got none")
				}
				return
			}

			if err != nil {
				t.Fatalf("expected no error but got: %v", err)
			}

			// Verify the hostnames were actually inserted
			query := `SELECT hostname FROM screentest_runs_nodes WHERE run_id = $1 ORDER BY hostname`
			rows, err := db.Query(ctx, query, tt.runID)
			if err != nil {
				t.Fatalf("failed to query hostnames: %v", err)
			}

			insertedHostnames, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				t.Fatalf("failed to collect hostnames: %v", err)
			}

			if len(insertedHostnames) != len(tt.hostnames) {
				t.Fatalf("expected %d hostnames but got %d", len(tt.hostnames), len(insertedHostnames))
			}

			// Verify each hostname was inserted correctly
			for i, hostname := range tt.hostnames {
				if insertedHostnames[i] != hostname {
					t.Errorf("expected hostname %s at position %d but got %s", hostname, i, insertedHostnames[i])
				}
			}

			// Clean up the inserted hostnames for the next test iteration
			_, err = db.Exec(ctx, `DELETE FROM screentest_runs_nodes WHERE run_id = $1`, tt.runID)
			if err != nil {
				t.Fatalf("failed to clean up hostnames: %v", err)
			}
		})
	}
}

func TestGetLatestRunForNode(t *testing.T) {
	t.Parallel()

	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	ctx := t.Context()

	now := time.Now()
	olderRun := &ScreenTestRun{
		WorkflowID:     "wf-older",
		RunID:          "run-older",
		ScriptName:     "script-1",
		EntrypointName: "entrypoint-1",
		NodeSelection:  &NodeSelectionConfig{ExplicitNodes: []string{"test-node"}},
		Tags:           []string{"tag-a"},
		RequestedBy:    "test-user",
		CreatedAt:      now.Add(-2 * time.Hour),
		UpdatedAt:      now.Add(-2 * time.Hour),
	}
	newerRun := &ScreenTestRun{
		WorkflowID:     "wf-newer",
		RunID:          "run-newer",
		ScriptName:     "script-2",
		EntrypointName: "entrypoint-2",
		NodeSelection:  &NodeSelectionConfig{ExplicitNodes: []string{"test-node"}},
		Tags:           []string{"tag-b"},
		RequestedBy:    "test-user",
		CreatedAt:      now.Add(-1 * time.Hour),
		UpdatedAt:      now.Add(-1 * time.Hour),
	}
	otherRun := &ScreenTestRun{
		WorkflowID:     "wf-other",
		RunID:          "run-other",
		ScriptName:     "script-3",
		EntrypointName: "entrypoint-3",
		NodeSelection:  &NodeSelectionConfig{ExplicitNodes: []string{"test-node"}},
		RequestedBy:    "test-user",
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	for _, run := range []*ScreenTestRun{olderRun, newerRun, otherRun} {
		if err := Insert(ctx, db, run); err != nil {
			t.Fatalf("failed to insert run %s: %v", run.RunID, err)
		}
	}

	if err := AddNodesToRun(ctx, db, olderRun.RunID, []string{"shared-node", "old-only-node"}); err != nil {
		t.Fatalf("failed to add nodes to older run: %v", err)
	}
	if err := AddNodesToRun(ctx, db, newerRun.RunID, []string{"shared-node"}); err != nil {
		t.Fatalf("failed to add nodes to newer run: %v", err)
	}
	if err := AddNodesToRun(ctx, db, otherRun.RunID, []string{"other-node"}); err != nil {
		t.Fatalf("failed to add nodes to other run: %v", err)
	}

	t.Run("returns newest run for node in multiple runs", func(t *testing.T) {
		got, err := GetLatestRunForNode(ctx, db, "shared-node")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got == nil {
			t.Fatal("expected a run but got nil")
		}
		if got.RunID != newerRun.RunID {
			t.Errorf("expected run ID %s but got %s", newerRun.RunID, got.RunID)
		}
		if !slices.Equal(got.Tags, []string{"tag-b"}) {
			t.Errorf("expected tags %v but got %v", []string{"tag-b"}, got.Tags)
		}
	})

	t.Run("returns only run for node in single run", func(t *testing.T) {
		got, err := GetLatestRunForNode(ctx, db, "old-only-node")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got == nil {
			t.Fatal("expected a run but got nil")
		}
		if got.RunID != olderRun.RunID {
			t.Errorf("expected run ID %s but got %s", olderRun.RunID, got.RunID)
		}
	})

	t.Run("returns ErrNotFound for node not in any run", func(t *testing.T) {
		got, err := GetLatestRunForNode(ctx, db, "nonexistent-node")
		if err != ErrNotFound {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != nil {
			t.Errorf("expected nil but got run %s", got.RunID)
		}
	})

	t.Run("returns error for empty hostname", func(t *testing.T) {
		_, err := GetLatestRunForNode(ctx, db, "")
		if err == nil {
			t.Fatal("expected error for empty hostname but got nil")
		}
	})
}

func TestGetScreenTestRunsById(t *testing.T) {
	t.Parallel()

	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	ctx := context.Background()

	// Create test runs with different creation times to test ordering
	now := time.Now()
	run1 := &ScreenTestRun{
		WorkflowID:     "workflow-1",
		RunID:          "run-1",
		ScriptName:     "script-1",
		EntrypointName: "entrypoint-1",
		NodeSelection: &NodeSelectionConfig{
			ExplicitNodes: []string{"node-1", "node-2"},
		},
		MaxParallelTests: 5,
		FixedPhaseConfigs: []FixedPhaseConfig{
			{
				PhaseName: "phase-1",
				PhaseType: "type-1",
				PhaseSettings: map[string]any{
					"setting1": "value1",
				},
			},
		},
		SieveConfig: &SieveConfig{
			SieveEnabled: true,
		},
		LaunchArgs: map[string]any{
			"arg1": "value1",
		},
		Tags:        []string{"tag-a", "tag-b"},
		RequestedBy: "test-user",
		CreatedAt:   now.Add(-2 * time.Hour),
		UpdatedAt:   now.Add(-2 * time.Hour),
	}

	run2 := &ScreenTestRun{
		WorkflowID:     "workflow-2",
		RunID:          "run-2",
		ScriptName:     "script-2",
		EntrypointName: "entrypoint-2",
		NodeSelection: &NodeSelectionConfig{
			ExplicitNodes: []string{"node-1"},
		},
		MaxParallelTests:  10,
		FixedPhaseConfigs: []FixedPhaseConfig{},
		SieveConfig:       nil,
		LaunchArgs: map[string]any{
			"arg2": "value2",
		},
		Tags:        []string{"tag-c"},
		RequestedBy: "test-user",
		CreatedAt:   now.Add(-1 * time.Hour),
		UpdatedAt:   now.Add(-1 * time.Hour),
	}

	run3 := &ScreenTestRun{
		WorkflowID:     "workflow-3",
		RunID:          "run-3",
		ScriptName:     "script-3",
		EntrypointName: "entrypoint-3",
		NodeSelection: &NodeSelectionConfig{
			ExplicitNodes: []string{"node-3"},
		},
		MaxParallelTests:  1,
		FixedPhaseConfigs: []FixedPhaseConfig{},
		SieveConfig:       nil,
		LaunchArgs:        map[string]any{},
		Tags:              []string{}, // No tags
		RequestedBy:       "test-user",
		CreatedAt:         now,
		UpdatedAt:         now,
	}

	// Insert test runs
	if err := Insert(ctx, db, run1); err != nil {
		t.Fatalf("failed to insert run1: %v", err)
	}
	if err := Insert(ctx, db, run2); err != nil {
		t.Fatalf("failed to insert run2: %v", err)
	}
	if err := Insert(ctx, db, run3); err != nil {
		t.Fatalf("failed to insert run3: %v", err)
	}

	tests := []struct {
		name    string
		runIds  []string
		want    []ScreenTestRun
		wantErr bool
	}{
		{
			name:    "empty runIds returns empty slice",
			runIds:  []string{},
			want:    []ScreenTestRun{},
			wantErr: false,
		},
		{
			name:    "single run ID",
			runIds:  []string{"run-1"},
			want:    []ScreenTestRun{*run1},
			wantErr: false,
		},
		{
			name:   "multiple run IDs - ordered by created_at DESC",
			runIds: []string{"run-1", "run-2", "run-3"},
			want: []ScreenTestRun{
				*run3, // Most recent (now)
				*run2, // Middle (now - 1 hour)
				*run1, // Oldest (now - 2 hours)
			},
			wantErr: false,
		},
		{
			name:   "subset of runs",
			runIds: []string{"run-2", "run-3"},
			want: []ScreenTestRun{
				*run3, // More recent
				*run2,
			},
			wantErr: false,
		},
		{
			name:    "non-existent run ID returns empty slice",
			runIds:  []string{"non-existent-run"},
			want:    []ScreenTestRun{},
			wantErr: false,
		},
		{
			name:   "mix of existent and non-existent run IDs",
			runIds: []string{"run-1", "non-existent", "run-2"},
			want: []ScreenTestRun{
				*run2, // More recent
				*run1,
			},
			wantErr: false,
		},
		{
			name:   "duplicate run IDs - should return only once",
			runIds: []string{"run-1", "run-1", "run-1"},
			want: []ScreenTestRun{
				*run1,
			},
			wantErr: false,
		},
		{
			name:   "run with no tags",
			runIds: []string{"run-3"},
			want: []ScreenTestRun{
				*run3,
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := GetScreenTestRunsById(ctx, db, tt.runIds)

			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error but got none")
				}
				return
			}

			if err != nil {
				t.Fatalf("expected no error but got: %v", err)
			}

			if len(got) != len(tt.want) {
				t.Fatalf("expected %d runs but got %d", len(tt.want), len(got))
			}

			for i, wantRun := range tt.want {
				gotRun := got[i]

				if gotRun.WorkflowID != wantRun.WorkflowID {
					t.Errorf("run %d: expected workflow ID %s but got %s", i, wantRun.WorkflowID, gotRun.WorkflowID)
				}
				if gotRun.RunID != wantRun.RunID {
					t.Errorf("run %d: expected run ID %s but got %s", i, wantRun.RunID, gotRun.RunID)
				}
				if gotRun.ScriptName != wantRun.ScriptName {
					t.Errorf("run %d: expected script name %s but got %s", i, wantRun.ScriptName, gotRun.ScriptName)
				}
				if gotRun.EntrypointName != wantRun.EntrypointName {
					t.Errorf("run %d: expected entrypoint name %s but got %s", i, wantRun.EntrypointName, gotRun.EntrypointName)
				}
				if gotRun.MaxParallelTests != wantRun.MaxParallelTests {
					t.Errorf("run %d: expected max parallel tests %d but got %d", i, wantRun.MaxParallelTests, gotRun.MaxParallelTests)
				}
				if !reflect.DeepEqual(gotRun.NodeSelection, wantRun.NodeSelection) {
					t.Errorf("run %d: expected node selection %+v but got %+v", i, wantRun.NodeSelection, gotRun.NodeSelection)
				}
				if !reflect.DeepEqual(gotRun.FixedPhaseConfigs, wantRun.FixedPhaseConfigs) {
					t.Errorf("run %d: expected fixed phase configs %+v but got %+v", i, wantRun.FixedPhaseConfigs, gotRun.FixedPhaseConfigs)
				}
				if !reflect.DeepEqual(gotRun.SieveConfig, wantRun.SieveConfig) {
					t.Errorf("run %d: expected sieve config %+v but got %+v", i, wantRun.SieveConfig, gotRun.SieveConfig)
				}
				if !reflect.DeepEqual(gotRun.LaunchArgs, wantRun.LaunchArgs) {
					t.Errorf("run %d: expected launch args %+v but got %+v", i, wantRun.LaunchArgs, gotRun.LaunchArgs)
				}
				if !slices.Equal(gotRun.Tags, wantRun.Tags) {
					t.Errorf("run %d: expected tags %+v but got %+v", i, wantRun.Tags, gotRun.Tags)
				}
				if gotRun.RequestedBy != wantRun.RequestedBy {
					t.Errorf("run %d: expected requested_by %s but got %s", i, wantRun.RequestedBy, gotRun.RequestedBy)
				}
				if gotRun.CreatedAt.Sub(wantRun.CreatedAt).Abs() > time.Second {
					t.Errorf("run %d: expected created at %s but got %s", i, wantRun.CreatedAt, gotRun.CreatedAt)
				}
				if gotRun.UpdatedAt.Sub(wantRun.UpdatedAt).Abs() > time.Second {
					t.Errorf("run %d: expected updated at %s but got %s", i, wantRun.UpdatedAt, gotRun.UpdatedAt)
				}
			}
		})
	}
}

// makeTags returns a slice of n zero-padded tag strings for use in tests.
// Tags are zero-padded so they sort consistently with DB ORDER BY value ASC.
func makeTags(n int) []string {
	tags := make([]string, n)
	for i := range tags {
		tags[i] = fmt.Sprintf("tag-%02d", i+1)
	}
	return tags
}

func TestUpdateScreenTestRunTags_TooManyTags(t *testing.T) {
	t.Parallel()

	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	ctx := t.Context()

	run := ScreenTestRun{
		WorkflowID:     "wf-tags-limit",
		RunID:          "run-tags-limit",
		ScriptName:     "test.star",
		EntrypointName: "test-entry",
		NodeSelection:  &NodeSelectionConfig{ExplicitNodes: []string{"test-node"}},
		RequestedBy:    "test-user",
		Tags:           []string{"initial"},
	}
	if err := Insert(ctx, db, &run); err != nil {
		t.Fatalf("setup: failed to insert run: %v", err)
	}

	t.Run("exactly at limit succeeds", func(t *testing.T) {
		if err := UpdateScreenTestRunTags(ctx, db, run.RunID, makeTags(MaxTagsPerRun)); err != nil {
			t.Errorf("expected no error for %d tags, got: %v", MaxTagsPerRun, err)
		}
	})

	t.Run("one over limit returns error", func(t *testing.T) {
		err := UpdateScreenTestRunTags(ctx, db, run.RunID, makeTags(MaxTagsPerRun+1))
		if err == nil {
			t.Errorf("expected error for %d tags, got none", MaxTagsPerRun+1)
		}
	})
}

func TestGetTags(t *testing.T) {
	t.Parallel()

	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	ctx := t.Context()

	// Create a run to associate tags with.
	run := ScreenTestRun{
		WorkflowID:     "wf-get-tags",
		RunID:          "run-get-tags",
		ScriptName:     "test.star",
		EntrypointName: "test-entry",
		NodeSelection:  &NodeSelectionConfig{ExplicitNodes: []string{"test-node"}},
		RequestedBy:    "test-user",
	}
	if err := Insert(ctx, db, &run); err != nil {
		t.Fatalf("setup: failed to insert run: %v", err)
	}

	// Seed tags and associate them with the run using explicit use-timestamps
	// (screentest_run_tag.created_at) to test most-recently-used ordering.
	now := time.Now()
	seeds := []struct {
		value  string
		usedAt time.Time
	}{
		{"alpha-foo", now.Add(-3 * time.Second)}, // least recently used foo-tag
		{"beta-foo", now.Add(-2 * time.Second)},
		{"gamma-foo", now.Add(-1 * time.Second)}, // most recently used foo-tag
		{"unrelated", now},
	}
	for _, s := range seeds {
		if _, err := db.Exec(ctx, `INSERT INTO screentest_tags (tenant_uuid, value) VALUES ($1, $2) ON CONFLICT (tenant_uuid, value) DO NOTHING`, tenant.DefaultTenantUUID, s.value); err != nil {
			t.Fatalf("failed to seed tag %q: %v", s.value, err)
		}
		if _, err := db.Exec(
			ctx,
			`INSERT INTO screentest_run_tag (tenant_uuid, run_id, tag_id, created_at) SELECT tenant_uuid, $1, id, $2 FROM screentest_tags WHERE value = $3`,
			run.RunID, s.usedAt, s.value,
		); err != nil {
			t.Fatalf("failed to link tag %q to run: %v", s.value, err)
		}
	}

	t.Run("infix match finds term anywhere in tag", func(t *testing.T) {
		// "pha" only appears inside "alpha-foo" (not at the start), confirming infix matching
		tags, err := GetTags(ctx, db, GetTagsOptions{Search: "pha"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(tags) != 1 || tags[0] != "alpha-foo" {
			t.Errorf("expected [alpha-foo], got %v", tags)
		}
	})

	t.Run("results ordered by most recently used", func(t *testing.T) {
		tags, err := GetTags(ctx, db, GetTagsOptions{Search: "foo"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		// gamma-foo used most recently, alpha-foo used least recently
		want := []string{"gamma-foo", "beta-foo", "alpha-foo"}
		if !slices.Equal(tags, want) {
			t.Errorf("expected order %v, got %v", want, tags)
		}
	})

	t.Run("limit caps result count", func(t *testing.T) {
		tags, err := GetTags(ctx, db, GetTagsOptions{Search: "foo", Limit: 2})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(tags) != 2 {
			t.Errorf("expected 2 tags with limit=2, got %d: %v", len(tags), tags)
		}
	})

	t.Run("empty search returns all tags", func(t *testing.T) {
		tags, err := GetTags(ctx, db, GetTagsOptions{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(tags) != len(seeds) {
			t.Errorf("expected %d tags, got %d: %v", len(seeds), len(tags), tags)
		}
	})
}

// TestGetTags_TenantIsolation pins both tenant predicates in the GetTags
// query: the WHERE st.tenant_uuid filter (each tenant's tag values differ)
// and the srt.tenant_uuid = st.tenant_uuid join condition (run_ids and tag
// ids collide across tenants, legal under the compound PKs, so an unscoped
// join would surface tenant B's unattached tag through tenant A's
// attachment).
func TestGetTags_TenantIsolation(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()

	tenantA := uuid.New()
	tenantB := uuid.New()
	bg := context.Background()
	const sharedRunID = "iso-tags-shared-run"

	seedRun := func(tenant uuid.UUID, runID string) {
		t.Helper()
		if _, err := db.Exec(bg, `
			INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests)
			VALUES ($1, $2, $3, 'test.star', 'test_fn', '{}', 1)`, tenant, "wf-"+runID, runID); err != nil {
			t.Fatalf("seed run %s: %v", runID, err)
		}
	}
	seedTag := func(tenant uuid.UUID, tagID int64, value string) {
		t.Helper()
		if _, err := db.Exec(bg, `
			INSERT INTO screentest_tags (tenant_uuid, id, value) VALUES ($1, $2, $3)`, tenant, tagID, value); err != nil {
			t.Fatalf("seed tag %s: %v", value, err)
		}
	}
	tagRun := func(tenant uuid.UUID, runID string, tagID int64) {
		t.Helper()
		if _, err := db.Exec(bg, `
			INSERT INTO screentest_run_tag (tenant_uuid, run_id, tag_id) VALUES ($1, $2, $3)`, tenant, runID, tagID); err != nil {
			t.Fatalf("tag run %s with %d: %v", runID, tagID, err)
		}
	}

	// Tenant A: two attached tags on the shared run, including one at tag id
	// 9003 which collides with tenant B's unattached tag below.
	seedRun(tenantA, sharedRunID)
	seedTag(tenantA, 9001, "shared-tag")
	seedTag(tenantA, 9003, "tag-a-9003")
	tagRun(tenantA, sharedRunID, 9001)
	tagRun(tenantA, sharedRunID, 9003)

	// Tenant B: the same tag value as A plus its own, both attached to B's
	// colliding run, and an unattached tag at the colliding id 9003 that must
	// never appear.
	seedRun(tenantB, sharedRunID)
	seedTag(tenantB, 9001, "shared-tag")
	seedTag(tenantB, 9002, "tag-only-b")
	seedTag(tenantB, 9003, "tag-b-unattached")
	tagRun(tenantB, sharedRunID, 9001)
	tagRun(tenantB, sharedRunID, 9002)

	assertTags := func(tenant uuid.UUID, want []string) {
		t.Helper()
		got, err := GetTags(ctxForTenant(t, tenant), db, GetTagsOptions{})
		if err != nil {
			t.Fatalf("GetTags(%s): %v", tenant, err)
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("tenant %s: got %v, want %v", tenant, got, want)
		}
	}

	assertTags(tenantA, []string{"shared-tag", "tag-a-9003"})
	assertTags(tenantB, []string{"shared-tag", "tag-only-b"})
}

func TestUpdateScreenTestRunScriptID(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	ctx := context.Background()

	// create a screen test run with no script ID
	run := &ScreenTestRun{
		WorkflowID: "test-workflow-id",
		RunID:      "test-run-id",
		NodeSelection: &NodeSelectionConfig{
			ExplicitNodes: []string{"test-node-id"},
		},
		MaxParallelTests: 10,
		FixedPhaseConfigs: []FixedPhaseConfig{
			{
				PhaseName: "test-phase-name",
				PhaseType: "test-phase-type",
			},
		},
		SieveConfig: &SieveConfig{
			SieveEnabled: true,
		},
		LaunchArgs: map[string]any{
			"test-arg": "test-value",
		},
		Tags:        []string{"test-tag-1", "test-tag-2"},
		RequestedBy: "test-user",
	}

	// insert the screen test run
	err := Insert(ctx, db, run)
	if err != nil {
		t.Fatalf("failed to insert screen test run: %v", err)
	}

	scriptID := uuid.New()

	// update the screen test run script ID
	err = updateScreenTestRunScriptID(ctx, db, run.RunID, &scriptID)
	if err != nil {
		t.Fatalf("failed to update screen test run script ID: %v", err)
	}

	// get the screen test run
	screenTestRun, err := GetScreenTestRun(ctx, db, run.RunID)
	if err != nil {
		t.Fatalf("failed to get screen test run: %v", err)
	}
	if screenTestRun.ScriptID == nil {
		t.Fatalf("expected script ID but got nil")
	}
	if *screenTestRun.ScriptID != scriptID {
		t.Fatalf("expected script ID %s but got %s", scriptID, *screenTestRun.ScriptID)
	}
}

func insertMinimalRun(t *testing.T, db *pgxpool.Pool, runID string) {
	t.Helper()
	run := &ScreenTestRun{
		WorkflowID:    "wf-" + runID,
		RunID:         runID,
		NodeSelection: &NodeSelectionConfig{ExplicitNodes: []string{"test-node"}},
		RequestedBy:   "test-user",
	}
	if err := Insert(t.Context(), db, run); err != nil {
		t.Fatalf("failed to insert run %s: %v", runID, err)
	}
}

func TestUpdateScreentestRun(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	ctx := t.Context()

	t.Run("update status only", func(t *testing.T) {
		insertMinimalRun(t, db, "run-status")

		running := ScreenTestRunStatusRunning
		if err := UpdateScreentestRun(ctx, db, UpdateScreentestRunArgs{
			RunID:  "run-status",
			Status: &running,
		}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		got, err := GetScreenTestRun(ctx, db, "run-status")
		if err != nil {
			t.Fatalf("GetScreenTestRun: %v", err)
		}
		if got.Status != "RUNNING" {
			t.Errorf("expected status=RUNNING, got %v", got.Status)
		}
	})

	t.Run("update multiple fields at once", func(t *testing.T) {
		insertMinimalRun(t, db, "run-multi")
		now := time.Now().UTC().Truncate(time.Millisecond)
		scriptID := uuid.New()
		phaseCount := 3
		nodeCount := 12
		failedCount := 2
		failSummaries := json.RawMessage(`[{"Reason":"hardware error","Nodes":["n1","n2"]}]`)

		running := ScreenTestRunStatusRunning
		if err := UpdateScreentestRun(ctx, db, UpdateScreentestRunArgs{
			RunID:           "run-multi",
			Status:          &running,
			StartedAt:       &now,
			ScriptID:        &scriptID,
			PhaseCount:      &phaseCount,
			NodeCount:       &nodeCount,
			FailSummaries:   []byte(failSummaries),
			FailedNodeCount: &failedCount,
		}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		got, err := GetScreenTestRun(ctx, db, "run-multi")
		if err != nil {
			t.Fatalf("GetScreenTestRun: %v", err)
		}
		if got.Status != "RUNNING" {
			t.Errorf("expected status=RUNNING, got %v", got.Status)
		}
		if got.StartedAt == nil || got.StartedAt.Sub(now).Abs() > time.Second {
			t.Errorf("expected started_at=%v, got %v", now, got.StartedAt)
		}
		if got.ScriptID == nil || *got.ScriptID != scriptID {
			t.Errorf("expected script_id=%v, got %v", scriptID, got.ScriptID)
		}
		if got.PhaseCount == nil || *got.PhaseCount != phaseCount {
			t.Errorf("expected phase_count=%d, got %v", phaseCount, got.PhaseCount)
		}
		if got.NodeCount == nil || *got.NodeCount != nodeCount {
			t.Errorf("expected node_count=%d, got %v", nodeCount, got.NodeCount)
		}
		if got.FailedNodeCount == nil || *got.FailedNodeCount != failedCount {
			t.Errorf("expected failed_node_count=%d, got %v", failedCount, got.FailedNodeCount)
		}
		if !json.Valid(got.FailSummaries) {
			t.Errorf("expected valid JSON in fail_summaries, got %q", got.FailSummaries)
		}
	})

	t.Run("empty args is a no-op", func(t *testing.T) {
		insertMinimalRun(t, db, "run-noop")

		if err := UpdateScreentestRun(ctx, db, UpdateScreentestRunArgs{RunID: "run-noop"}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		got, err := GetScreenTestRun(ctx, db, "run-noop")
		if err != nil {
			t.Fatalf("GetScreenTestRun: %v", err)
		}
		// status has NOT NULL DEFAULT 'NOT_STARTED'; empty update must not change it
		if got.Status != "NOT_STARTED" {
			t.Errorf("expected status=NOT_STARTED (default), got %v", got.Status)
		}
		// nullable columns stay nil when no update was issued
		if got.PhaseCount != nil {
			t.Errorf("expected phase_count=nil, got %v", got.PhaseCount)
		}
	})

	t.Run("sequential updates accumulate", func(t *testing.T) {
		insertMinimalRun(t, db, "run-seq")
		startedAt := time.Now().UTC().Truncate(time.Millisecond)
		phaseCount1 := 1
		nodeCount := 4
		failedCount1 := 1

		// Checkpoint: after first phase
		running := ScreenTestRunStatusRunning
		if err := UpdateScreentestRun(ctx, db, UpdateScreentestRunArgs{
			RunID:           "run-seq",
			Status:          &running,
			StartedAt:       &startedAt,
			PhaseCount:      &phaseCount1,
			NodeCount:       &nodeCount,
			FailedNodeCount: &failedCount1,
		}); err != nil {
			t.Fatalf("first update: %v", err)
		}

		completedAt := startedAt.Add(time.Minute)
		phaseCount2 := 2
		passedCount := 3
		failedCount2 := 1
		resultGroupsCount := 2

		// Checkpoint: final state
		completed := ScreenTestRunStatusCompleted
		if err := UpdateScreentestRun(ctx, db, UpdateScreentestRunArgs{
			RunID:             "run-seq",
			Status:            &completed,
			CompletedAt:       &completedAt,
			PhaseCount:        &phaseCount2,
			NodeCount:         &nodeCount,
			ResultGroupsCount: &resultGroupsCount,
			ConvergedList:     []byte(`[{"ID":"g1","Nodes":["n1","n2"]},{"ID":"g2","Nodes":["n3"]}]`),
			PassedNodeCount:   &passedCount,
			FailedNodeCount:   &failedCount2,
		}); err != nil {
			t.Fatalf("second update: %v", err)
		}

		got, err := GetScreenTestRun(ctx, db, "run-seq")
		if err != nil {
			t.Fatalf("GetScreenTestRun: %v", err)
		}
		if got.Status != "COMPLETED" {
			t.Errorf("expected status=COMPLETED, got %v", got.Status)
		}
		if got.StartedAt == nil || got.StartedAt.Sub(startedAt).Abs() > time.Second {
			t.Errorf("expected started_at preserved from first update, got %v", got.StartedAt)
		}
		if got.CompletedAt == nil || got.CompletedAt.Sub(completedAt).Abs() > time.Second {
			t.Errorf("expected completed_at=%v, got %v", completedAt, got.CompletedAt)
		}
		if got.PhaseCount == nil || *got.PhaseCount != phaseCount2 {
			t.Errorf("expected phase_count=%d, got %v", phaseCount2, got.PhaseCount)
		}
		if got.PassedNodeCount == nil || *got.PassedNodeCount != passedCount {
			t.Errorf("expected passed_node_count=%d, got %v", passedCount, got.PassedNodeCount)
		}
		if got.ResultGroupsCount == nil || *got.ResultGroupsCount != resultGroupsCount {
			t.Errorf("expected result_groups_count=%d, got %v", resultGroupsCount, got.ResultGroupsCount)
		}
		if !json.Valid(got.ConvergedList) {
			t.Errorf("expected valid JSON in converged_list, got %q", got.ConvergedList)
		}
	})
}

func TestGetLatestScreenTestRun(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	ctx := t.Context()

	workflowID := "wf-1"
	base := time.Now().UTC().Truncate(time.Second)

	// Insert runs with distinct created_at so that the last inserted run from the loop is latest
	for i, runID := range []string{"run-1", "run-2", "run-3"} {
		run := &ScreenTestRun{
			WorkflowID:    workflowID,
			RunID:         runID,
			NodeSelection: &NodeSelectionConfig{ExplicitNodes: []string{"test-node"}},
			RequestedBy:   "test-user",
			CreatedAt:     base.Add(time.Duration(i) * time.Minute),
			UpdatedAt:     base.Add(time.Duration(i) * time.Minute),
		}
		if err := Insert(ctx, db, run); err != nil {
			t.Fatalf("failed to insert run %s: %v", runID, err)
		}
	}

	latestRun, err := GetLatestScreenTestRun(ctx, db, workflowID)
	if err != nil {
		t.Fatalf("failed to get latest screen test run by workflow ID: %v", err)
	}
	if latestRun.RunID != "run-3" {
		t.Errorf("expected latest run ID run-3 but got %s", latestRun.RunID)
	}
}

func TestGetLatestScreenTestRun_NotFound(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	ctx := t.Context()

	workflowID := "wf-not-found"
	_, err := GetLatestScreenTestRun(ctx, db, workflowID)
	if err != ErrNotFound {
		t.Fatalf("expected ErrNotFound but got %v", err)
	}
}

func TestInsertPhaseRun(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()

	insertMinimalRun(t, db, "run-phase-insert")

	t.Run("basic insert", func(t *testing.T) {
		now := time.Now().UTC().Truncate(time.Millisecond)
		input := json.RawMessage(`[{"id":"g1","nodes":["n1","n2"]}]`)

		if _, err := InsertPhaseRun(t.Context(), db, InsertPhaseRunArgs{
			ScreenTestRunID: "run-phase-insert",
			WorkflowID:      "wf-phase-1",
			RunID:           "run-phase-1",
			PhaseNumber:     1,
			PhaseName:       "Phase 1",
			StartedAt:       now,
			Input:           input,
		}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		var screenTestRunID, workflowID, runID, phaseName, status string
		var phaseNumber int
		var startedAt time.Time
		var inputJSON []byte
		err := db.QueryRow(t.Context(), `
			SELECT screentest_run_id, workflow_id, run_id, phase_number, phase_name, status, started_at, input
			FROM screentest_phase_runs WHERE workflow_id = $1
		`, "wf-phase-1").Scan(&screenTestRunID, &workflowID, &runID, &phaseNumber, &phaseName, &status, &startedAt, &inputJSON)
		if err != nil {
			t.Fatalf("query: %v", err)
		}
		if screenTestRunID != "run-phase-insert" {
			t.Errorf("expected screentest_run_id=run-phase-insert, got %s", screenTestRunID)
		}
		if phaseNumber != 1 {
			t.Errorf("expected phase_number=1, got %d", phaseNumber)
		}
		if status != string(ScreenTestRunStatusRunning) {
			t.Errorf("expected status=RUNNING, got %s", status)
		}
		if startedAt.Sub(now).Abs() > time.Second {
			t.Errorf("expected started_at=%v, got %v", now, startedAt)
		}
		if !json.Valid(inputJSON) {
			t.Errorf("expected valid JSON in input, got %q", inputJSON)
		}
	})

	t.Run("idempotent on conflict", func(t *testing.T) {
		now := time.Now().UTC().Truncate(time.Millisecond)
		args := InsertPhaseRunArgs{
			ScreenTestRunID: "run-phase-insert",
			WorkflowID:      "wf-phase-2",
			RunID:           "run-phase-2",
			PhaseNumber:     2,
			PhaseName:       "Phase 2",
			StartedAt:       now,
			Input:           json.RawMessage(`[]`),
		}
		firstID, err := InsertPhaseRun(t.Context(), db, args)
		if err != nil {
			t.Fatalf("first insert: %v", err)
		}
		// second insert with same (screentest_run_id, phase_number) is a no-op
		args.WorkflowID = "wf-phase-2-dup"
		secondID, err := InsertPhaseRun(t.Context(), db, args)
		if err != nil {
			t.Fatalf("second insert (conflict): %v", err)
		}
		if firstID != secondID {
			t.Errorf("expected same ID on conflict: first=%d second=%d", firstID, secondID)
		}

		var workflowID string
		if err = db.QueryRow(t.Context(), `
			SELECT workflow_id FROM screentest_phase_runs
			WHERE screentest_run_id = $1 AND phase_number = $2
		`, "run-phase-insert", 2).Scan(&workflowID); err != nil {
			t.Fatalf("query after conflict: %v", err)
		}
		if workflowID != "wf-phase-2" {
			t.Errorf("expected original workflow_id=wf-phase-2 after conflict, got %s", workflowID)
		}
	})

	t.Run("nil db returns error", func(t *testing.T) {
		_, err := InsertPhaseRun(t.Context(), nil, InsertPhaseRunArgs{
			ScreenTestRunID: "run-phase-insert",
			WorkflowID:      "wf-nil",
			RunID:           "run-nil",
			PhaseNumber:     99,
			PhaseName:       "x",
			StartedAt:       time.Now(),
		})
		if err == nil {
			t.Fatal("expected error for nil db")
		}
	})

	t.Run("zero value fields return errors", func(t *testing.T) {
		now := time.Now()
		valid := InsertPhaseRunArgs{
			ScreenTestRunID: "run-phase-insert",
			WorkflowID:      "wf-valid",
			RunID:           "run-valid",
			PhaseNumber:     1,
			PhaseName:       "phase",
			StartedAt:       now,
		}
		cases := []struct {
			name string
			args InsertPhaseRunArgs
		}{
			{"empty ScreenTestRunID", func() InsertPhaseRunArgs { a := valid; a.ScreenTestRunID = ""; return a }()},
			{"empty WorkflowID", func() InsertPhaseRunArgs { a := valid; a.WorkflowID = ""; return a }()},
			{"empty RunID", func() InsertPhaseRunArgs { a := valid; a.RunID = ""; return a }()},
			{"zero PhaseNumber", func() InsertPhaseRunArgs { a := valid; a.PhaseNumber = 0; return a }()},
			{"empty PhaseName", func() InsertPhaseRunArgs { a := valid; a.PhaseName = ""; return a }()},
			{"zero StartedAt", func() InsertPhaseRunArgs { a := valid; a.StartedAt = time.Time{}; return a }()},
		}
		for _, tc := range cases {
			if _, err := InsertPhaseRun(t.Context(), db, tc.args); err == nil {
				t.Errorf("%s: expected error, got nil", tc.name)
			}
		}
	})
}

func TestUpdatePhaseRun(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()

	insertMinimalRun(t, db, "run-phase-update")

	t.Run("update status completed_at and phase_state", func(t *testing.T) {
		now := time.Now().UTC().Truncate(time.Millisecond)
		id, err := InsertPhaseRun(t.Context(), db, InsertPhaseRunArgs{
			ScreenTestRunID: "run-phase-update",
			WorkflowID:      "wf-update-1",
			RunID:           "run-update-1",
			PhaseNumber:     1,
			PhaseName:       "Phase 1",
			StartedAt:       now,
			Input:           json.RawMessage(`[]`),
		})
		if err != nil {
			t.Fatalf("setup: %v", err)
		}

		completedAt := now.Add(time.Minute)
		phaseState := json.RawMessage(`{"Name":"Phase 1","Number":1}`)
		err = UpdatePhaseRun(t.Context(), db, UpdatePhaseRunArgs{
			ID:          id,
			Status:      ScreenTestRunStatusCompleted,
			CompletedAt: completedAt,
			PhaseState:  phaseState,
		})
		if err != nil {
			t.Fatalf("update: %v", err)
		}

		var status string
		var gotCompletedAt time.Time
		var gotPhaseState []byte
		if err = db.QueryRow(t.Context(), `
			SELECT status, completed_at, phase_state
			FROM screentest_phase_runs WHERE workflow_id = $1
		`, "wf-update-1").Scan(&status, &gotCompletedAt, &gotPhaseState); err != nil {
			t.Fatalf("query: %v", err)
		}
		if status != string(ScreenTestRunStatusCompleted) {
			t.Errorf("expected status=COMPLETED, got %s", status)
		}
		if gotCompletedAt.Sub(completedAt).Abs() > time.Second {
			t.Errorf("expected completed_at=%v, got %v", completedAt, gotCompletedAt)
		}
		if !json.Valid(gotPhaseState) {
			t.Errorf("expected valid JSON in phase_state, got %q", gotPhaseState)
		}
	})

	t.Run("nil db returns error", func(t *testing.T) {
		err := UpdatePhaseRun(t.Context(), nil, UpdatePhaseRunArgs{
			ID:          1,
			Status:      ScreenTestRunStatusCompleted,
			CompletedAt: time.Now(),
		})
		if err == nil {
			t.Fatal("expected error for nil db")
		}
	})

	t.Run("no matching row returns ErrNotFound", func(t *testing.T) {
		err := UpdatePhaseRun(t.Context(), db, UpdatePhaseRunArgs{
			ID:          9999999,
			Status:      ScreenTestRunStatusCompleted,
			CompletedAt: time.Now(),
		})
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
	})

	t.Run("zero value fields return errors", func(t *testing.T) {
		now := time.Now()
		cases := []struct {
			name string
			args UpdatePhaseRunArgs
		}{
			{"zero ID", UpdatePhaseRunArgs{Status: ScreenTestRunStatusCompleted, CompletedAt: now}},
			{"empty Status", UpdatePhaseRunArgs{ID: 1, CompletedAt: now}},
			{"zero CompletedAt", UpdatePhaseRunArgs{ID: 1, Status: ScreenTestRunStatusCompleted}},
		}
		for _, tc := range cases {
			if err := UpdatePhaseRun(t.Context(), db, tc.args); err == nil {
				t.Errorf("%s: expected error, got nil", tc.name)
			}
		}
	})

	t.Run("insert then update sequence", func(t *testing.T) {
		now := time.Now().UTC().Truncate(time.Millisecond)
		seqID, err := InsertPhaseRun(t.Context(), db, InsertPhaseRunArgs{
			ScreenTestRunID: "run-phase-update",
			WorkflowID:      "wf-seq-phase",
			RunID:           "run-seq-phase",
			PhaseNumber:     2,
			PhaseName:       "Phase 2",
			StartedAt:       now,
			Input:           json.RawMessage(`[{"id":"g1","nodes":["n1"]}]`),
		})
		if err != nil {
			t.Fatalf("insert: %v", err)
		}

		// verify initial state
		var status string
		var completedAt *time.Time
		if err := db.QueryRow(t.Context(), `
			SELECT status, completed_at FROM screentest_phase_runs WHERE workflow_id = $1
		`, "wf-seq-phase").Scan(&status, &completedAt); err != nil {
			t.Fatalf("initial query: %v", err)
		}
		if status != string(ScreenTestRunStatusRunning) {
			t.Errorf("expected initial status=RUNNING, got %s", status)
		}
		if completedAt != nil {
			t.Errorf("expected completed_at=nil initially, got %v", completedAt)
		}

		finishedAt := now.Add(2 * time.Minute)
		phaseState := json.RawMessage(`{"Name":"Phase 2","Number":2,"NodeResults":{"n1":{"PermanentFailureReason":"timeout"}}}`)
		if err := UpdatePhaseRun(t.Context(), db, UpdatePhaseRunArgs{
			ID:          seqID,
			Status:      ScreenTestRunStatusFailed,
			CompletedAt: finishedAt,
			PhaseState:  phaseState,
		}); err != nil {
			t.Fatalf("update: %v", err)
		}

		if err := db.QueryRow(t.Context(), `
			SELECT status, completed_at FROM screentest_phase_runs WHERE workflow_id = $1
		`, "wf-seq-phase").Scan(&status, &completedAt); err != nil {
			t.Fatalf("final query: %v", err)
		}
		if status != string(ScreenTestRunStatusFailed) {
			t.Errorf("expected status=FAILED, got %s", status)
		}
		if completedAt == nil || completedAt.Sub(finishedAt).Abs() > time.Second {
			t.Errorf("expected completed_at=%v, got %v", finishedAt, completedAt)
		}
	})
}

func TestGetPhaseRunsByScreenTestRunID(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()

	insertMinimalRun(t, db, "run-get-phases")

	t.Run("returns empty slice when no phases", func(t *testing.T) {
		rows, err := GetPhaseRunsByScreenTestRunID(t.Context(), db, "run-get-phases")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(rows) != 0 {
			t.Errorf("expected 0 rows, got %d", len(rows))
		}
	})

	t.Run("returns phases ordered by phase_number", func(t *testing.T) {
		now := time.Now().UTC().Truncate(time.Millisecond)
		for _, args := range []InsertPhaseRunArgs{
			{ScreenTestRunID: "run-get-phases", WorkflowID: "wf-get-2", RunID: "r2", PhaseNumber: 2, PhaseName: "phase_b", StartedAt: now, Input: json.RawMessage(`[]`)},
			{ScreenTestRunID: "run-get-phases", WorkflowID: "wf-get-1", RunID: "r1", PhaseNumber: 1, PhaseName: "phase_a", StartedAt: now, Input: json.RawMessage(`[]`)},
			{ScreenTestRunID: "run-get-phases", WorkflowID: "wf-get-3", RunID: "r3", PhaseNumber: 3, PhaseName: "phase_c", StartedAt: now, Input: json.RawMessage(`[]`)},
		} {
			if _, err := InsertPhaseRun(t.Context(), db, args); err != nil {
				t.Fatalf("insert phase %d: %v", args.PhaseNumber, err)
			}
		}

		rows, err := GetPhaseRunsByScreenTestRunID(t.Context(), db, "run-get-phases")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(rows) != 3 {
			t.Fatalf("expected 3 rows, got %d", len(rows))
		}
		for i, want := range []struct {
			phaseNumber int
			phaseName   string
			status      ScreenTestRunStatus
		}{
			{1, "phase_a", ScreenTestRunStatusRunning},
			{2, "phase_b", ScreenTestRunStatusRunning},
			{3, "phase_c", ScreenTestRunStatusRunning},
		} {
			r := rows[i]
			if r.PhaseNumber != want.phaseNumber {
				t.Errorf("row %d: phase_number=%d, want %d", i, r.PhaseNumber, want.phaseNumber)
			}
			if r.PhaseName != want.phaseName {
				t.Errorf("row %d: phase_name=%s, want %s", i, r.PhaseName, want.phaseName)
			}
			if r.Status != want.status {
				t.Errorf("row %d: status=%s, want %s", i, r.Status, want.status)
			}
			if r.ScreenTestRunID != "run-get-phases" {
				t.Errorf("row %d: screentest_run_id=%s, want run-get-phases", i, r.ScreenTestRunID)
			}
			if r.CompletedAt != nil {
				t.Errorf("row %d: expected completed_at=nil, got %v", i, r.CompletedAt)
			}
		}
	})

	t.Run("completed_at populated after update", func(t *testing.T) {
		now := time.Now().UTC().Truncate(time.Millisecond)
		completeID, err := InsertPhaseRun(t.Context(), db, InsertPhaseRunArgs{
			ScreenTestRunID: "run-get-phases",
			WorkflowID:      "wf-get-complete",
			RunID:           "r-complete",
			PhaseNumber:     4,
			PhaseName:       "phase_d",
			StartedAt:       now,
			Input:           json.RawMessage(`[]`),
		})
		if err != nil {
			t.Fatalf("insert: %v", err)
		}
		completedAt := now.Add(time.Minute)
		err = UpdatePhaseRun(t.Context(), db, UpdatePhaseRunArgs{
			ID:          completeID,
			Status:      ScreenTestRunStatusCompleted,
			CompletedAt: completedAt,
			PhaseState:  json.RawMessage(`{"Name":"phase_d"}`),
		})
		if err != nil {
			t.Fatalf("update: %v", err)
		}

		rows, err := GetPhaseRunsByScreenTestRunID(t.Context(), db, "run-get-phases")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		var found *ScreenTestPhaseRun
		for i := range rows {
			if rows[i].WorkflowID == "wf-get-complete" {
				found = &rows[i]
				break
			}
		}
		if found == nil {
			t.Fatal("phase_d row not found")
		}
		if found.Status != ScreenTestRunStatusCompleted {
			t.Errorf("status=%s, want COMPLETED", found.Status)
		}
		if found.CompletedAt == nil || found.CompletedAt.Sub(completedAt).Abs() > time.Second {
			t.Errorf("completed_at=%v, want ~%v", found.CompletedAt, completedAt)
		}
	})

	t.Run("returns only phases for the given run_id", func(t *testing.T) {
		insertMinimalRun(t, db, "run-isolated-a")
		insertMinimalRun(t, db, "run-isolated-b")

		now := time.Now().UTC().Truncate(time.Millisecond)
		if _, err := InsertPhaseRun(t.Context(), db, InsertPhaseRunArgs{
			ScreenTestRunID: "run-isolated-a",
			WorkflowID:      "wf-isolated-a",
			RunID:           "r-isolated-a",
			PhaseNumber:     1,
			PhaseName:       "phase_a",
			StartedAt:       now,
			Input:           json.RawMessage(`[]`),
		}); err != nil {
			t.Fatalf("insert phase for run-isolated-a: %v", err)
		}
		if _, err := InsertPhaseRun(t.Context(), db, InsertPhaseRunArgs{
			ScreenTestRunID: "run-isolated-b",
			WorkflowID:      "wf-isolated-b",
			RunID:           "r-isolated-b",
			PhaseNumber:     1,
			PhaseName:       "phase_a",
			StartedAt:       now,
			Input:           json.RawMessage(`[]`),
		}); err != nil {
			t.Fatalf("insert phase for run-isolated-b: %v", err)
		}

		rows, err := GetPhaseRunsByScreenTestRunID(t.Context(), db, "run-isolated-a")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(rows) != 1 {
			t.Fatalf("expected 1 row, got %d", len(rows))
		}
		if rows[0].ScreenTestRunID != "run-isolated-a" {
			t.Errorf("screentest_run_id=%s, want run-isolated-a", rows[0].ScreenTestRunID)
		}
	})

	t.Run("nil db returns error", func(t *testing.T) {
		_, err := GetPhaseRunsByScreenTestRunID(t.Context(), nil, "run-get-phases")
		if err == nil {
			t.Fatal("expected error for nil db")
		}
	})
}

func TestGetLatestScreenTestRunIDByWorkflowID(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()

	insertMinimalRun(t, db, "run-wfid-lookup")

	t.Run("returns run_id for known workflow_id", func(t *testing.T) {
		got, err := GetLatestScreenTestRunIDByWorkflowID(t.Context(), db, "wf-run-wfid-lookup")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != "run-wfid-lookup" {
			t.Errorf("run_id=%q, want %q", got, "run-wfid-lookup")
		}
	})

	t.Run("returns latest run_id when workflow_id has multiple runs", func(t *testing.T) {
		base := time.Now().UTC().Truncate(time.Second)
		for i, runID := range []string{"run-wfid-multi-1", "run-wfid-multi-2", "run-wfid-multi-3"} {
			run := &ScreenTestRun{
				WorkflowID:    "wf-multi",
				RunID:         runID,
				NodeSelection: &NodeSelectionConfig{ExplicitNodes: []string{"test-node"}},
				RequestedBy:   "test-user",
				CreatedAt:     base.Add(time.Duration(i) * time.Minute),
				UpdatedAt:     base.Add(time.Duration(i) * time.Minute),
			}
			if err := Insert(t.Context(), db, run); err != nil {
				t.Fatalf("failed to insert run %s: %v", runID, err)
			}
		}
		got, err := GetLatestScreenTestRunIDByWorkflowID(t.Context(), db, "wf-multi")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != "run-wfid-multi-3" {
			t.Errorf("run_id=%q, want %q", got, "run-wfid-multi-3")
		}
	})

	t.Run("not found returns ErrNotFound", func(t *testing.T) {
		_, err := GetLatestScreenTestRunIDByWorkflowID(t.Context(), db, "wf-does-not-exist")
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
	})

	t.Run("nil db returns error", func(t *testing.T) {
		_, err := GetLatestScreenTestRunIDByWorkflowID(t.Context(), nil, "wf-run-wfid-lookup")
		if err == nil {
			t.Fatal("expected error for nil db")
		}
	})
}

func insertMinimalPhaseRun(t *testing.T, db *pgxpool.Pool, screenTestRunID, workflowID, runID string, phaseNumber int) int64 {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Millisecond)
	id, err := InsertPhaseRun(t.Context(), db, InsertPhaseRunArgs{
		ScreenTestRunID: screenTestRunID,
		WorkflowID:      workflowID,
		RunID:           runID,
		PhaseNumber:     phaseNumber,
		PhaseName:       fmt.Sprintf("phase-%d", phaseNumber),
		StartedAt:       now,
		Input:           []byte(`[]`),
	})
	if err != nil {
		t.Fatalf("failed to insert phase run: %v", err)
	}
	return id
}

func TestGetPhaseRunByNumber(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()

	insertMinimalRun(t, db, "run-phase-by-num")
	now := time.Now().UTC().Truncate(time.Millisecond)
	id1, err := InsertPhaseRun(t.Context(), db, InsertPhaseRunArgs{
		ScreenTestRunID: "run-phase-by-num",
		WorkflowID:      "wf-phase-by-num",
		RunID:           "r-phase-by-num",
		PhaseNumber:     1,
		PhaseName:       "phase-one",
		StartedAt:       now,
		Input:           []byte(`[]`),
	})
	if err != nil {
		t.Fatalf("insert phase 1: %v", err)
	}
	_, err = InsertPhaseRun(t.Context(), db, InsertPhaseRunArgs{
		ScreenTestRunID: "run-phase-by-num",
		WorkflowID:      "wf-phase-by-num-2",
		RunID:           "r-phase-by-num-2",
		PhaseNumber:     2,
		PhaseName:       "phase-two",
		StartedAt:       now,
		Input:           []byte(`[]`),
	})
	if err != nil {
		t.Fatalf("insert phase 2: %v", err)
	}

	t.Run("returns correct phase by number", func(t *testing.T) {
		got, err := GetPhaseRunByNumber(t.Context(), db, "run-phase-by-num", 1)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.PhaseID != id1 {
			t.Errorf("PhaseID=%d, want %d", got.PhaseID, id1)
		}
		if got.PhaseNumber != 1 {
			t.Errorf("PhaseNumber=%d, want 1", got.PhaseNumber)
		}
		if got.PhaseName != "phase-one" {
			t.Errorf("PhaseName=%q, want %q", got.PhaseName, "phase-one")
		}
		if got.WorkflowID != "wf-phase-by-num" {
			t.Errorf("WorkflowID=%q, want %q", got.WorkflowID, "wf-phase-by-num")
		}
		if got.ScreenTestRunID != "run-phase-by-num" {
			t.Errorf("ScreenTestRunID=%q, want %q", got.ScreenTestRunID, "run-phase-by-num")
		}
		if got.Status != ScreenTestRunStatusRunning {
			t.Errorf("Status=%q, want %q", got.Status, ScreenTestRunStatusRunning)
		}
		if got.StartedAt == nil || !got.StartedAt.Equal(now) {
			t.Errorf("StartedAt=%v, want %v", got.StartedAt, now)
		}
	})

	t.Run("returns phase 2 independently", func(t *testing.T) {
		got, err := GetPhaseRunByNumber(t.Context(), db, "run-phase-by-num", 2)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.PhaseNumber != 2 {
			t.Errorf("PhaseNumber=%d, want 2", got.PhaseNumber)
		}
		if got.PhaseName != "phase-two" {
			t.Errorf("PhaseName=%q, want %q", got.PhaseName, "phase-two")
		}
	})

	t.Run("not found returns ErrNotFound", func(t *testing.T) {
		_, err := GetPhaseRunByNumber(t.Context(), db, "run-phase-by-num", 99)
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
	})

	t.Run("wrong run_id returns ErrNotFound", func(t *testing.T) {
		_, err := GetPhaseRunByNumber(t.Context(), db, "does-not-exist", 1)
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
	})

	t.Run("nil db returns error", func(t *testing.T) {
		_, err := GetPhaseRunByNumber(t.Context(), nil, "run-phase-by-num", 1)
		if err == nil {
			t.Fatal("expected error for nil db")
		}
	})
}

func TestInsertNodeGroupRunsBatch(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()

	insertMinimalRun(t, db, "run-ng-batch")
	insertMinimalPhaseRun(t, db, "run-ng-batch", "wf-ng-batch", "run-ng-batch-phase", 1)

	t.Run("empty rows returns empty map", func(t *testing.T) {
		result, err := InsertNodeGroupRunsBatch(t.Context(), db, InsertNodeGroupRunsBatchArgs{
			PhaseRunID: "wf-ng-batch",
			Rows:       []NodeGroupRunRow{},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(result) != 0 {
			t.Errorf("expected empty map, got %v", result)
		}
	})

	t.Run("nil db returns error", func(t *testing.T) {
		_, err := InsertNodeGroupRunsBatch(t.Context(), nil, InsertNodeGroupRunsBatchArgs{
			PhaseRunID: "wf-ng-batch",
			Rows:       []NodeGroupRunRow{{GroupID: "g1"}},
		})
		if err == nil {
			t.Fatal("expected error for nil db")
		}
	})

	t.Run("basic insert returns group_id to id map", func(t *testing.T) {
		errStr := "some error"
		rows := []NodeGroupRunRow{
			{
				WorkflowID:    "wf-ng-batch",
				RunID:         "run-ng-g1",
				NodeHostnames: []string{"host1", "host2"},
				GroupID:       "group-1",
				GroupType:     "type-a",
				Status:        ScreenTestRunStatusRunning,
				TestStatus:    HostStatusScheduled,
			},
			{
				WorkflowID:    "wf-ng-batch",
				RunID:         "run-ng-g2",
				NodeHostnames: []string{"host3"},
				GroupID:       "group-2",
				GroupType:     "type-a",
				Status:        ScreenTestRunStatusRunning,
				TestStatus:    HostStatusScheduled,
				Error:         &errStr,
			},
		}

		result, err := InsertNodeGroupRunsBatch(t.Context(), db, InsertNodeGroupRunsBatchArgs{
			PhaseRunID: "wf-ng-batch",
			Rows:       rows,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(result) != 2 {
			t.Fatalf("expected 2 entries, got %d: %v", len(result), result)
		}
		if _, ok := result["group-1"]; !ok {
			t.Error("expected group-1 in result")
		}
		if _, ok := result["group-2"]; !ok {
			t.Error("expected group-2 in result")
		}
	})

	t.Run("idempotent on conflict returns same id", func(t *testing.T) {
		insertMinimalRun(t, db, "run-ng-idempotent")
		insertMinimalPhaseRun(t, db, "run-ng-idempotent", "wf-ng-idempotent", "run-ng-idempotent-phase", 1)

		row := NodeGroupRunRow{
			WorkflowID:    "wf-ng-idempotent",
			RunID:         "run-ng-idem-g1",
			NodeHostnames: []string{"host10"},
			GroupID:       "idem-group",
			GroupType:     "type-x",
			Status:        ScreenTestRunStatusRunning,
			TestStatus:    HostStatusScheduled,
		}

		first, err := InsertNodeGroupRunsBatch(t.Context(), db, InsertNodeGroupRunsBatchArgs{
			PhaseRunID: "wf-ng-idempotent",
			Rows:       []NodeGroupRunRow{row},
		})
		if err != nil {
			t.Fatalf("first insert: %v", err)
		}

		second, err := InsertNodeGroupRunsBatch(t.Context(), db, InsertNodeGroupRunsBatchArgs{
			PhaseRunID: "wf-ng-idempotent",
			Rows:       []NodeGroupRunRow{row},
		})
		if err != nil {
			t.Fatalf("second insert (conflict): %v", err)
		}

		if first["idem-group"] != second["idem-group"] {
			t.Errorf("expected same id on conflict: first=%d second=%d", first["idem-group"], second["idem-group"])
		}
	})

	t.Run("idempotent on conflict multi-row returns same ids", func(t *testing.T) {
		insertMinimalRun(t, db, "run-ng-idem-multi")
		insertMinimalPhaseRun(t, db, "run-ng-idem-multi", "wf-ng-idem-multi", "run-ng-idem-multi-phase", 1)

		rows := []NodeGroupRunRow{
			{WorkflowID: "wf-ng-idem-multi", RunID: "run-idem-m1", NodeHostnames: []string{"h1"}, GroupID: "idem-multi-1", GroupType: "t", Status: ScreenTestRunStatusRunning, TestStatus: HostStatusScheduled},
			{WorkflowID: "wf-ng-idem-multi", RunID: "run-idem-m2", NodeHostnames: []string{"h2"}, GroupID: "idem-multi-2", GroupType: "t", Status: ScreenTestRunStatusRunning, TestStatus: HostStatusScheduled},
			{WorkflowID: "wf-ng-idem-multi", RunID: "run-idem-m3", NodeHostnames: []string{"h3"}, GroupID: "idem-multi-3", GroupType: "t", Status: ScreenTestRunStatusRunning, TestStatus: HostStatusScheduled},
		}

		first, err := InsertNodeGroupRunsBatch(t.Context(), db, InsertNodeGroupRunsBatchArgs{
			PhaseRunID: "wf-ng-idem-multi",
			Rows:       rows,
		})
		if err != nil {
			t.Fatalf("first insert: %v", err)
		}

		second, err := InsertNodeGroupRunsBatch(t.Context(), db, InsertNodeGroupRunsBatchArgs{
			PhaseRunID: "wf-ng-idem-multi",
			Rows:       rows,
		})
		if err != nil {
			t.Fatalf("second insert (conflict): %v", err)
		}

		for _, groupID := range []string{"idem-multi-1", "idem-multi-2", "idem-multi-3"} {
			if first[groupID] != second[groupID] {
				t.Errorf("group %s: expected same id on conflict: first=%d second=%d", groupID, first[groupID], second[groupID])
			}
		}
	})
}

func TestUpdateNodeGroupRun(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()

	insertMinimalRun(t, db, "run-ng-update")
	insertMinimalPhaseRun(t, db, "run-ng-update", "wf-ng-update", "run-ng-update-phase", 1)

	now := time.Now().UTC().Truncate(time.Millisecond)
	rows := []NodeGroupRunRow{
		{
			WorkflowID:    "wf-ng-update",
			RunID:         "run-ng-upd-g1",
			NodeHostnames: []string{"host1"},
			GroupID:       "upd-group-1",
			GroupType:     "type-a",
			Status:        ScreenTestRunStatusRunning,
			TestStatus:    HostStatusScheduled,
		},
	}
	result, err := InsertNodeGroupRunsBatch(t.Context(), db, InsertNodeGroupRunsBatchArgs{
		PhaseRunID: "wf-ng-update",
		Rows:       rows,
	})
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	id := result["upd-group-1"]

	t.Run("nil db returns error", func(t *testing.T) {
		err := UpdateNodeGroupRun(t.Context(), nil, UpdateNodeGroupRunArgs{
			ID:         id,
			Status:     ScreenTestRunStatusCompleted,
			TestStatus: HostStatusPassed,
		})
		if err == nil {
			t.Fatal("expected error for nil db")
		}
	})

	t.Run("update status and test_status", func(t *testing.T) {
		err := UpdateNodeGroupRun(t.Context(), db, UpdateNodeGroupRunArgs{
			ID:         id,
			Status:     ScreenTestRunStatusCompleted,
			TestStatus: HostStatusPassed,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		got, err := GetNodeGroupRunByRunID(t.Context(), db, "run-ng-upd-g1")
		if err != nil {
			t.Fatalf("GetNodeGroupRunByRunID: %v", err)
		}
		if got.Status != ScreenTestRunStatusCompleted {
			t.Errorf("expected status=COMPLETED, got %s", got.Status)
		}
		if got.TestStatus == nil || *got.TestStatus != HostStatusPassed {
			t.Errorf("expected test_status=PASSED, got %v", got.TestStatus)
		}
		// Error must be nil (NULL in DB) when no error is provided — not an empty string
		if got.Error != nil {
			t.Errorf("expected error=nil for successful update, got %q", *got.Error)
		}
	})

	t.Run("update with optional fields", func(t *testing.T) {
		completedAt := now.Add(time.Minute)
		errMsg := "test error"
		validatorResult := []byte(`{"passed":false}`)

		err := UpdateNodeGroupRun(t.Context(), db, UpdateNodeGroupRunArgs{
			ID:              id,
			Status:          ScreenTestRunStatusFailed,
			TestStatus:      HostStatusFailed,
			Error:           &errMsg,
			ValidatorResult: validatorResult,
			CompletedAt:     &completedAt,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		got, err := GetNodeGroupRunByRunID(t.Context(), db, "run-ng-upd-g1")
		if err != nil {
			t.Fatalf("GetNodeGroupRunByRunID: %v", err)
		}
		if got.Status != ScreenTestRunStatusFailed {
			t.Errorf("expected status=FAILED, got %s", got.Status)
		}
		if got.TestStatus == nil || *got.TestStatus != HostStatusFailed {
			t.Errorf("expected test_status=FAILED, got %v", got.TestStatus)
		}
		if got.Error == nil || *got.Error != errMsg {
			t.Errorf("expected error=%q, got %v", errMsg, got.Error)
		}
		if got.CompletedAt == nil || got.CompletedAt.Sub(completedAt).Abs() > time.Second {
			t.Errorf("expected completed_at=%v, got %v", completedAt, got.CompletedAt)
		}
	})

	t.Run("update with started_at", func(t *testing.T) {
		startedAt := now.Add(-time.Minute)
		err := UpdateNodeGroupRun(t.Context(), db, UpdateNodeGroupRunArgs{
			ID:         id,
			Status:     ScreenTestRunStatusRunning,
			TestStatus: HostStatusScheduled,
			StartedAt:  &startedAt,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		got, err := GetNodeGroupRunByRunID(t.Context(), db, "run-ng-upd-g1")
		if err != nil {
			t.Fatalf("GetNodeGroupRunByRunID: %v", err)
		}
		if got.StartedAt == nil || got.StartedAt.Sub(startedAt).Abs() > time.Second {
			t.Errorf("expected started_at=%v, got %v", startedAt, got.StartedAt)
		}
	})

	t.Run("idempotent repeated update produces same result", func(t *testing.T) {
		args := UpdateNodeGroupRunArgs{
			ID:         id,
			Status:     ScreenTestRunStatusCompleted,
			TestStatus: HostStatusPassed,
		}
		if err := UpdateNodeGroupRun(t.Context(), db, args); err != nil {
			t.Fatalf("first update: %v", err)
		}
		if err := UpdateNodeGroupRun(t.Context(), db, args); err != nil {
			t.Fatalf("second update: %v", err)
		}

		got, err := GetNodeGroupRunByRunID(t.Context(), db, "run-ng-upd-g1")
		if err != nil {
			t.Fatalf("GetNodeGroupRunByRunID: %v", err)
		}
		if got.Status != ScreenTestRunStatusCompleted {
			t.Errorf("expected status=COMPLETED after repeated update, got %s", got.Status)
		}
		if got.TestStatus == nil || *got.TestStatus != HostStatusPassed {
			t.Errorf("expected test_status=PASSED after repeated update, got %v", got.TestStatus)
		}
	})
}

func TestGetNodeGroupRunsByPhaseID(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()

	insertMinimalRun(t, db, "run-ng-by-phase")
	phaseID := insertMinimalPhaseRun(t, db, "run-ng-by-phase", "wf-ng-by-phase", "run-ng-by-phase-phase", 1)

	t.Run("nil db returns error", func(t *testing.T) {
		_, err := GetNodeGroupRunsByPhaseID(t.Context(), nil, GetNodeGroupRunsByPhaseIDArgs{PhaseID: phaseID})
		if err == nil {
			t.Fatal("expected error for nil db")
		}
	})

	t.Run("returns empty slice when no rows", func(t *testing.T) {
		got, err := GetNodeGroupRunsByPhaseID(t.Context(), db, GetNodeGroupRunsByPhaseIDArgs{PhaseID: 9999999})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("expected empty slice, got %d rows", len(got))
		}
	})

	t.Run("returns rows for known phase id ordered by id", func(t *testing.T) {
		_, err := InsertNodeGroupRunsBatch(t.Context(), db, InsertNodeGroupRunsBatchArgs{
			PhaseRunID: "wf-ng-by-phase",
			Rows: []NodeGroupRunRow{
				{WorkflowID: "wf-ng-by-phase", RunID: "r-ph-g1", NodeHostnames: []string{"h1"}, GroupID: "ph-group-1", GroupType: "t", Status: ScreenTestRunStatusRunning, TestStatus: HostStatusScheduled},
				{WorkflowID: "wf-ng-by-phase", RunID: "r-ph-g2", NodeHostnames: []string{"h2"}, GroupID: "ph-group-2", GroupType: "t", Status: ScreenTestRunStatusRunning, TestStatus: HostStatusScheduled},
			},
		})
		if err != nil {
			t.Fatalf("setup: %v", err)
		}

		got, err := GetNodeGroupRunsByPhaseID(t.Context(), db, GetNodeGroupRunsByPhaseIDArgs{PhaseID: phaseID})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("expected 2 rows, got %d", len(got))
		}
		if got[0].GroupID != "ph-group-1" {
			t.Errorf("expected first group_id=ph-group-1, got %s", got[0].GroupID)
		}
		if got[1].GroupID != "ph-group-2" {
			t.Errorf("expected second group_id=ph-group-2, got %s", got[1].GroupID)
		}
		for _, r := range got {
			if r.PhaseRunID != phaseID {
				t.Errorf("expected phase_run_id=%d, got %d", phaseID, r.PhaseRunID)
			}
		}
	})

	t.Run("pagination with limit and offset", func(t *testing.T) {
		got, err := GetNodeGroupRunsByPhaseID(t.Context(), db, GetNodeGroupRunsByPhaseIDArgs{PhaseID: phaseID, Limit: 1, Offset: 0})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 1 || got[0].GroupID != "ph-group-1" {
			t.Errorf("expected ph-group-1, got %v", got)
		}

		got, err = GetNodeGroupRunsByPhaseID(t.Context(), db, GetNodeGroupRunsByPhaseIDArgs{PhaseID: phaseID, Limit: 1, Offset: 1})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 1 || got[0].GroupID != "ph-group-2" {
			t.Errorf("expected ph-group-2, got %v", got)
		}
	})

	t.Run("returns only rows for the given phase_id", func(t *testing.T) {
		insertMinimalRun(t, db, "run-ng-isolated")
		otherPhaseID := insertMinimalPhaseRun(t, db, "run-ng-isolated", "wf-ng-isolated", "run-ng-isolated-phase", 1)

		_, err := InsertNodeGroupRunsBatch(t.Context(), db, InsertNodeGroupRunsBatchArgs{
			PhaseRunID: "wf-ng-isolated",
			Rows: []NodeGroupRunRow{
				{WorkflowID: "wf-ng-isolated", RunID: "r-iso-g1", NodeHostnames: []string{"h99"}, GroupID: "iso-group", GroupType: "t", Status: ScreenTestRunStatusRunning, TestStatus: HostStatusScheduled},
			},
		})
		if err != nil {
			t.Fatalf("setup: %v", err)
		}

		got, err := GetNodeGroupRunsByPhaseID(t.Context(), db, GetNodeGroupRunsByPhaseIDArgs{PhaseID: otherPhaseID})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 1 || got[0].GroupID != "iso-group" {
			t.Errorf("expected only iso-group, got %v", got)
		}
	})
}

func TestGetNodeGroupRunByRunID(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()

	insertMinimalRun(t, db, "run-ng-byrunid")
	insertMinimalPhaseRun(t, db, "run-ng-byrunid", "wf-ng-byrunid", "run-ng-byrunid-phase", 1)

	_, err := InsertNodeGroupRunsBatch(t.Context(), db, InsertNodeGroupRunsBatchArgs{
		PhaseRunID: "wf-ng-byrunid",
		Rows: []NodeGroupRunRow{
			{WorkflowID: "wf-ng-byrunid", RunID: "run-byrunid-g1", NodeHostnames: []string{"h1", "h2"}, GroupID: "brid-group-1", GroupType: "type-a", Status: ScreenTestRunStatusRunning, TestStatus: HostStatusScheduled},
			{WorkflowID: "wf-ng-byrunid", RunID: "run-byrunid-g2", NodeHostnames: []string{"h3"}, GroupID: "brid-group-2", GroupType: "type-b", Status: ScreenTestRunStatusRunning, TestStatus: HostStatusScheduled},
			{WorkflowID: "wf-ng-byrunid", RunID: "run-byrunid-g3", NodeHostnames: []string{"h4", "h5", "h6"}, GroupID: "brid-group-3", GroupType: "type-a", Status: ScreenTestRunStatusRunning, TestStatus: HostStatusScheduled},
		},
	})
	if err != nil {
		t.Fatalf("setup: %v", err)
	}

	t.Run("nil db returns error", func(t *testing.T) {
		_, err := GetNodeGroupRunByRunID(t.Context(), nil, "run-byrunid-g1")
		if err == nil {
			t.Fatal("expected error for nil db")
		}
	})

	t.Run("empty runID returns error", func(t *testing.T) {
		_, err := GetNodeGroupRunByRunID(t.Context(), db, "")
		if err == nil {
			t.Fatal("expected error for empty runID")
		}
	})

	t.Run("returns ErrNotFound for unknown runID", func(t *testing.T) {
		_, err := GetNodeGroupRunByRunID(t.Context(), db, "nonexistent-run-id")
		if err != ErrNotFound {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
	})

	t.Run("returns correct run for known runID", func(t *testing.T) {
		cases := []struct {
			runID     string
			groupID   string
			groupType string
			hostnames []string
		}{
			{"run-byrunid-g1", "brid-group-1", "type-a", []string{"h1", "h2"}},
			{"run-byrunid-g2", "brid-group-2", "type-b", []string{"h3"}},
			{"run-byrunid-g3", "brid-group-3", "type-a", []string{"h4", "h5", "h6"}},
		}
		for _, tc := range cases {
			got, err := GetNodeGroupRunByRunID(t.Context(), db, tc.runID)
			if err != nil {
				t.Fatalf("%s: unexpected error: %v", tc.runID, err)
			}
			if got.RunID != tc.runID {
				t.Errorf("%s: expected run_id=%s, got %s", tc.runID, tc.runID, got.RunID)
			}
			if got.GroupID != tc.groupID {
				t.Errorf("%s: expected group_id=%s, got %s", tc.runID, tc.groupID, got.GroupID)
			}
			if got.GroupType != tc.groupType {
				t.Errorf("%s: expected group_type=%s, got %s", tc.runID, tc.groupType, got.GroupType)
			}
			if got.Status != ScreenTestRunStatusRunning {
				t.Errorf("%s: expected status=RUNNING, got %s", tc.runID, got.Status)
			}
			if !slices.Equal(got.NodeHostnames, tc.hostnames) {
				t.Errorf("%s: expected node_hostnames=%v, got %v", tc.runID, tc.hostnames, got.NodeHostnames)
			}
		}
	})
}

func TestScreenTestRunStatusEqualFold(t *testing.T) {
	tests := []struct {
		status ScreenTestRunStatus
		other  string
		want   bool
	}{
		// DB path: uppercase constants match
		{ScreenTestRunStatusRunning, "RUNNING", true},
		{ScreenTestRunStatusCompleted, "COMPLETED", true},
		{ScreenTestRunStatusFailed, "FAILED", true},
		{ScreenTestRunStatusCanceled, "CANCELED", true},
		// Temporal fallback path: title-case from SDK proto String()
		{ScreenTestRunStatusRunning, "Running", true},
		{ScreenTestRunStatusCompleted, "Completed", true},
		{ScreenTestRunStatusFailed, "Failed", true},
		{ScreenTestRunStatusCanceled, "Canceled", true},
		// Non-matching statuses
		{ScreenTestRunStatusRunning, "COMPLETED", false},
		{ScreenTestRunStatusCompleted, "RUNNING", false},
		// Empty string
		{ScreenTestRunStatusRunning, "", false},
	}
	for _, tt := range tests {
		got := tt.status.EqualFold(tt.other)
		if got != tt.want {
			t.Errorf("ScreenTestRunStatus(%q).EqualFold(%q) = %v, want %v", tt.status, tt.other, got, tt.want)
		}
	}
}

func TestTrimNonEmptyStrings(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		input []string
		want  []string
	}{
		{
			name:  "nil input",
			input: nil,
			want:  nil,
		},
		{
			name:  "empty slice",
			input: []string{},
			want:  nil,
		},
		{
			name:  "all whitespace",
			input: []string{"  ", "\t", ""},
			want:  nil,
		},
		{
			name:  "trims surrounding whitespace",
			input: []string{"  foo  ", " bar"},
			want:  []string{"foo", "bar"},
		},
		{
			name:  "filters empty after trim",
			input: []string{"a", "", "  ", "b"},
			want:  []string{"a", "b"},
		},
		{
			name:  "already clean values pass through unchanged",
			input: []string{"alpha", "beta"},
			want:  []string{"alpha", "beta"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := normalizeStrings(tt.input)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("normalizeStrings(%v) = %v, want %v", tt.input, got, tt.want)
			}
		})
	}
}

func TestNormalizeNodeSelectionFilter(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		input *NodeSelectionFilter
		want  *NodeSelectionFilter
	}{
		{
			name:  "nil input",
			input: nil,
			want:  nil,
		},
		{
			name:  "all fields empty",
			input: &NodeSelectionFilter{},
			want:  nil,
		},
		{
			name:  "all fields whitespace-only",
			input: &NodeSelectionFilter{SlurmReservation: []string{"\t"}, ExplicitNodes: []string{""}},
			want:  nil,
		},
		{
			name:  "only SlurmReservation set",
			input: &NodeSelectionFilter{SlurmReservation: []string{"reservation-1"}},
			want:  &NodeSelectionFilter{SlurmReservation: []string{"reservation-1"}},
		},
		{
			name:  "only ExplicitNodes set",
			input: &NodeSelectionFilter{ExplicitNodes: []string{"node-1", "node-2"}},
			want:  &NodeSelectionFilter{ExplicitNodes: []string{"node-1", "node-2"}},
		},
		{
			name: "all fields set",
			input: &NodeSelectionFilter{
				SlurmReservation: []string{"reservation-1"},
				ExplicitNodes:    []string{"node-1"},
			},
			want: &NodeSelectionFilter{
				SlurmReservation: []string{"reservation-1"},
				ExplicitNodes:    []string{"node-1"},
			},
		},
		{
			name:  "whitespace trimmed from values",
			input: &NodeSelectionFilter{SlurmReservation: []string{"  reservation-1  "}},
			want:  &NodeSelectionFilter{SlurmReservation: []string{"reservation-1"}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := normalizeNodeSelectionFilter(tt.input)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("normalizeNodeSelectionFilter(%+v) = %+v, want %+v", tt.input, got, tt.want)
			}
		})
	}
}

func TestGetScreenTestOrchestrationRuns(t *testing.T) {
	t.Parallel()

	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	ctx := t.Context()

	now := time.Now()

	insertRun := func(runID, scriptName, entrypointName, requestedBy string, status ScreenTestRunStatus, nodeSelection *NodeSelectionConfig, tags []string, createdAt time.Time) {
		t.Helper()
		run := &ScreenTestRun{
			WorkflowID:     "wf-" + runID,
			RunID:          runID,
			ScriptName:     scriptName,
			EntrypointName: entrypointName,
			NodeSelection:  nodeSelection,
			RequestedBy:    requestedBy,
			Tags:           tags,
			CreatedAt:      createdAt,
			UpdatedAt:      createdAt,
		}
		if err := Insert(ctx, db, run); err != nil {
			t.Fatalf("failed to insert run %s: %v", runID, err)
		}
		if status != "" {
			if err := UpdateScreentestRun(ctx, db, UpdateScreentestRunArgs{RunID: runID, Status: &status}); err != nil {
				t.Fatalf("failed to update status for run %s: %v", runID, err)
			}
		}
	}

	insertRun("run-1", "script-a", "ep-1", "user-alice", ScreenTestRunStatusCompleted,
		&NodeSelectionConfig{ExplicitNodes: []string{"node-x"}}, []string{"tag-a"}, now.Add(-3*time.Hour))
	insertRun("run-2", "script-b", "ep-2", "user-bob", ScreenTestRunStatusFailed,
		&NodeSelectionConfig{ExplicitNodes: []string{"node-y"}}, []string{"tag-b"}, now.Add(-2*time.Hour))
	insertRun("run-3", "script-a", "ep-2", "user-alice", ScreenTestRunStatusRunning,
		&NodeSelectionConfig{SlurmReservation: "resv-1"}, []string{"tag-a", "tag-b"}, now.Add(-1*time.Hour))

	t.Run("nil db returns ErrNilDB", func(t *testing.T) {
		_, err := GetScreenTestOrchestrationRuns(ctx, nil, GetScreenTestOrchestrationRunsArgs{Page: 1, PageSize: 10})
		if err != ErrNilDB {
			t.Errorf("expected ErrNilDB, got %v", err)
		}
	})

	t.Run("no filters returns all runs", func(t *testing.T) {
		result, err := GetScreenTestOrchestrationRuns(ctx, db, GetScreenTestOrchestrationRunsArgs{Page: 1, PageSize: 10})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.TotalResults != 3 {
			t.Errorf("expected 3 total results, got %d", result.TotalResults)
		}
		if len(result.ScreenTestRuns) != 3 {
			t.Errorf("expected 3 runs, got %d", len(result.ScreenTestRuns))
		}
	})

	t.Run("filter by script_name", func(t *testing.T) {
		result, err := GetScreenTestOrchestrationRuns(ctx, db, GetScreenTestOrchestrationRunsArgs{
			Page: 1, PageSize: 10, ScriptName: []string{"script-a"},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.TotalResults != 2 {
			t.Errorf("expected 2 results, got %d", result.TotalResults)
		}
		for _, r := range result.ScreenTestRuns {
			if r.ScriptName != "script-a" {
				t.Errorf("expected script-a, got %s", r.ScriptName)
			}
		}
	})

	t.Run("filter by entrypoint_name", func(t *testing.T) {
		result, err := GetScreenTestOrchestrationRuns(ctx, db, GetScreenTestOrchestrationRunsArgs{
			Page: 1, PageSize: 10, EntrypointName: []string{"ep-2"},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.TotalResults != 2 {
			t.Errorf("expected 2 results, got %d", result.TotalResults)
		}
	})

	t.Run("filter by status", func(t *testing.T) {
		result, err := GetScreenTestOrchestrationRuns(ctx, db, GetScreenTestOrchestrationRunsArgs{
			Page: 1, PageSize: 10, Statuses: []ScreenTestRunStatus{ScreenTestRunStatusCompleted},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.TotalResults != 1 {
			t.Errorf("expected 1 result, got %d", result.TotalResults)
		}
		if result.ScreenTestRuns[0].RunID != "run-1" {
			t.Errorf("expected run-1, got %s", result.ScreenTestRuns[0].RunID)
		}
	})

	t.Run("filter by run_id", func(t *testing.T) {
		result, err := GetScreenTestOrchestrationRuns(ctx, db, GetScreenTestOrchestrationRunsArgs{
			Page: 1, PageSize: 10, RunID: "run-2",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.TotalResults != 1 {
			t.Errorf("expected 1 result, got %d", result.TotalResults)
		}
		if result.ScreenTestRuns[0].RunID != "run-2" {
			t.Errorf("expected run-2, got %s", result.ScreenTestRuns[0].RunID)
		}
	})

	t.Run("filter by tag", func(t *testing.T) {
		result, err := GetScreenTestOrchestrationRuns(ctx, db, GetScreenTestOrchestrationRunsArgs{
			Page: 1, PageSize: 10, Tags: []string{"tag-b"},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.TotalResults != 2 {
			t.Errorf("expected 2 results for tag-b, got %d", result.TotalResults)
		}
	})

	t.Run("filter by tag isolates by tenant", func(t *testing.T) {
		// Seed an other-tenant row that re-uses the same tag value and
		// the same run_id as a default-tenant row. Without tenant scoping
		// on the EXISTS subquery in GetScreenTestOrchestrationRuns, the
		// other-tenant run_tag would let the default-tenant query
		// false-match against the cross-tenant association.
		otherTenant := uuid.New()
		otherCtx := ctxForTenant(t, otherTenant)
		if err := Insert(otherCtx, db, &ScreenTestRun{
			WorkflowID: "wf-run-1", RunID: "run-1",
			ScriptName: "script-other", EntrypointName: "ep-other",
			NodeSelection: &NodeSelectionConfig{ExplicitNodes: []string{"node-z"}},
			RequestedBy:   "user-other", Tags: []string{"tag-b"},
			CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("seed other-tenant run: %v", err)
		}
		result, err := GetScreenTestOrchestrationRuns(ctx, db, GetScreenTestOrchestrationRunsArgs{
			Page: 1, PageSize: 10, Tags: []string{"tag-b"},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.TotalResults != 2 {
			t.Errorf("expected 2 results for tag-b (default tenant), got %d", result.TotalResults)
		}
		for _, r := range result.ScreenTestRuns {
			if r.ScriptName == "script-other" {
				t.Errorf("default-tenant query returned other-tenant run %q", r.RunID)
			}
		}
	})

	t.Run("filter by requested_by", func(t *testing.T) {
		result, err := GetScreenTestOrchestrationRuns(ctx, db, GetScreenTestOrchestrationRunsArgs{
			Page: 1, PageSize: 10, RequestedBy: []string{"user-alice"},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.TotalResults != 2 {
			t.Errorf("expected 2 results for user-alice, got %d", result.TotalResults)
		}
	})

	t.Run("filter by date range", func(t *testing.T) {
		result, err := GetScreenTestOrchestrationRuns(ctx, db, GetScreenTestOrchestrationRunsArgs{
			Page:          1,
			PageSize:      10,
			CreatedAfter:  now.Add(-2*time.Hour - 30*time.Minute),
			CreatedBefore: now,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.TotalResults != 2 {
			t.Errorf("expected 2 results in date range, got %d", result.TotalResults)
		}
	})

	t.Run("filter by node selection slurm_reservation", func(t *testing.T) {
		result, err := GetScreenTestOrchestrationRuns(ctx, db, GetScreenTestOrchestrationRunsArgs{
			Page:     1,
			PageSize: 10,
			NodeSelectionFilter: &NodeSelectionFilter{
				SlurmReservation: []string{"resv-1"},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.TotalResults != 1 {
			t.Errorf("expected 1 result for resv-1, got %d", result.TotalResults)
		}
		if result.ScreenTestRuns[0].RunID != "run-3" {
			t.Errorf("expected run-3, got %s", result.ScreenTestRuns[0].RunID)
		}
	})

	t.Run("filter by explicit node", func(t *testing.T) {
		// insert a run with explicit nodes
		insertRun("run-explicit", "script-c", "ep-3", "user-carol", ScreenTestRunStatusCompleted,
			&NodeSelectionConfig{ExplicitNodes: []string{"node-abc", "node-def"}}, nil, now)

		result, err := GetScreenTestOrchestrationRuns(ctx, db, GetScreenTestOrchestrationRunsArgs{
			Page:     1,
			PageSize: 10,
			NodeSelectionFilter: &NodeSelectionFilter{
				ExplicitNodes: []string{"node-abc"},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.TotalResults != 1 {
			t.Errorf("expected 1 result for node-abc, got %d", result.TotalResults)
		}
		if result.ScreenTestRuns[0].RunID != "run-explicit" {
			t.Errorf("expected run-explicit, got %s", result.ScreenTestRuns[0].RunID)
		}
	})

	t.Run("whitespace-only node selection filter is ignored", func(t *testing.T) {
		result, err := GetScreenTestOrchestrationRuns(ctx, db, GetScreenTestOrchestrationRunsArgs{
			Page:     1,
			PageSize: 10,
			NodeSelectionFilter: &NodeSelectionFilter{
				SlurmReservation: []string{"  "},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		// whitespace normalizes to nil filter, so all runs are returned
		if result.TotalResults < 3 {
			t.Errorf("expected all runs, got %d", result.TotalResults)
		}
	})

	t.Run("filter by node hostname", func(t *testing.T) {
		runA := "run-node-filter-a"
		runB := "run-node-filter-b"
		insertRun(runA, "script-x", "ep-x", "user-alice", ScreenTestRunStatusCompleted, &NodeSelectionConfig{}, nil, now)
		insertRun(runB, "script-x", "ep-x", "user-alice", ScreenTestRunStatusCompleted, &NodeSelectionConfig{}, nil, now)
		if err := AddNodesToRun(ctx, db, runA, []string{"host-match", "host-other"}); err != nil {
			t.Fatalf("addNodesToRun: %v", err)
		}
		if err := AddNodesToRun(ctx, db, runB, []string{"host-other"}); err != nil {
			t.Fatalf("addNodesToRun: %v", err)
		}

		result, err := GetScreenTestOrchestrationRuns(ctx, db, GetScreenTestOrchestrationRunsArgs{
			Page: 1, PageSize: 10,
			NodeHostnamePrefix: "host-match",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.TotalResults != 1 {
			t.Errorf("expected 1 result, got %d", result.TotalResults)
		}
		if result.ScreenTestRuns[0].RunID != runA {
			t.Errorf("expected %s, got %s", runA, result.ScreenTestRuns[0].RunID)
		}
	})

	t.Run("node hostname filter returns nothing when no match", func(t *testing.T) {
		result, err := GetScreenTestOrchestrationRuns(ctx, db, GetScreenTestOrchestrationRunsArgs{
			Page: 1, PageSize: 10,
			NodeHostnamePrefix: "host-does-not-exist",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.TotalResults != 0 {
			t.Errorf("expected 0 results, got %d", result.TotalResults)
		}
	})

	t.Run("node hostname filter matches by prefix not exact", func(t *testing.T) {
		runA := "run-prefix-a"
		runB := "run-prefix-b"
		insertRun(runA, "script-x", "ep-x", "user-alice", ScreenTestRunStatusCompleted, &NodeSelectionConfig{}, nil, now)
		insertRun(runB, "script-x", "ep-x", "user-alice", ScreenTestRunStatusCompleted, &NodeSelectionConfig{}, nil, now)
		if err := AddNodesToRun(ctx, db, runA, []string{"prefix-node-abc123"}); err != nil {
			t.Fatalf("AddNodesToRun: %v", err)
		}
		if err := AddNodesToRun(ctx, db, runB, []string{"prefix-node-xyz"}); err != nil {
			t.Fatalf("AddNodesToRun: %v", err)
		}

		result, err := GetScreenTestOrchestrationRuns(ctx, db, GetScreenTestOrchestrationRunsArgs{
			Page: 1, PageSize: 10,
			NodeHostnamePrefix: "prefix-node-abc",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.TotalResults != 1 {
			t.Errorf("expected 1 result, got %d", result.TotalResults)
		}
		if len(result.ScreenTestRuns) > 0 && result.ScreenTestRuns[0].RunID != runA {
			t.Errorf("expected %s, got %s", runA, result.ScreenTestRuns[0].RunID)
		}
	})

	t.Run("node hostname filter escapes SQL wildcards", func(t *testing.T) {
		// _ would match any single character if unescaped; only host_exact should match host_
		runUnderscore := "run-wc-underscore"
		runOther := "run-wc-other"
		insertRun(runUnderscore, "script-x", "ep-x", "user-alice", ScreenTestRunStatusCompleted, &NodeSelectionConfig{}, nil, now)
		insertRun(runOther, "script-x", "ep-x", "user-alice", ScreenTestRunStatusCompleted, &NodeSelectionConfig{}, nil, now)
		if err := AddNodesToRun(ctx, db, runUnderscore, []string{"host_exact"}); err != nil {
			t.Fatalf("AddNodesToRun: %v", err)
		}
		if err := AddNodesToRun(ctx, db, runOther, []string{"hostXother"}); err != nil {
			t.Fatalf("AddNodesToRun: %v", err)
		}

		underscoreResult, err := GetScreenTestOrchestrationRuns(ctx, db, GetScreenTestOrchestrationRunsArgs{
			Page: 1, PageSize: 10,
			NodeHostnamePrefix: "host_",
		})
		if err != nil {
			t.Fatalf("underscore: unexpected error: %v", err)
		}
		if underscoreResult.TotalResults != 1 {
			t.Errorf("underscore: expected 1 result, got %d", underscoreResult.TotalResults)
		}
		if len(underscoreResult.ScreenTestRuns) > 0 && underscoreResult.ScreenTestRuns[0].RunID != runUnderscore {
			t.Errorf("underscore: expected %s, got %s", runUnderscore, underscoreResult.ScreenTestRuns[0].RunID)
		}

		// % would match any string if unescaped; 100%-done and 1000-nope both start with "100",
		// but only 100%-done starts with the literal string "100%"
		runPct := "run-wc-pct"
		runPctOther := "run-wc-pct-other"
		insertRun(runPct, "script-x", "ep-x", "user-alice", ScreenTestRunStatusCompleted, &NodeSelectionConfig{}, nil, now)
		insertRun(runPctOther, "script-x", "ep-x", "user-alice", ScreenTestRunStatusCompleted, &NodeSelectionConfig{}, nil, now)
		if err = AddNodesToRun(ctx, db, runPct, []string{"100%-done"}); err != nil {
			t.Fatalf("AddNodesToRun: %v", err)
		}
		if err = AddNodesToRun(ctx, db, runPctOther, []string{"1000-nope"}); err != nil {
			t.Fatalf("AddNodesToRun: %v", err)
		}

		pctResult, err := GetScreenTestOrchestrationRuns(ctx, db, GetScreenTestOrchestrationRunsArgs{
			Page: 1, PageSize: 10,
			NodeHostnamePrefix: "100%",
		})
		if err != nil {
			t.Fatalf("percent: unexpected error: %v", err)
		}
		if pctResult.TotalResults != 1 {
			t.Errorf("percent: expected 1 result, got %d", pctResult.TotalResults)
		}
		if len(pctResult.ScreenTestRuns) > 0 && pctResult.ScreenTestRuns[0].RunID != runPct {
			t.Errorf("percent: expected %s, got %s", runPct, pctResult.ScreenTestRuns[0].RunID)
		}
	})

	t.Run("pagination", func(t *testing.T) {
		page1, err := GetScreenTestOrchestrationRuns(ctx, db, GetScreenTestOrchestrationRunsArgs{Page: 1, PageSize: 2})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		page2, err := GetScreenTestOrchestrationRuns(ctx, db, GetScreenTestOrchestrationRunsArgs{Page: 2, PageSize: 2})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(page1.ScreenTestRuns) != 2 {
			t.Errorf("expected 2 runs on page 1, got %d", len(page1.ScreenTestRuns))
		}
		if page1.ScreenTestRuns[0].RunID == page2.ScreenTestRuns[0].RunID {
			t.Error("pages overlap: same run appeared on both pages")
		}
	})

	t.Run("deterministic ordering when timestamps collide", func(t *testing.T) {
		sameTime := now.Add(-10 * time.Minute)
		insertRun("run-tie-1", "script-tie", "ep-tie", "user-tie", ScreenTestRunStatusCompleted,
			&NodeSelectionConfig{ExplicitNodes: []string{"node-tie"}}, nil, sameTime)
		insertRun("run-tie-2", "script-tie", "ep-tie", "user-tie", ScreenTestRunStatusCompleted,
			&NodeSelectionConfig{ExplicitNodes: []string{"node-tie"}}, nil, sameTime)

		page1, err := GetScreenTestOrchestrationRuns(ctx, db, GetScreenTestOrchestrationRunsArgs{
			Page: 1, PageSize: 1, ScriptName: []string{"script-tie"},
		})
		if err != nil {
			t.Fatalf("page 1: %v", err)
		}
		page2, err := GetScreenTestOrchestrationRuns(ctx, db, GetScreenTestOrchestrationRunsArgs{
			Page: 2, PageSize: 1, ScriptName: []string{"script-tie"},
		})
		if err != nil {
			t.Fatalf("page 2: %v", err)
		}
		if len(page1.ScreenTestRuns) != 1 || len(page2.ScreenTestRuns) != 1 {
			t.Fatalf("expected 1 run per page, got page1=%d page2=%d",
				len(page1.ScreenTestRuns), len(page2.ScreenTestRuns))
		}
		if page1.ScreenTestRuns[0].RunID == page2.ScreenTestRuns[0].RunID {
			t.Errorf("tied-timestamp pagination overlap: %s appeared on both pages",
				page1.ScreenTestRuns[0].RunID)
		}
	})
}

func TestGetScreenTestScriptEntrypointPairs(t *testing.T) {
	t.Parallel()

	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	ctx := t.Context()

	insertRun := func(runID, scriptName, entrypointName string) {
		t.Helper()
		run := &ScreenTestRun{
			WorkflowID:     "wf-" + runID,
			RunID:          runID,
			ScriptName:     scriptName,
			EntrypointName: entrypointName,
			NodeSelection:  &NodeSelectionConfig{ExplicitNodes: []string{"test-node"}},
			RequestedBy:    "test-user",
		}
		if err := Insert(ctx, db, run); err != nil {
			t.Fatalf("failed to insert run %s: %v", runID, err)
		}
	}

	t.Run("empty table returns empty slice", func(t *testing.T) {
		pairs, err := GetScreenTestScriptEntrypointPairs(ctx, db)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(pairs) != 0 {
			t.Errorf("expected empty slice, got %v", pairs)
		}
	})

	insertRun("run-1", "script-b", "ep-2")
	insertRun("run-2", "script-a", "ep-1")
	insertRun("run-3", "script-a", "ep-2")
	insertRun("run-4", "script-b", "ep-1")

	t.Run("returns all distinct pairs ordered by script then entrypoint", func(t *testing.T) {
		pairs, err := GetScreenTestScriptEntrypointPairs(ctx, db)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := []ScriptEntrypointPair{
			{ScriptName: "script-a", EntrypointName: "ep-1"},
			{ScriptName: "script-a", EntrypointName: "ep-2"},
			{ScriptName: "script-b", EntrypointName: "ep-1"},
			{ScriptName: "script-b", EntrypointName: "ep-2"},
		}
		if !reflect.DeepEqual(pairs, want) {
			t.Errorf("expected %v, got %v", want, pairs)
		}
	})

	// Insert a duplicate run with the same script/entrypoint pair as run-1.
	insertRun("run-5", "script-b", "ep-2")

	t.Run("duplicate pairs are deduplicated", func(t *testing.T) {
		pairs, err := GetScreenTestScriptEntrypointPairs(ctx, db)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(pairs) != 4 {
			t.Errorf("expected 4 distinct pairs, got %d: %v", len(pairs), pairs)
		}
	})

	// Insert a run with an empty script_name and one with an empty entrypoint_name.
	insertRun("run-empty-script", "", "ep-1")
	insertRun("run-empty-ep", "script-c", "")

	t.Run("rows with empty script_name or entrypoint_name are excluded", func(t *testing.T) {
		pairs, err := GetScreenTestScriptEntrypointPairs(ctx, db)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		for _, p := range pairs {
			if p.ScriptName == "" || p.EntrypointName == "" {
				t.Errorf("got pair with empty field: %+v", p)
			}
		}
	})
}

func TestToggleSubscription(t *testing.T) {
	t.Parallel()

	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	ctx := t.Context()

	insertMinimalRun(t, db, "sub-run-1")

	t.Run("subscribe", func(t *testing.T) {
		subscribed, err := ToggleSubscription(ctx, db, "user@example.com", "sub-run-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !subscribed {
			t.Error("expected subscribed=true after first toggle")
		}
	})

	t.Run("unsubscribe", func(t *testing.T) {
		subscribed, err := ToggleSubscription(ctx, db, "user@example.com", "sub-run-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if subscribed {
			t.Error("expected subscribed=false after second toggle")
		}
	})

	t.Run("resubscribe", func(t *testing.T) {
		subscribed, err := ToggleSubscription(ctx, db, "user@example.com", "sub-run-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !subscribed {
			t.Error("expected subscribed=true after third toggle")
		}
	})

	t.Run("different users are independent", func(t *testing.T) {
		_, err := ToggleSubscription(ctx, db, "other@example.com", "sub-run-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		// user@example.com is still subscribed from previous subtest
		ids, err := GetSubscribedRunIDs(ctx, db, "user@example.com", []string{"sub-run-1"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !ids["sub-run-1"] {
			t.Error("user@example.com should still be subscribed")
		}
	})

	t.Run("cascade delete removes subscription", func(t *testing.T) {
		insertMinimalRun(t, db, "sub-run-cascade")
		if _, err := ToggleSubscription(ctx, db, "user@example.com", "sub-run-cascade"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if _, err := db.Exec(ctx, `DELETE FROM screentest_runs WHERE run_id = 'sub-run-cascade'`); err != nil {
			t.Fatalf("failed to delete run: %v", err)
		}
		ids, err := GetSubscribedRunIDs(ctx, db, "user@example.com", []string{"sub-run-cascade"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if ids["sub-run-cascade"] {
			t.Error("subscription should have been cascade-deleted with the run")
		}
	})
}

func TestGetSubscribedRunIDs(t *testing.T) {
	t.Parallel()

	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	ctx := t.Context()

	for _, id := range []string{"gsub-run-1", "gsub-run-2", "gsub-run-3"} {
		insertMinimalRun(t, db, id)
	}
	if _, err := ToggleSubscription(ctx, db, "user@example.com", "gsub-run-1"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := ToggleSubscription(ctx, db, "user@example.com", "gsub-run-3"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	t.Run("returns only subscribed runs within the given set", func(t *testing.T) {
		ids, err := GetSubscribedRunIDs(ctx, db, "user@example.com", []string{"gsub-run-1", "gsub-run-2", "gsub-run-3"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !ids["gsub-run-1"] {
			t.Error("expected gsub-run-1 to be subscribed")
		}
		if ids["gsub-run-2"] {
			t.Error("expected gsub-run-2 to not be subscribed")
		}
		if !ids["gsub-run-3"] {
			t.Error("expected gsub-run-3 to be subscribed")
		}
	})

	t.Run("empty run ID list returns empty map", func(t *testing.T) {
		ids, err := GetSubscribedRunIDs(ctx, db, "user@example.com", []string{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(ids) != 0 {
			t.Errorf("expected empty map, got %v", ids)
		}
	})

	t.Run("different user sees no subscriptions", func(t *testing.T) {
		ids, err := GetSubscribedRunIDs(ctx, db, "other@example.com", []string{"gsub-run-1", "gsub-run-2", "gsub-run-3"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(ids) != 0 {
			t.Errorf("expected no subscriptions for other user, got %v", ids)
		}
	})
}

// ctxForTenant returns a context carrying tenantUUID via the activity-context
// path that ResolveUUIDFromContext reads. Mirrors the temporalindexer
// two-tenant tests.
func ctxForTenant(t *testing.T, tenantUUID uuid.UUID) context.Context {
	t.Helper()
	return tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String())
}

// TestScreenTestData_TenantIsolation is the cross-tenant isolation
// suite for the core-run cluster. Each subtest writes under tenant A and
// asserts tenant B cannot read the same row. run_id is per-tenant unique after
// migration 165, so both tenants deliberately reuse the same run_id
// to prove the predicates — not id uniqueness — do the scoping.
func TestScreenTestData_TenantIsolation(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()

	tenantA := uuid.New()
	tenantB := uuid.New()
	ctxA := ctxForTenant(t, tenantA)
	ctxB := ctxForTenant(t, tenantB)

	newRun := func(runID, requestedBy string) *ScreenTestRun {
		return &ScreenTestRun{
			WorkflowID:    "wf-" + requestedBy,
			RunID:         runID,
			NodeSelection: &NodeSelectionConfig{ExplicitNodes: []string{"node-1"}},
			RequestedBy:   requestedBy,
		}
	}

	t.Run("GetScreenTestRun isolates by tenant on a shared run_id", func(t *testing.T) {
		const runID = "iso-run"
		if err := Insert(ctxA, db, newRun(runID, "owner-a")); err != nil {
			t.Fatalf("insert A: %v", err)
		}
		if err := Insert(ctxB, db, newRun(runID, "owner-b")); err != nil {
			t.Fatalf("insert B: %v", err)
		}

		gotA, err := GetScreenTestRun(ctxA, db, runID)
		if err != nil {
			t.Fatalf("GetScreenTestRun(A): %v", err)
		}
		if gotA.RequestedBy != "owner-a" {
			t.Errorf("tenant A read got requested_by=%q, want owner-a", gotA.RequestedBy)
		}
		gotB, err := GetScreenTestRun(ctxB, db, runID)
		if err != nil {
			t.Fatalf("GetScreenTestRun(B): %v", err)
		}
		if gotB.RequestedBy != "owner-b" {
			t.Errorf("tenant B read got requested_by=%q, want owner-b", gotB.RequestedBy)
		}
	})

	t.Run("GetScreenTestRunsById returns only the caller tenant's rows", func(t *testing.T) {
		const runID = "iso-byid"
		if err := Insert(ctxA, db, newRun(runID, "byid-a")); err != nil {
			t.Fatalf("insert A: %v", err)
		}
		if err := Insert(ctxB, db, newRun(runID, "byid-b")); err != nil {
			t.Fatalf("insert B: %v", err)
		}
		runs, err := GetScreenTestRunsById(ctxA, db, []string{runID})
		if err != nil {
			t.Fatalf("GetScreenTestRunsById(A): %v", err)
		}
		if len(runs) != 1 || runs[0].RequestedBy != "byid-a" {
			t.Errorf("tenant A got %d rows %+v, want exactly its own", len(runs), runs)
		}
	})

	t.Run("GetLatestScreenTestRunIDByWorkflowID does not cross tenants", func(t *testing.T) {
		runA := newRun("iso-wf-a", "wf-owner-a")
		runA.WorkflowID = "shared-wf"
		if err := Insert(ctxA, db, runA); err != nil {
			t.Fatalf("insert A: %v", err)
		}
		if _, err := GetLatestScreenTestRunIDByWorkflowID(ctxB, db, "shared-wf"); !errors.Is(err, ErrNotFound) {
			t.Errorf("tenant B lookup: got err %v, want ErrNotFound", err)
		}
		gotID, err := GetLatestScreenTestRunIDByWorkflowID(ctxA, db, "shared-wf")
		if err != nil || gotID != "iso-wf-a" {
			t.Errorf("tenant A lookup: got (%q, %v), want (iso-wf-a, nil)", gotID, err)
		}
	})

	t.Run("getRunHostnames isolates run nodes", func(t *testing.T) {
		const runID = "iso-nodes"
		if err := Insert(ctxA, db, newRun(runID, "nodes-a")); err != nil {
			t.Fatalf("insert A: %v", err)
		}
		if err := AddNodesToRun(ctxA, db, runID, []string{"host-a1", "host-a2"}); err != nil {
			t.Fatalf("AddNodesToRun(A): %v", err)
		}
		hostsB, err := getRunHostnames(ctxB, db, runID)
		if err != nil {
			t.Fatalf("getRunHostnames(B): %v", err)
		}
		if len(hostsB) != 0 {
			t.Errorf("tenant B saw run nodes %v, want none", hostsB)
		}
		hostsA, err := getRunHostnames(ctxA, db, runID)
		if err != nil {
			t.Fatalf("getRunHostnames(A): %v", err)
		}
		if len(hostsA) != 2 {
			t.Errorf("tenant A saw %d run nodes, want 2", len(hostsA))
		}
	})

	t.Run("phase runs isolate by tenant", func(t *testing.T) {
		const runID = "iso-phase"
		if err := Insert(ctxA, db, newRun(runID, "phase-a")); err != nil {
			t.Fatalf("insert A: %v", err)
		}
		if _, err := InsertPhaseRun(ctxA, db, InsertPhaseRunArgs{
			ScreenTestRunID: runID,
			WorkflowID:      "wf-phase-a",
			RunID:           runID,
			PhaseNumber:     1,
			PhaseName:       "phase-1",
			StartedAt:       time.Now(),
			Input:           []byte("{}"),
		}); err != nil {
			t.Fatalf("InsertPhaseRun(A): %v", err)
		}
		phasesB, err := GetPhaseRunsByScreenTestRunID(ctxB, db, runID)
		if err != nil {
			t.Fatalf("GetPhaseRunsByScreenTestRunID(B): %v", err)
		}
		if len(phasesB) != 0 {
			t.Errorf("tenant B saw %d phase runs, want none", len(phasesB))
		}
		phasesA, err := GetPhaseRunsByScreenTestRunID(ctxA, db, runID)
		if err != nil {
			t.Fatalf("GetPhaseRunsByScreenTestRunID(A): %v", err)
		}
		if len(phasesA) != 1 {
			t.Errorf("tenant A saw %d phase runs, want 1", len(phasesA))
		}
	})

	t.Run("subscriptions isolate by tenant", func(t *testing.T) {
		const runID = "iso-sub"
		if err := Insert(ctxA, db, newRun(runID, "sub-a")); err != nil {
			t.Fatalf("insert A: %v", err)
		}
		if _, err := ToggleSubscription(ctxA, db, "user@example.com", runID); err != nil {
			t.Fatalf("ToggleSubscription(A): %v", err)
		}
		subsB, err := GetSubscribers(ctxB, db, runID)
		if err != nil {
			t.Fatalf("GetSubscribers(B): %v", err)
		}
		if len(subsB) != 0 {
			t.Errorf("tenant B saw subscribers %v, want none", subsB)
		}
		subsA, err := GetSubscribers(ctxA, db, runID)
		if err != nil {
			t.Fatalf("GetSubscribers(A): %v", err)
		}
		if len(subsA) != 1 {
			t.Errorf("tenant A saw %d subscribers, want 1", len(subsA))
		}
	})

	t.Run("node group runs isolate by tenant", func(t *testing.T) {
		const runID = "iso-ngr"
		if err := Insert(ctxA, db, newRun(runID, "ngr-a")); err != nil {
			t.Fatalf("insert A: %v", err)
		}
		phaseID, err := InsertPhaseRun(ctxA, db, InsertPhaseRunArgs{
			ScreenTestRunID: runID,
			WorkflowID:      "wf-ngr-a",
			RunID:           runID,
			PhaseNumber:     1,
			PhaseName:       "phase-1",
			StartedAt:       time.Now(),
			Input:           []byte("{}"),
		})
		if err != nil {
			t.Fatalf("InsertPhaseRun(A): %v", err)
		}
		if _, err = InsertNodeGroupRunsBatch(ctxA, db, InsertNodeGroupRunsBatchArgs{
			PhaseRunID: "wf-ngr-a",
			Rows: []NodeGroupRunRow{{
				WorkflowID:    "wf-ngr-a",
				RunID:         "ngr-group-run",
				NodeHostnames: []string{"host-a"},
				GroupID:       "g1",
				GroupType:     "type-a",
				Status:        ScreenTestRunStatusRunning,
				TestStatus:    HostStatusScheduled,
			}},
		}); err != nil {
			t.Fatalf("InsertNodeGroupRunsBatch(A): %v", err)
		}

		// run_id is per-tenant unique; tenant B must not resolve A's group run.
		if _, err = GetNodeGroupRunByRunID(ctxB, db, "ngr-group-run"); !errors.Is(err, ErrNotFound) {
			t.Errorf("GetNodeGroupRunByRunID(B): got err %v, want ErrNotFound", err)
		}
		gotB, err := GetNodeGroupRunsByPhaseID(ctxB, db, GetNodeGroupRunsByPhaseIDArgs{PhaseID: phaseID})
		if err != nil {
			t.Fatalf("GetNodeGroupRunsByPhaseID(B): %v", err)
		}
		if len(gotB) != 0 {
			t.Errorf("tenant B saw %d node group runs, want none", len(gotB))
		}
		gotA, err := GetNodeGroupRunsByPhaseID(ctxA, db, GetNodeGroupRunsByPhaseIDArgs{PhaseID: phaseID})
		if err != nil {
			t.Fatalf("GetNodeGroupRunsByPhaseID(A): %v", err)
		}
		if len(gotA) != 1 {
			t.Errorf("tenant A saw %d node group runs, want 1", len(gotA))
		}

		// workflow_id carries no unique constraint, so give tenant B the same
		// workflow and confirm each side sees only its own group.
		if err = Insert(ctxB, db, newRun(runID, "ngr-a")); err != nil {
			t.Fatalf("insert B: %v", err)
		}
		if _, err = InsertPhaseRun(ctxB, db, InsertPhaseRunArgs{
			ScreenTestRunID: runID,
			WorkflowID:      "wf-ngr-a",
			RunID:           runID,
			PhaseNumber:     1,
			PhaseName:       "phase-1",
			StartedAt:       time.Now(),
			Input:           []byte("{}"),
		}); err != nil {
			t.Fatalf("InsertPhaseRun(B): %v", err)
		}
		if _, err = InsertNodeGroupRunsBatch(ctxB, db, InsertNodeGroupRunsBatchArgs{
			PhaseRunID: "wf-ngr-a",
			Rows: []NodeGroupRunRow{{
				WorkflowID:    "wf-ngr-a",
				RunID:         "ngr-group-run",
				NodeHostnames: []string{"host-b"},
				GroupID:       "g1-b",
				GroupType:     "type-b",
				Status:        ScreenTestRunStatusRunning,
				TestStatus:    HostStatusScheduled,
			}},
		}); err != nil {
			t.Fatalf("InsertNodeGroupRunsBatch(B): %v", err)
		}

		for _, tc := range []struct {
			name    string
			ctx     context.Context
			wantGrp string
		}{
			{"A", ctxA, "g1"},
			{"B", ctxB, "g1-b"},
		} {
			res, wfErr := GetNodeGroupRunsByWorkflowID(tc.ctx, db, GetNodeGroupRunsByWorkflowIDArgs{WorkflowID: "wf-ngr-a"})
			if wfErr != nil {
				t.Fatalf("GetNodeGroupRunsByWorkflowID(%s): %v", tc.name, wfErr)
			}
			if len(res.NodeGroupRuns) != 1 || res.TotalResults != 1 {
				t.Fatalf("tenant %s saw %d node group runs (total %d), want 1 and 1",
					tc.name, len(res.NodeGroupRuns), res.TotalResults)
			}
			if got := res.NodeGroupRuns[0].GroupID; got != tc.wantGrp {
				t.Errorf("tenant %s saw group %q, want %q", tc.name, got, tc.wantGrp)
			}
		}
	})

	t.Run("GetLatestRunForNode isolates by tenant on a shared hostname", func(t *testing.T) {
		const runID = "iso-node-latest"
		if err := Insert(ctxA, db, newRun(runID, "nl-a")); err != nil {
			t.Fatalf("insert A: %v", err)
		}
		if err := AddNodesToRun(ctxA, db, runID, []string{"shared-host"}); err != nil {
			t.Fatalf("AddNodesToRun(A): %v", err)
		}
		// The runs<->runs_nodes join carries tenant equality; tenant B must not
		// resolve A's run via a hostname they happen to share.
		if _, err := GetLatestRunForNode(ctxB, db, "shared-host"); !errors.Is(err, ErrNotFound) {
			t.Errorf("GetLatestRunForNode(B): got err %v, want ErrNotFound", err)
		}
		gotA, err := GetLatestRunForNode(ctxA, db, "shared-host")
		if err != nil {
			t.Fatalf("GetLatestRunForNode(A): %v", err)
		}
		if gotA.RequestedBy != "nl-a" {
			t.Errorf("tenant A got requested_by=%q, want nl-a", gotA.RequestedBy)
		}
	})

	t.Run("UpdateScreentestRun does not cross tenants on a shared run_id", func(t *testing.T) {
		const runID = "iso-upd"
		if err := Insert(ctxA, db, newRun(runID, "upd-a")); err != nil {
			t.Fatalf("insert A: %v", err)
		}
		if err := Insert(ctxB, db, newRun(runID, "upd-b")); err != nil {
			t.Fatalf("insert B: %v", err)
		}
		completed := ScreenTestRunStatusCompleted
		if err := UpdateScreentestRun(ctxB, db, UpdateScreentestRunArgs{RunID: runID, Status: &completed}); err != nil {
			t.Fatalf("UpdateScreentestRun(B): %v", err)
		}
		gotA, err := GetScreenTestRun(ctxA, db, runID)
		if err != nil {
			t.Fatalf("GetScreenTestRun(A): %v", err)
		}
		if gotA.Status == ScreenTestRunStatusCompleted {
			t.Error("tenant B UpdateScreentestRun leaked into tenant A's run")
		}
	})

	t.Run("tag writes isolate by tenant on a shared run_id and tag value", func(t *testing.T) {
		// Reuse the same run_id AND the same tag value across tenants to
		// prove the tenant predicates on insertTags / UpdateScreenTestRunTags
		// (and on every inner SELECT id FROM screentest_tags) do the
		// scoping — not run_id or tag value uniqueness.
		const runID = "iso-tags"
		const sharedTagValue = "smoke"

		runA := newRun(runID, "tags-a")
		runA.Tags = []string{sharedTagValue}
		runB := newRun(runID, "tags-b")
		runB.Tags = []string{sharedTagValue}

		if err := Insert(ctxA, db, runA); err != nil {
			t.Fatalf("insert A: %v", err)
		}
		if err := Insert(ctxB, db, runB); err != nil {
			t.Fatalf("insert B with shared run_id + tag value: %v", err)
		}

		// Each tenant reads its own tags back; reuse of the value across
		// tenants must not bleed through.
		gotA, err := GetScreenTestRun(ctxA, db, runID)
		if err != nil {
			t.Fatalf("GetScreenTestRun(A): %v", err)
		}
		if len(gotA.Tags) != 1 || gotA.Tags[0] != sharedTagValue {
			t.Errorf("tenant A tags = %v, want exactly [%q]", gotA.Tags, sharedTagValue)
		}

		// Tenant A removes its tag. Tenant B's tag must survive — neither
		// the orphan-cleanup DELETE nor the run_tag DELETE may cross the
		// tenant boundary.
		if err = UpdateScreenTestRunTags(ctxA, db, runID, []string{}); err != nil {
			t.Fatalf("UpdateScreenTestRunTags(A, []): %v", err)
		}

		gotA, err = GetScreenTestRun(ctxA, db, runID)
		if err != nil {
			t.Fatalf("GetScreenTestRun(A) post-clear: %v", err)
		}
		if len(gotA.Tags) != 0 {
			t.Errorf("tenant A tags after clear = %v, want empty", gotA.Tags)
		}

		gotB, err := GetScreenTestRun(ctxB, db, runID)
		if err != nil {
			t.Fatalf("GetScreenTestRun(B): %v", err)
		}
		if len(gotB.Tags) != 1 || gotB.Tags[0] != sharedTagValue {
			t.Errorf("tenant B tags = %v, want [%q] (untouched by tenant A clear)", gotB.Tags, sharedTagValue)
		}
	})

	t.Run("UpdatePhaseRun on a wrong-tenant phase returns ErrNotFound", func(t *testing.T) {
		const runID = "iso-update-phase"
		if err := Insert(ctxA, db, newRun(runID, "phase-upd-a")); err != nil {
			t.Fatalf("insert A: %v", err)
		}
		phaseID, err := InsertPhaseRun(ctxA, db, InsertPhaseRunArgs{
			ScreenTestRunID: runID,
			WorkflowID:      "wf-phase-upd-a",
			RunID:           runID,
			PhaseNumber:     1,
			PhaseName:       "phase-1",
			StartedAt:       time.Now(),
			Input:           []byte("{}"),
		})
		if err != nil {
			t.Fatalf("InsertPhaseRun(A): %v", err)
		}

		err = UpdatePhaseRun(ctxB, db, UpdatePhaseRunArgs{
			ID:          phaseID,
			Status:      ScreenTestRunStatusCompleted,
			CompletedAt: time.Now(),
		})
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("UpdatePhaseRun(B): got err %v, want ErrNotFound", err)
		}
	})

	t.Run("UpdateNodeGroupRun on a wrong-tenant row returns ErrNotFound", func(t *testing.T) {
		const runID = "iso-update-ngr"
		if err := Insert(ctxA, db, newRun(runID, "ngr-upd-a")); err != nil {
			t.Fatalf("insert A: %v", err)
		}
		const phaseWfID = "wf-ngr-upd-a"
		if _, err := InsertPhaseRun(ctxA, db, InsertPhaseRunArgs{
			ScreenTestRunID: runID,
			WorkflowID:      phaseWfID,
			RunID:           runID,
			PhaseNumber:     1,
			PhaseName:       "phase-1",
			StartedAt:       time.Now(),
			Input:           []byte("{}"),
		}); err != nil {
			t.Fatalf("InsertPhaseRun(A): %v", err)
		}
		groupIDs, err := InsertNodeGroupRunsBatch(ctxA, db, InsertNodeGroupRunsBatchArgs{
			PhaseRunID: phaseWfID,
			Rows: []NodeGroupRunRow{{
				WorkflowID:    "wf-ngr-upd-a",
				RunID:         "ngr-run-a",
				NodeHostnames: []string{"node-1"},
				GroupID:       "g1",
				GroupType:     "regular",
				Status:        ScreenTestRunStatusRunning,
				TestStatus:    HostStatusRunning,
			}},
		})
		if err != nil {
			t.Fatalf("InsertNodeGroupRunsBatch(A): %v", err)
		}
		ngrID := groupIDs["g1"]
		if ngrID == 0 {
			t.Fatalf("InsertNodeGroupRunsBatch(A): no id returned")
		}

		// Wrong-tenant update must surface ErrNotFound — otherwise
		// checkpointNodeGroupRunUpdate treats nil as success and the
		// workflow advances while the row stayed unchanged.
		err = UpdateNodeGroupRun(ctxB, db, UpdateNodeGroupRunArgs{
			ID:         ngrID,
			Status:     ScreenTestRunStatusCompleted,
			TestStatus: HostStatusPassed,
		})
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("UpdateNodeGroupRun(B): got err %v, want ErrNotFound", err)
		}
	})
}

func TestScreenTestRunStatus_IsPending(t *testing.T) {
	tests := []struct {
		status ScreenTestRunStatus
		want   bool
	}{
		{ScreenTestRunStatusNotStarted, true},
		{ScreenTestRunStatusRunning, true},
		{ScreenTestRunStatusCompleted, false},
		{ScreenTestRunStatusFailed, false},
		{ScreenTestRunStatusCanceled, false},
		{ScreenTestRunStatusTerminated, false},
		{ScreenTestRunStatusTimedOut, false},
	}
	for _, tt := range tests {
		t.Run(string(tt.status), func(t *testing.T) {
			if got := tt.status.IsPending(); got != tt.want {
				t.Errorf("IsPending(%q) = %v, want %v", tt.status, got, tt.want)
			}
		})
	}
}
