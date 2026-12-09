// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ssh

import (
	"context"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	temporallog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/testsuite"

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
	for _, success := range []bool{true, false} {
		name, password := "success", "test-password"
		if !success {
			name, password = "authentication-failure", "incorrect-password"
		}
		t.Run(name, func(t *testing.T) {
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
			emptyKnownHosts := ""
			sa := &sshActivities{metrics: metrics, config: ModuleConfig{
				User: "test-user", ConnectTimeout: 5 * time.Second,
				ClientOptions: map[string]*ClientOptions{clientOptionsNameDefault: {Password: password, KnownHostsFile: &emptyKnownHosts}},
			}}
			var suite testsuite.WorkflowTestSuite
			suite.SetLogger(temporallog.NewStructuredLogger(slogt.New(t)))
			env := suite.NewTestActivityEnvironment()
			dial := func(ctx context.Context) error {
				ctx = tenantcontext.WithTenantIDInContext(ctx, "dial-tenant")
				_, closeClient, err := sa.makeClientToHost(ctx, host, clientOptionsNameDefault, false, "")
				if err == nil {
					closeClient()
				}
				return err
			}
			env.RegisterActivity(dial)
			_, dialErr := env.ExecuteActivity(dial)
			if (dialErr == nil) != success {
				t.Fatalf("dial error = %v, success=%t", dialErr, success)
			}
			var data metricdata.ResourceMetrics
			if err := reader.Collect(t.Context(), &data); err != nil {
				t.Fatal(err)
			}
			var count uint64
			for _, scope := range data.ScopeMetrics {
				for _, metric := range scope.Metrics {
					if metric.Name != "maestro_ssh_native_dial_duration_seconds" {
						continue
					}
					histogram, ok := metric.Data.(metricdata.Histogram[float64])
					if !ok {
						t.Fatalf("unexpected histogram type %T", metric.Data)
					}
					for _, point := range histogram.DataPoints {
						gotSuccess, ok := point.Attributes.Value("success")
						if !ok || gotSuccess.AsBool() != success {
							t.Fatalf("success attribute = %v", point.Attributes)
						}
						tenant, ok := point.Attributes.Value("tenant")
						if !ok || tenant.AsString() != "dial-tenant" {
							t.Fatalf("tenant attribute = %v", point.Attributes)
						}
						if point.Sum <= 0 {
							t.Errorf("dial duration = %v, want positive", point.Sum)
						}
						count += point.Count
					}
				}
			}
			if count != 1 {
				t.Fatalf("dial observations = %d, want 1", count)
			}
		})
	}
}
