// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nicoadmin

import (
	"cmp"
	"fmt"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

// ModuleConfig configures direct NICo admin gRPC connections. Field names match
// the direct gRPC settings in modules.nico so credentials can be shared.
type ModuleConfig struct {
	RequestTimeout      string           `toml:"request_timeout"`
	AdminGRPCAuthority  string           `toml:"admin_grpc_authority"`
	AdminClientCertPath string           `toml:"admin_client_cert_path"`
	AdminClientKeyPath  string           `toml:"admin_client_key_path"`
	AdminRootCAPath     string           `toml:"admin_root_ca_path"`
	DataHalls           []DataHallConfig `toml:"data_halls"`
}

// DataHallConfig identifies one direct connection, with optional TLS overrides.
type DataHallConfig struct {
	Cluster             string `toml:"cluster"`
	AdminGRPCAddr       string `toml:"admin_grpc_addr"`
	AdminGRPCAuthority  string `toml:"admin_grpc_authority"`
	AdminClientCertPath string `toml:"admin_client_cert_path"`
	AdminClientKeyPath  string `toml:"admin_client_key_path"`
	AdminRootCAPath     string `toml:"admin_root_ca_path"`
}

func (c ModuleConfig) requestTimeout() (time.Duration, error) {
	if c.RequestTimeout == "" {
		return 30 * time.Second, nil
	}
	return time.ParseDuration(c.RequestTimeout)
}

func (c ModuleConfig) connection(dh DataHallConfig) DataHallConfig {
	dh.AdminGRPCAuthority = cmp.Or(dh.AdminGRPCAuthority, c.AdminGRPCAuthority)
	dh.AdminClientCertPath = cmp.Or(dh.AdminClientCertPath, c.AdminClientCertPath)
	dh.AdminClientKeyPath = cmp.Or(dh.AdminClientKeyPath, c.AdminClientKeyPath)
	dh.AdminRootCAPath = cmp.Or(dh.AdminRootCAPath, c.AdminRootCAPath)
	return dh
}

func (c ModuleConfig) Validate() error {
	timeout, err := c.requestTimeout()
	if err != nil {
		return fmt.Errorf("request_timeout: %w", err)
	}
	if timeout <= 0 || timeout >= temporalutil.DefaultFastTimeout.StartToClose {
		return fmt.Errorf("request_timeout must be positive and less than %s", temporalutil.DefaultFastTimeout.StartToClose)
	}
	if len(c.DataHalls) == 0 {
		return fmt.Errorf("at least one data_halls entry is required")
	}
	seen := make(map[string]bool, len(c.DataHalls))
	for i, hall := range c.DataHalls {
		if hall.Cluster == "" {
			return fmt.Errorf("data_halls[%d]: cluster is required", i)
		}
		if seen[hall.Cluster] {
			return fmt.Errorf("data_halls[%d]: duplicate cluster %q", i, hall.Cluster)
		}
		seen[hall.Cluster] = true
		resolved := c.connection(hall)
		fields := []struct{ name, value string }{
			{"admin_grpc_addr", resolved.AdminGRPCAddr},
			{"admin_grpc_authority", resolved.AdminGRPCAuthority},
			{"admin_client_cert_path", resolved.AdminClientCertPath},
			{"admin_client_key_path", resolved.AdminClientKeyPath},
			{"admin_root_ca_path", resolved.AdminRootCAPath},
		}
		for _, field := range fields {
			if field.value == "" {
				return fmt.Errorf("data_halls[%d]: %s is required", i, field.name)
			}
		}
	}
	return nil
}
