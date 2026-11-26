// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/enroot"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

const screenTestContainerTOML = `[screen_test_container]
registry_username_secret = "CUSTOM_USERNAME"
registry_password_secret = "CUSTOM_PASSWORD"
override_endpoint_secret = "CUSTOM_ENDPOINT"
override_region_secret = "CUSTOM_REGION"
override_bucket_secret = "CUSTOM_BUCKET"
override_access_identity_secret = "CUSTOM_IDENTITY"
override_secret_credential_secret = "CUSTOM_CREDENTIAL"
`

func TestScreenTestContainerConfigurationValidation(t *testing.T) {
	for _, test := range []struct {
		name      string
		input     string
		wantError bool
	}{
		{name: "omitted"},
		{name: "complete", input: screenTestContainerTOML},
		{name: "registry only", input: "[screen_test_container]\nregistry_username_secret = \"CUSTOM_USERNAME\"\nregistry_password_secret = \"CUSTOM_PASSWORD\""},
		{name: "empty", input: "[screen_test_container]", wantError: true},
		{name: "partial", input: "[screen_test_container]\nregistry_username_secret = \"CUSTOM_USERNAME\"", wantError: true},
		{name: "malformed", input: strings.ReplaceAll(screenTestContainerTOML, "CUSTOM_ENDPOINT", "invalid/private-value"), wantError: true},
		{name: "placeholder", input: strings.ReplaceAll(screenTestContainerTOML, "CUSTOM_ENDPOINT", "{secret:NAME}"), wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var config ModuleConfig
			if _, err := toml.Decode(test.input, &config); err != nil {
				t.Fatal(err)
			}
			err := config.Validate()
			if (err != nil) != test.wantError {
				t.Fatalf("Validate() error = %v, want error %v", err, test.wantError)
			}
			if err != nil && (strings.Contains(err.Error(), "invalid/private-value") || strings.Contains(err.Error(), "{secret:")) {
				t.Fatal("configuration error exposed rejected input")
			}
		})
	}
	for mask := 0; mask < 32; mask++ {
		config := customScreenTestContainerConfig()
		for field := 0; field < 5; field++ {
			if mask&(1<<field) == 0 {
				reflect.ValueOf(config).Elem().Field(field + 2).SetString("")
			}
		}
		if err := config.Validate(); (err != nil) != (mask != 0 && mask != 31) {
			t.Errorf("override subset %05b: error = %v", mask, err)
		}
	}
}

func TestScreenTestContainerEveryNameRejectsMalformedValues(t *testing.T) {
	for field := 0; field < 7; field++ {
		for _, invalid := range []string{"", "has-dash", "raw/private/value", "with space", "line\nbreak", "carriage\rreturn", "{secret:NAME}", "é"} {
			config := customScreenTestContainerConfig()
			reflect.ValueOf(config).Elem().Field(field).SetString(invalid)
			if err := config.Validate(); err == nil || (invalid != "" && strings.Contains(err.Error(), invalid)) {
				t.Fatalf("field %d validation failed to reject and sanitize malformed input", field)
			}
		}
	}
	config := customScreenTestContainerConfig()
	config.RegistryUsernameSecret = "0_aZ9"
	if err := config.Validate(); err != nil {
		t.Fatalf("valid secret alphabet rejected: %v", err)
	}
}

