// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package moduleloader

import (
	"testing"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

func TestProcessWorkerRegistersMQTTForwarderWithoutMQTTConfig(t *testing.T) {
	config, err := NewConfigFromTOML("")
	if err != nil {
		t.Fatal(err)
	}
	worker := workertest.NewRecordingWorker()
	maestro := core.NewMinimal(t.Context(), nil, nil, worker, workflowexec.NewTenantExecutor(workflowexec.ModeSingle))
	if _, err := NewModulesFromParsedTOMLConfig(t.Context(), config, nil, nil, slogt.New(t), maestro); err != nil {
		t.Fatal(err)
	}
	if _, ok := worker.Workflows["mqtt/forward"]; !ok {
		t.Fatal("process worker did not register MQTT forwarder without an MQTT module")
	}
}
