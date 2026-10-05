// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package core

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
)

func TestMaterializedViewManagerRefreshPopulatesUnpopulatedView(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)

	_, err := pool.Exec(ctx, `
		CREATE TABLE refresh_source (
			id integer PRIMARY KEY,
			value text NOT NULL
		);
		INSERT INTO refresh_source (id, value) VALUES (1, 'first'), (2, 'second');
		CREATE MATERIALIZED VIEW refresh_mv AS
		SELECT id, value
		FROM refresh_source
		WITH NO DATA;
		CREATE UNIQUE INDEX refresh_mv_id_idx ON refresh_mv (id);
	`)
	if err != nil {
		t.Fatalf("failed to create refresh test fixture: %v", err)
	}

	manager := &MaterializedViewManager{
		pool:   pool,
		logger: slog.New(slog.DiscardHandler),
		configs: map[string]MaterializedViewManagerConfig{
			"refresh_mv": {
				Name:            "refresh_mv",
				RefreshInterval: 10 * time.Minute,
				HasUniqueIndex:  true,
			},
		},
	}

	populated, err := manager.isMaterializedViewPopulated(ctx, "refresh_mv")
	if err != nil {
		t.Fatalf("failed to query initial populated state: %v", err)
	}
	if populated {
		t.Fatal("expected materialized view to start unpopulated")
	}

	hasUniqueIndex := true
	if _, refreshErr := manager.refreshMaterializedView(ctx, refreshMaterializedViewArgs{
		ViewName:       "refresh_mv",
		HasUniqueIndex: &hasUniqueIndex,
	}); refreshErr != nil {
		t.Fatalf("failed to initially populate materialized view: %v", refreshErr)
	}

	populated, err = manager.isMaterializedViewPopulated(ctx, "refresh_mv")
	if err != nil {
		t.Fatalf("failed to query populated state after refresh: %v", err)
	}
	if !populated {
		t.Fatal("expected materialized view to be populated after refresh")
	}

	var rowCount int
	if queryErr := pool.QueryRow(ctx, `SELECT COUNT(*) FROM refresh_mv`).Scan(&rowCount); queryErr != nil {
		t.Fatalf("failed to count populated rows: %v", queryErr)
	}
	if rowCount != 2 {
		t.Fatalf("expected 2 populated rows, got %d", rowCount)
	}

	if _, execErr := pool.Exec(ctx, `INSERT INTO refresh_source (id, value) VALUES (3, 'third')`); execErr != nil {
		t.Fatalf("failed to add row for second refresh: %v", execErr)
	}

	if refreshErr := manager.Refresh(ctx, "refresh_mv"); refreshErr != nil {
		t.Fatalf("failed to refresh populated materialized view: %v", refreshErr)
	}

	if queryErr := pool.QueryRow(ctx, `SELECT COUNT(*) FROM refresh_mv`).Scan(&rowCount); queryErr != nil {
		t.Fatalf("failed to count rows after second refresh: %v", queryErr)
	}
	if rowCount != 3 {
		t.Fatalf("expected 3 rows after second refresh, got %d", rowCount)
	}
}

func TestMaterializedViewManagerRefreshUsesExplicitUniqueIndexPolicy(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	pool := dbtest.NewMaestroTestDB(t)

	_, err := pool.Exec(ctx, `
		CREATE TABLE refresh_source (
			id integer PRIMARY KEY,
			value text NOT NULL
		);
		INSERT INTO refresh_source (id, value) VALUES (1, 'first');
		CREATE MATERIALIZED VIEW refresh_mv AS
		SELECT id, value
		FROM refresh_source;
		CREATE UNIQUE INDEX refresh_mv_id_idx ON refresh_mv (id);
	`)
	if err != nil {
		t.Fatalf("failed to create refresh test fixture: %v", err)
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("failed to begin reader transaction: %v", err)
	}
	defer func() {
		if rollbackErr := tx.Rollback(ctx); rollbackErr != nil {
			t.Fatalf("failed to roll back reader transaction: %v", rollbackErr)
		}
	}()
	var rowCount int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM refresh_mv`).Scan(&rowCount); err != nil {
		t.Fatalf("failed to hold a read lock on the materialized view: %v", err)
	}

	manager := &MaterializedViewManager{
		pool:    pool,
		logger:  slog.New(slog.DiscardHandler),
		configs: map[string]MaterializedViewManagerConfig{},
	}
	hasUniqueIndex := true
	if _, err := manager.refreshMaterializedView(ctx, refreshMaterializedViewArgs{
		ViewName:       "refresh_mv",
		HasUniqueIndex: &hasUniqueIndex,
	}); err != nil {
		t.Fatalf("explicit-policy refresh error = %v", err)
	}

	manager.configs["refresh_mv"] = MaterializedViewManagerConfig{
		Name:            "refresh_mv",
		RefreshInterval: 10 * time.Minute,
		HasUniqueIndex:  true,
	}
	if _, err := manager.refreshMaterializedView(ctx, refreshMaterializedViewArgs{
		ViewName: "refresh_mv",
	}); err != nil {
		t.Fatalf("legacy-input refresh error = %v", err)
	}
}

func TestRefreshMaterializedViewArgsJSON(t *testing.T) {
	t.Parallel()

	boolPointer := func(value bool) *bool {
		return &value
	}
	tests := []struct {
		name string
		args refreshMaterializedViewArgs
		want string
	}{
		{
			name: "legacy input omits unique-index policy",
			args: refreshMaterializedViewArgs{ViewName: "test_view"},
			want: `{"view_name":"test_view"}`,
		},
		{
			name: "ordinary refresh policy",
			args: refreshMaterializedViewArgs{
				ViewName:       "test_view",
				HasUniqueIndex: boolPointer(false),
			},
			want: `{"view_name":"test_view","has_unique_index":false}`,
		},
		{
			name: "concurrent refresh policy",
			args: refreshMaterializedViewArgs{
				ViewName:       "test_view",
				HasUniqueIndex: boolPointer(true),
			},
			want: `{"view_name":"test_view","has_unique_index":true}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := json.Marshal(tt.args)
			if err != nil {
				t.Fatalf("json.Marshal() error = %v", err)
			}
			if string(got) != tt.want {
				t.Fatalf("json.Marshal() = %s, want %s", got, tt.want)
			}
		})
	}
}
