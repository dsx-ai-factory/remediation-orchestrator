// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nicoadmin

import (
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
)

func validConfig() ModuleConfig {
	return ModuleConfig{
		AdminGRPCAuthority: "nico.example.test", AdminClientCertPath: "/unused/cert",
		AdminClientKeyPath: "/unused/key", AdminRootCAPath: "/unused/ca",
		DataHalls: []DataHallConfig{{Cluster: "hall-one", AdminGRPCAddr: "unused:443"}},
	}
}

func TestConfigValidation(t *testing.T) {
	for _, test := range []struct {
		name, want string
		mutate     func(*ModuleConfig)
	}{
		{"no halls", "at least one", func(c *ModuleConfig) { c.DataHalls = nil }},
		{"no name", "cluster is required", func(c *ModuleConfig) { c.DataHalls[0].Cluster = "" }},
		{"duplicate", "duplicate cluster", func(c *ModuleConfig) { c.DataHalls = append(c.DataHalls, c.DataHalls[0]) }},
		{"no address", "admin_grpc_addr", func(c *ModuleConfig) { c.DataHalls[0].AdminGRPCAddr = "" }},
		{"no authority", "admin_grpc_authority", func(c *ModuleConfig) { c.AdminGRPCAuthority = "" }},
		{"no cert", "admin_client_cert_path", func(c *ModuleConfig) { c.AdminClientCertPath = "" }},
		{"no key", "admin_client_key_path", func(c *ModuleConfig) { c.AdminClientKeyPath = "" }},
		{"no CA", "admin_root_ca_path", func(c *ModuleConfig) { c.AdminRootCAPath = "" }},
		{"bad timeout", "request_timeout", func(c *ModuleConfig) { c.RequestTimeout = "bad" }},
		{"zero timeout", "request_timeout", func(c *ModuleConfig) { c.RequestTimeout = "0s" }},
		{"negative timeout", "request_timeout", func(c *ModuleConfig) { c.RequestTimeout = "-1s" }},
		{"long timeout", "request_timeout", func(c *ModuleConfig) { c.RequestTimeout = "1m" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := validConfig()
			test.mutate(&cfg)
			if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Validate() = %v, want %q", err, test.want)
			}
			if _, err := NewModule(&cfg, workertest.NewRecordingWorker()); err == nil {
				t.Fatal("constructor accepted invalid config")
			}
		})
	}
}

func TestSharedTLSDefaultsAndHallOverrides(t *testing.T) {
	cfg := validConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	resolved := cfg.connection(cfg.DataHalls[0])
	if resolved.AdminClientCertPath != cfg.AdminClientCertPath || resolved.AdminClientKeyPath != cfg.AdminClientKeyPath ||
		resolved.AdminRootCAPath != cfg.AdminRootCAPath || resolved.AdminGRPCAuthority != cfg.AdminGRPCAuthority {
		t.Fatalf("defaults not applied: %+v", resolved)
	}
	hall := DataHallConfig{
		Cluster: "other", AdminGRPCAddr: "other:443", AdminGRPCAuthority: "other.example.test",
		AdminClientCertPath: "/other/cert", AdminClientKeyPath: "/other/key", AdminRootCAPath: "/other/ca",
	}
	if got := cfg.connection(hall); got != hall {
		t.Fatalf("overrides changed: %+v", got)
	}
	cfg.DataHalls = []DataHallConfig{hall}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestConstructionIsLazyAndRequiresWorker(t *testing.T) {
	cfg := validConfig()
	if _, err := NewModule(nil, workertest.NewRecordingWorker()); err == nil {
		t.Fatal("accepted nil config")
	}
	if _, err := NewModule(&cfg, nil); err == nil {
		t.Fatal("accepted nil worker")
	}
	module, err := NewModule(&cfg, workertest.NewRecordingWorker())
	if err != nil {
		t.Fatal(err)
	}
	for _, client := range module.clients {
		if client.conn != nil {
			t.Fatal("constructor opened a connection")
		}
	}
	if err := module.Close(); err != nil {
		t.Fatal(err)
	}
}
