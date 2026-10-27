// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package datainsight

import "fmt"

// ModuleConfig contains configuration for the datainsight module.
type ModuleConfig struct {
	// Enabled remains for legacy configuration compatibility; snapshot registration
	// depends on the integration settings, so false does not disable snapshots.
	Enabled bool `toml:"enabled"`

	// Databricks snapshot configuration. The schedule itself is a code constant
	// (lakehouseSyncCron in module.go), not a TOML field.
	ZerobusEndpoint        string `toml:"zerobus_endpoint"`
	DatabricksWorkspace    string `toml:"databricks_workspace_url"`
	DatabricksWorkspaceID  string `toml:"databricks_workspace_id"`
	DatabricksCatalog      string `toml:"databricks_catalog"`
	DatabricksSchema       string `toml:"databricks_schema"`
	DatabricksClientID     string `toml:"databricks_client_id"`
	DatabricksClientSecret string `toml:"databricks_client_secret"`
	DatabricksHTTPPath     string `toml:"databricks_http_path"`
	DatabricksPAT          string `toml:"databricks_pat"`

	// SnapshotTargets keeps exports opt-in so enabling the integration
	// does not automatically copy every PostgreSQL table.
	SnapshotTargets []SnapshotTarget `toml:"snapshot_tables"`
}

// SnapshotTarget is one row of the [[modules.datainsight.snapshot_tables]]
// array. Only Table is required; zero MaxRows defaults to 10000. Negative
// MaxRows remains unlimited for legacy configurations. OrderBy is optional
// (empty string = no ORDER BY in the snapshot query).
type SnapshotTarget struct {
	Table   string `toml:"table"`
	MaxRows int    `toml:"max_rows"`
	OrderBy string `toml:"order_by"`
}

// InitDefaults initializes default values for the config.
func (mc *ModuleConfig) InitDefaults() {
	if !mc.Enabled {
		mc.Enabled = true
	}
}

// Validate checks snapshot targets and requires Databricks configuration when
// zerobus_endpoint is set.
func (mc ModuleConfig) Validate() error {
	if mc.ZerobusEndpoint != "" {
		if mc.DatabricksWorkspace == "" {
			return fmt.Errorf("databricks_workspace_url is required when zerobus_endpoint is set")
		}
		if mc.DatabricksWorkspaceID == "" {
			return fmt.Errorf("databricks_workspace_id is required when zerobus_endpoint is set")
		}
		if mc.DatabricksCatalog == "" {
			return fmt.Errorf("databricks_catalog is required when zerobus_endpoint is set")
		}
		if mc.DatabricksSchema == "" {
			return fmt.Errorf("databricks_schema is required when zerobus_endpoint is set")
		}
		if mc.DatabricksClientID == "" || mc.DatabricksClientSecret == "" {
			return fmt.Errorf("databricks_client_id and databricks_client_secret are required when zerobus_endpoint is set")
		}
	}
	for i, t := range mc.SnapshotTargets {
		if !validTableName.MatchString(t.Table) {
			return fmt.Errorf("snapshot_tables[%d]: invalid table name %q", i, t.Table)
		}
		if t.OrderBy != "" && !validOrderBy.MatchString(t.OrderBy) {
			return fmt.Errorf("snapshot_tables[%d] (table=%q): invalid order_by %q", i, t.Table, t.OrderBy)
		}
	}
	return nil
}
