// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"google.golang.org/grpc"
)

const tunnelServiceName = "maestro.agent.v1.Tunnel"

func TestHealthChecks(t *testing.T) {
	status := &serviceStatus{}
	mux := http.NewServeMux()
	mux.Handle("GET /status/", status)
	for _, state := range []struct {
		name   string
		ready  bool
		status int
	}{
		{"startup", false, http.StatusServiceUnavailable},
		{"ready", true, http.StatusOK},
		{"shutdown", false, http.StatusServiceUnavailable},
	} {
		t.Run(state.name, func(t *testing.T) {
			status.setReady(state.ready)
			for path, want := range map[string]int{"/status/livez": http.StatusOK, "/status/readyz": state.status} {
				response := httptest.NewRecorder()
				mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
				if response.Code != want {
					t.Errorf("GET %s status = %d, want %d", path, response.Code, want)
				}
			}
		})
	}
}

func TestRegisterTunnelDisabledByDefault(t *testing.T) {
	server := grpc.NewServer()
	tunnel, err := registerTunnel(server, tunnelConfig{allowedPorts: "22", maxConcurrent: 64}, slogt.New(t))
	if err != nil {
		t.Fatalf("registerTunnel() error = %v", err)
	}
	if tunnel != nil {
		t.Fatal("registerTunnel() returned a tunnel with no CIDRs")
	}
	if _, ok := server.GetServiceInfo()[tunnelServiceName]; ok {
		t.Fatal("tunnel service registered with no CIDRs")
	}
}

func TestRegisterTunnelEnabled(t *testing.T) {
	server := grpc.NewServer()
	tunnel, err := registerTunnel(server, tunnelConfig{allowedCIDRs: "10.0.0.0/8", allowedPorts: "22", maxConcurrent: 64}, slogt.New(t))
	if err != nil {
		t.Fatalf("registerTunnel() error = %v", err)
	}
	if tunnel == nil {
		t.Fatal("registerTunnel() returned no tunnel with an allowlist")
	}
	if _, ok := server.GetServiceInfo()[tunnelServiceName]; !ok {
		t.Fatal("tunnel service not registered")
	}
}

func TestRegisterTunnelRejectsInvalidPolicy(t *testing.T) {
	cfg := tunnelConfig{allowedCIDRs: "not-a-cidr", allowedPorts: "22", maxConcurrent: 64}
	if _, err := registerTunnel(grpc.NewServer(), cfg, slogt.New(t)); err == nil {
		t.Fatal("registerTunnel() succeeded with an invalid CIDR, want error")
	}
}

func TestRegisterTunnelRejectsInvalidMaxConcurrent(t *testing.T) {
	cfg := tunnelConfig{allowedCIDRs: "10.0.0.0/8", allowedPorts: "22", maxConcurrent: 0}
	if _, err := registerTunnel(grpc.NewServer(), cfg, slogt.New(t)); err == nil {
		t.Fatal("registerTunnel() succeeded with maxConcurrent = 0, want error")
	}
}

func TestCallHomeDisabledByDefault(t *testing.T) {
	client, connection, err := newCallHomeClient(callHomeConfig{}, nil, nil, nil, slogt.New(t))
	if err != nil {
		t.Fatalf("newCallHomeClient() error = %v", err)
	}
	if client != nil || connection != nil {
		t.Fatal("newCallHomeClient() enabled call-home without a Maestro address")
	}
}

func TestCallHomeConfigValidation(t *testing.T) {
	tests := []struct {
		name     string
		disabled bool
		mutate   func(*callHomeConfig)
		wantErr  bool
	}{
		{name: "disabled", disabled: true},
		{name: "valid"},
		{name: "missing site ID", mutate: func(c *callHomeConfig) { c.siteID = "" }, wantErr: true},
		{name: "missing Agent instance ID", mutate: func(c *callHomeConfig) { c.agentInstanceID = "" }, wantErr: true},
		{name: "missing client certificate", mutate: func(c *callHomeConfig) { c.clientCertPath = "" }, wantErr: true},
		{name: "missing client private key", mutate: func(c *callHomeConfig) { c.clientKeyPath = "" }, wantErr: true},
		{name: "missing root CA", mutate: func(c *callHomeConfig) { c.rootCAPath = "" }, wantErr: true},
		{name: "non-positive initial backoff", mutate: func(c *callHomeConfig) { c.initialBackoff = 0 }, wantErr: true},
		{name: "maximum backoff below initial", mutate: func(c *callHomeConfig) { c.maxBackoff = time.Second / 2 }, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg := validCallHomeConfig()
			if test.disabled {
				cfg = callHomeConfig{}
			}
			if test.mutate != nil {
				test.mutate(&cfg)
			}
			err := cfg.Validate()
			if (err != nil) != test.wantErr {
				t.Fatalf("Validate() error = %v, wantErr %t", err, test.wantErr)
			}
		})
	}
}

func TestNewCallHomeClientValidatesConfigBeforeLoadingTLS(t *testing.T) {
	cfg := validCallHomeConfig()
	cfg.siteID = ""
	if _, _, err := newCallHomeClient(cfg, nil, nil, nil, slogt.New(t)); err == nil {
		t.Fatal("newCallHomeClient() succeeded with an invalid call-home configuration")
	}
}

func TestCallHomeConfigOmitsDisabledSSHTunnel(t *testing.T) {
	config := buildCallHomeClientConfig(callHomeConfig{}, nil, nil, nil, nil, slogt.New(t))
	if config.Tunnel != nil {
		t.Fatal("call-home client configured an SSH tunnel while SSH is disabled")
	}
}

func validCallHomeConfig() callHomeConfig {
	return callHomeConfig{
		address:         "maestro.example.test:443",
		siteID:          "site-one",
		agentInstanceID: "agent-one",
		clientCertPath:  "client.crt",
		clientKeyPath:   "client.key",
		rootCAPath:      "root-ca.crt",
		initialBackoff:  time.Second,
		maxBackoff:      30 * time.Second,
	}
}