func TestScreenTestContainerSnapshotNeverRecordsRejectedOrRawModuleConfiguration(t *testing.T) {
	for _, mode := range []string{"complete", "malformed", "missing"} {
		invalid := mode != "complete"
		t.Run(mode, func(t *testing.T) {
			config := &ModuleConfig{ScreenTestContainer: customScreenTestContainerConfig(), Secrets: map[string]string{"RAW_SECRET": "raw-module-value-sentinel"}}
			module, err := NewModule(config, &mockCommandModule{}, &noderegistry.MockNodeRegistry{}, &fakeFlags{enabled: true}, nil, nil, nil, nil, "", worker.NewMockWorker())
			if err != nil {
				t.Fatal(err)
			}
			if mode == "missing" {
				module.screenTestContainerConfig = nil
			}
			if mode == "malformed" {
				module.screenTestContainerConfig.OverrideEndpointSecret = "invalid/private-value-sentinel"
			}
			dc := &screenTestSnapshotConverter{DataConverter: converter.GetDefaultDataConverter()}
			_, err = runWorkflow(t, func(ctx workflow.Context) (ScreenTestContainerConfig, error) {
				return module.getScreenTestContainerConfig(ctx)
			}, withSnapshotConverter(dc))
			if (err != nil) != invalid {
				t.Fatalf("snapshot error = %v", err)
			}
			if len(dc.snapshots) != 1 {
				t.Fatalf("snapshots = %d, want one", len(dc.snapshots))
			}
			encoded := dc.snapshots[0]
			if strings.Contains(encoded, "raw-module-value-sentinel") || strings.Contains(encoded, "invalid/private-value-sentinel") || strings.Contains(encoded, "Secrets") {
				t.Fatal("snapshot recorded private or invalid configuration")
			}
			if invalid && encoded != `{"Config":null}` {
				t.Fatalf("invalid snapshot = %s, want sanitized failure", encoded)
			}
			if !invalid && !strings.Contains(encoded, "CUSTOM_USERNAME") {
				t.Fatal("snapshot lost validated reference names")
			}
		})
	}
}

func TestScreenTestContainerSnapshotCachesFailureUntilNextValidation(t *testing.T) {
	runner := &fakeEnrootRunner{result: passRun}
	module := newTestModule(withEnroot(runner), withRealValidationChain())
	module.screenTestContainerConfig.OverrideEndpointSecret = "invalid/private-value"
	module.snstTestAfterHostValidationImpl = func(ctx workflow.Context, m *Module, args *SnstTestArgs) (*SnstTestResult, error) {
		result, err := snstTestAfterHostValidationImpl(ctx, m, args)
		module.screenTestContainerConfig = customScreenTestContainerConfig()
		return result, err
	}
	config := testClusterConfig(withClusterFlags(FeatureFlagSnstEnabled, FeatureFlagSnstNcclLoopback, FeatureFlagSnstNccl, FeatureFlagSnstNemotron))
	dc := &screenTestSnapshotConverter{DataConverter: converter.GetDefaultDataConverter()}
	_, err := runWorkflow(t, func(ctx workflow.Context) (*SingleNodeValidationResult, error) {
		args := &SingleNodeValidationArgs{config: config, nodeID: "node-1", performSnst: true}
		failed, err := singleNodeValidationImpl(ctx, module, args)
		if err != nil {
			return nil, err
		}
		if failed.Healthy || len(failed.TestOutputs) != 3 || len(runner.requests) != 0 || len(dc.snapshots) != 1 {
			t.Errorf("invalid config was not cached: result = %#v, requests = %d, snapshots = %d", failed, len(runner.requests), len(dc.snapshots))
		}
		for _, output := range failed.TestOutputs {
			if !strings.Contains(string(output.Result), "screen_test_container") || strings.Contains(string(output.Result), "invalid/private-value") {
				t.Error("validation lost its sanitized configuration failure")
			}
		}
		next, err := singleNodeValidationImpl(ctx, module, args)
		if err == nil && !next.Healthy {
			t.Error("next validation retained the previous configuration failure")
		}
		return next, err
	}, withSnapshotConverter(dc))
	if err != nil {
		t.Fatal(err)
	}
	if len(dc.snapshots) != 2 || len(runner.requests) != 3 || dc.snapshots[0] != `{"Config":null}` {
		t.Fatalf("snapshots = %#v, requests = %d; want sanitized failure followed by fresh config and three requests", dc.snapshots, len(runner.requests))
	}
}

