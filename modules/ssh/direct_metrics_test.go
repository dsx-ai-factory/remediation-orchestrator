// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ssh

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	temporallog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/testsuite"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/dsx-ai-factory/remediation-orchestrator/mcs"
	"github.com/dsx-ai-factory/remediation-orchestrator/mcs/simcore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

func TestDirectSSHDialRecordsLatency(t *testing.T) {
	bridge := simcore.NewSSHBridge(simcore.SSHBridgeConfig{
		Handler: simcore.NewClusterCommandHandler(mcs.NewClusterState("node")),
		User:    "test-user", Password: "test-password", Logger: slogt.New(t),
	})
	host, startErr := bridge.Start()
	if startErr != nil {
		t.Fatal(startErr)
	}
	t.Cleanup(bridge.Stop)
	emptyHosts := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(emptyHosts, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name       string
		category   string
		tcpSuccess bool
	}{
		{"success", "", true},
		{"authentication-failure", errorCategoryAuthFailure, true},
		{"host-key-rejected", errorCategoryHostKeyRejected, true},
		{"handshake-eof", errorCategoryHandshakeFailure, true},
		{"canceled", errorCategoryCanceled, false},
		{"deadline", errorCategoryTimeout, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			reader := sdkmetric.NewManualReader()
			provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
			t.Cleanup(func() {
				if err := provider.Shutdown(context.Background()); err != nil {
					t.Error(err)
				}
			})
			metrics := &metrics{meter: provider.Meter("direct-ssh-test")}
			if err := metrics.defineMetrics(); err != nil {
				t.Fatal(err)
			}
			password, knownHosts, target := "test-password", "", host
			if tt.name == "authentication-failure" {
				password = "incorrect-password"
			}
			if tt.name == "host-key-rejected" {
				knownHosts = emptyHosts
			}
			if tt.name == "handshake-eof" {
				listener, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { listener.Close() })
				target = listener.Addr().String()
				go func() {
					conn, err := listener.Accept()
					if err == nil {
						conn.Close()
					}
				}()
			}
			sa := &sshActivities{metrics: metrics, config: ModuleConfig{
				User: "test-user", ConnectTimeout: 5 * time.Second,
				ClientOptions: map[string]*ClientOptions{clientOptionsNameDefault: {Password: password, KnownHostsFile: &knownHosts}},
			}}
			var suite testsuite.WorkflowTestSuite
			suite.SetLogger(temporallog.NewStructuredLogger(slogt.New(t)))
			env := suite.NewTestActivityEnvironment()
			dial := func(ctx context.Context) error {
				ctx = tenantcontext.WithTenantIDInContext(ctx, "dial-tenant")
				if tt.name == "canceled" {
					var cancel context.CancelFunc
					ctx, cancel = context.WithCancel(ctx)
					cancel()
				}
				if tt.name == "deadline" {
					var cancel context.CancelFunc
					ctx, cancel = context.WithDeadline(ctx, time.Unix(1, 0))
					defer cancel()
				}
				_, closeClient, err := sa.makeClientToHost(ctx, target, clientOptionsNameDefault, false, "")
				if err == nil {
					closeClient()
				}
				return err
			}
			env.RegisterActivity(dial)
			_, dialErr := env.ExecuteActivity(dial)
			if (dialErr == nil) != (tt.category == "") {
				t.Fatalf("dial error = %v, category=%s", dialErr, tt.category)
			}
			var data metricdata.ResourceMetrics
			if err := reader.Collect(t.Context(), &data); err != nil {
				t.Fatal(err)
			}
			counts := map[string]uint64{}
			for _, scope := range data.ScopeMetrics {
				for _, metric := range scope.Metrics {
					if metric.Name != "maestro_ssh_native_dial_duration_seconds" && metric.Name != "maestro_ssh_direct_establishment_duration_seconds" {
						continue
					}
					histogram, ok := metric.Data.(metricdata.Histogram[float64])
					if !ok {
						t.Fatalf("unexpected histogram type %T", metric.Data)
					}
					success, category := tt.category == "", tt.category
					if metric.Name == "maestro_ssh_native_dial_duration_seconds" {
						success = tt.tcpSuccess
						if success {
							category = ""
						}
					}
					for _, point := range histogram.DataPoints {
						gotSuccess, ok := point.Attributes.Value("success")
						if !ok || gotSuccess.AsBool() != success {
							t.Fatalf("%s success attribute = %v", metric.Name, point.Attributes)
						}
						gotCategory, hasCategory := point.Attributes.Value("error_category")
						if gotCategory.AsString() != category || hasCategory != (category != "") {
							t.Fatalf("%s error_category = %v, want %q", metric.Name, point.Attributes, category)
						}
						tenant, ok := point.Attributes.Value("tenant")
						if !ok || tenant.AsString() != "dial-tenant" {
							t.Fatalf("tenant attribute = %v", point.Attributes)
						}
						if point.Sum <= 0 {
							t.Errorf("dial duration = %v, want positive", point.Sum)
						}
						counts[metric.Name] += point.Count
					}
				}
			}
			if len(counts) != 2 {
				t.Fatalf("missing TCP/SSH boundary observations: %v", counts)
			}
			for name, count := range counts {
				if count != 1 {
					t.Fatalf("%s observations = %d, want 1", name, count)
				}
			}
		})
	}
}

func TestConnectionErrorCategories(t *testing.T) {
	for _, tt := range []struct {
		name     string
		err      error
		category string
	}{
		{"nil", nil, ""},
		{"authentication", errors.New("ssh: handshake failed: ssh: unable to authenticate, attempted methods [none password]"), errorCategoryAuthFailure},
		{"hostname-is-not-a-timeout", fmt.Errorf("failed to establish SSH connection to target host timeout-canary: %w", errors.New("ssh: unable to authenticate")), errorCategoryAuthFailure},
		{"host-key", fmt.Errorf("ssh: handshake failed: %w", &knownhosts.KeyError{}), errorCategoryHostKeyRejected},
		{"eof", fmt.Errorf("ssh: handshake failed: %w", io.EOF), errorCategoryHandshakeFailure},
		{"canceled-before-timeout", fmt.Errorf("timeout while dialing target: %w", context.Canceled), errorCategoryCanceled},
		{"deadline", fmt.Errorf("dial failed: %w", context.DeadlineExceeded), errorCategoryTimeout},
		{"node-unreachable", errors.New("no node reverse tunnel for target"), errorCategoryNodeUnreachable},
		{"unknown", errors.New("connection refused"), errorCategoryUnknown},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := classifyConnectionError(tt.err); got != tt.category {
				t.Fatalf("error_category = %q, want %q", got, tt.category)
			}
		})
	}
}
