// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package moduleloader

import (
	"bytes"
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	temporallog "go.temporal.io/sdk/log"
	temporalworker "go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// These synthetic histories represent completed workflows whose recorded config
// predates the explicit authentication tenant. No activity or credential I/O is
// executed during replay. The absent tenant-context version marker deliberately
// selects the existing legacy config-fetch behavior.
func TestDynamicWorkflowReplaysRecordedScreentestConfig(t *testing.T) {
	configTOML := dynamicSlurmTestConfig + `
[modules.screentest]
sync_node_health_history_enabled = true
sync_node_health_history_token_auth_enabled = true
sync_node_health_history_base_url = "https://maestro.example.com"
sync_node_health_history_app_scope = "api://example/.default"
sync_node_health_history_entra_client_id = "example-client"
sync_node_health_history_entra_client_secret = "example-secret"
[modules.replayprobe]
`
	probeSpec := NewModuleSpecNoConfig("replayprobe", func(_ *ParsedTOMLConfig, _ ModuleInfra, _ *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		w.RegisterWorkflow("replayprobe/run", func(ctx workflow.Context) error {
			return workflow.NewTimer(ctx, time.Second).Get(ctx, nil)
		})
		return fakeModule{}, nil
	})
	for _, name := range []string{screentest.SyncNodeHealthHistoryWorkflowName, "replayprobe/run"} {
		t.Run(name, func(t *testing.T) {
			var activities []recordedModuleConfigActivity
			if name == screentest.SyncNodeHealthHistoryWorkflowName {
				activities = []recordedModuleConfigActivity{
					{name: "screentest/get_max_node_health_history_id", input: struct{}{}, result: map[string]any{"MaxID": int64(12)}},
					{name: "screentest/fetch_remote_node_health_history", input: map[string]any{"OffsetID": int64(12), "Limit": 1000}, result: map[string]any{"Records": []any{}, "NextOffsetID": int64(12)}},
				}
			}
			serialized := recordedModuleConfigHistory(t, name, configTOML, activities...)
			t.Logf("serialized synthetic history SHA256 %x", sha256.Sum256(serialized))
			// Keep the serialized bytes as a Bazel test artifact for cross-revision
			// replay verification, without checking a generated history into Git.
			if directory := os.Getenv("TEST_UNDECLARED_OUTPUTS_DIR"); directory != "" {
				path := filepath.Join(directory, strings.ReplaceAll(name, "/", "_")+".json")
				if writeErr := os.WriteFile(path, serialized, 0o600); writeErr != nil {
					t.Fatal(writeErr)
				}
			}
			history, err := client.HistoryFromJSON(bytes.NewReader(serialized), client.HistoryJSONOptions{})
			if err != nil {
				t.Fatal(err)
			}
			handler := DynamicWorkflowDefinition(NoopModuleInfra(), WithAdditionalModuleSpec(probeSpec))
			outcome := make(chan error, 1)
			replayer := temporalworker.NewWorkflowReplayer()
			replayer.RegisterDynamicWorkflow(func(ctx workflow.Context, values converter.EncodedValues) (any, error) {
				result, runErr := handler(ctx, values)
				outcome <- runErr
				return result, runErr
			}, workflow.DynamicRegisterOptions{})
			replayErr := replayer.ReplayWorkflowHistory(temporallog.NewStructuredLogger(slogt.New(t)), history)
			select {
			case runErr := <-outcome:
				if runErr != nil {
					t.Errorf("dynamic workflow error: %v", runErr)
				}
			default:
				t.Error("dynamic workflow did not complete the recorded commands")
			}
			if replayErr != nil {
				t.Fatalf("replaying recorded pre-tenant config: %v", replayErr)
			}
		})
	}
}
