// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package moduleloader

import (
	"net/http"
	"testing"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store/mockstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporaltest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

// dynamicSlurmTestConfig configures slurm and the modules it depends on.
const dynamicSlurmTestConfig = `
datacenter = "test-dc"

[modules.noderegistry]

[modules.ssh]
user = "test-user"

[modules.ssh.client_options.default]
known_hosts_file = ""

[modules.command]
default_timeout = "30s"
execution_method = "ssh"

[modules.history]

[modules.slurm]
sync_enabled = false
sync_interval = "1h"
cluster_id = "test-cluster"
breakfix_batch_size = 1
scontrol_node_tag = "scontrol"
`

// loadStaticModulesFromTOMLForTest runs the static loader without a database
// pool.
func loadStaticModulesFromTOMLForTest(t *testing.T, configTOML string) (*ModuleLoadResult, error) {
	t.Helper()

	logger := slogt.New(t)
	rt := scriptrt.NewRuntime(logger)
	config, err := NewConfigFromTOML(configTOML)
	if err != nil {
		return nil, err
	}

	tc := temporaltest.SetupInProcessTestTemporal(t)
	maestro := core.New(mockstore.NewMockStore(mockstore.MockStoreData{}), rt, worker.NewMockWorker(), tc.GetClient(), workflowexec.NewTenantExecutor(workflowexec.ModeSingle))
	mux := authz.NewAuthorizedMux(http.NewServeMux(), authz.NewAllowAllAuthorizer())
	return NewModulesFromParsedTOMLConfig(t.Context(), config, mux, nil, logger, maestro)
}