func TestScreenTestContainerSnapshotScopePerValidation(t *testing.T) {
	t.Parallel()

	for _, scope := range []struct {
		name              string
		leaves, scopeSize int
		run               func(workflow.Context, *Module, *ClusterConfig) (int, error)
	}{
		{"composed validation", 12, 12, func(ctx workflow.Context, m *Module, c *ClusterConfig) (int, error) {
			r, err := singleNodeValidationImpl(ctx, m, &SingleNodeValidationArgs{config: c, nodeID: "node-1", performSnst: true})
			if err != nil {
				return 0, err
			}
			if !r.Healthy {
				return 0, fmt.Errorf("composed validation is unhealthy: %#v", r)
			}
			return len(r.TestOutputs), nil
		}},
		{"standalone nvssvt suite", 9, 9, func(ctx workflow.Context, m *Module, c *ClusterConfig) (int, error) {
			r, err := nvssvtValidationAfterHostValidationImpl(ctx, m, &NvssvtValidationArgs{config: c, nodeID: "node-1"})
			if err != nil {
				return 0, err
			}
			if !r.Healthy {
				return 0, fmt.Errorf("standalone suite is unhealthy: %#v", r)
			}
			return len(r.TestNames), nil
		}},
		{"standalone leaves", 2, 1, func(ctx workflow.Context, m *Module, c *ClusterConfig) (int, error) {
			if _, err := snstLeaf.run(ctx, m, c, snstLeaf.enrootWorkload); err != nil {
				return 0, err
			}
			if _, err := nvssvtLeaf.run(ctx, m, c, nvssvtLeaf.enrootWorkload); err != nil {
				return 0, err
			}
			return 2, nil
		}},
	} {
		for _, registryOnly := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/registry-only=%v", scope.name, registryOnly), func(t *testing.T) {
				runner := &fakeEnrootRunner{result: passRun}
				legacyCalls := 0
				module := newTestModule(withEnroot(runner), withRealValidationChain(), withLegacyCounter(&legacyCalls))
				if registryOnly {
					module.screenTestContainerConfig = registryOnlyScreenTestContainerConfig()
				}
				runner.onRun = func(enroot.RunRequest) {
					if len(runner.requests) == 1 {
						module.screenTestContainerConfig.RegistryUsernameSecret = "NEXT_USERNAME"
					}
				}
				config := testClusterConfig(
					withClusterFlags(FeatureFlagSnstEnabled, FeatureFlagSnstNcclLoopback, FeatureFlagSnstNccl, FeatureFlagSnstNemotron, FeatureFlagNvssvt),
					withProfile("profile-a"),
				)
				dc := &screenTestSnapshotConverter{DataConverter: converter.GetDefaultDataConverter()}
				_, err := runWorkflow(t, func(ctx workflow.Context) (bool, error) {
					for invocation := 0; invocation < 2; invocation++ {
						n, err := scope.run(ctx, module, config)
						if err != nil {
							return false, err
						}
						if n != scope.leaves {
							return false, fmt.Errorf("scope returned %d leaves, want %d", n, scope.leaves)
						}
					}
					return true, nil
				}, withSnapshotConverter(dc))
				if err != nil {
					t.Fatal(err)
				}
				wantSnapshots, wantRequests := 2*scope.leaves/scope.scopeSize, 2*scope.leaves
				if len(dc.snapshots) != wantSnapshots || len(runner.requests) != wantRequests || legacyCalls != 0 {
					t.Fatalf("snapshots/requests/legacy = %d/%d/%d, want %d/%d/0", len(dc.snapshots), len(runner.requests), legacyCalls, wantSnapshots, wantRequests)
				}
				for i, request := range runner.requests {
					wantUsername := "{secret:CUSTOM_USERNAME}"
					if i >= scope.scopeSize {
						wantUsername = "{secret:NEXT_USERNAME}"
					}
					if request.RegistryCredentials.Username.Placeholder != wantUsername {
						t.Errorf("leaf %d username = %q, want %q", i, request.RegistryCredentials.Username.Placeholder, wantUsername)
					}
					if registryOnly {
						if request.Environment["SCREEN_TEST_OVERRIDE_MODE"] != "disabled" || len(request.SecretEnvironment) != 0 {
							t.Errorf("registry-only leaf %d did not explicitly disable overrides", i)
						}
					} else if request.Environment["SCREEN_TEST_OVERRIDE_MODE"] != "" || !reflect.DeepEqual(request.SecretEnvironment, wantOverrideSecrets()) {
						t.Errorf("full-override leaf %d lost override configuration", i)
					}
				}
			})
		}
	}
}
