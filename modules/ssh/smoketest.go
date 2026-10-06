// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package ssh

import (
	"embed"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
)

const (
	connectivitySmokeScriptName   = "smoketest.star"
	connectivitySmokeFunctionName = "smoke"
)

//go:embed smoketest.star
var smokeTestScripts embed.FS

type connectivitySmokeTest struct{}

func (*connectivitySmokeTest) ID() string          { return "ssh.connectivity" }
func (*connectivitySmokeTest) ModuleName() string  { return "ssh" }
func (*connectivitySmokeTest) DisplayName() string { return "SSH connectivity" }

func (*connectivitySmokeTest) Description() string {
	return "Verifies Remediation Orchestrator can reach the host configured in the ssh module form (smoke_test_host) via both direct ssh.bash and command.execute (command transport). Reachability only; it does not verify sudoers policy, Slurm authorization, or role permissions."
}

func (*connectivitySmokeTest) ScriptName() string   { return connectivitySmokeScriptName }
func (*connectivitySmokeTest) FunctionName() string { return connectivitySmokeFunctionName }

// BuildArgs passes the operator-supplied smoke_test_host (from the ssh module's
// onboarding form, persisted in the tenant config) to smoke(). The host is read
// from the config under test rather than from per-run inputs so the check always
// targets the node the operator configured for this config version.
func (*connectivitySmokeTest) BuildArgs(sc modules.SmokeTestContext, _ json.RawMessage) (map[string]any, error) {
	host, err := smokeTestHostFromConfig(sc.TenantConfigTOML)
	if err != nil {
		return nil, err
	}
	if host == "" {
		return nil, fmt.Errorf("%w: set the ssh module's smoke_test_host to the node the connectivity check should connect to", modules.ErrInputRequired)
	}
	return map[string]any{"hostname": host}, nil
}

// smokeTestHostFromConfig extracts [modules.ssh].smoke_test_host from a tenant
// config TOML, trimming surrounding whitespace.
func smokeTestHostFromConfig(configTOML string) (string, error) {
	var parsed struct {
		Modules struct {
			SSH ModuleConfig `toml:"ssh"`
		} `toml:"modules"`
	}
	if _, err := toml.Decode(configTOML, &parsed); err != nil {
		return "", fmt.Errorf("decode tenant config TOML for ssh smoke_test_host: %w", err)
	}
	return strings.TrimSpace(parsed.Modules.SSH.SmokeTestHost), nil
}

// connectivitySmokeReturn mirrors the dict returned by smoketest.star's smoke().
type connectivitySmokeReturn struct {
	Passed bool `json:"passed"`
}

// InterpretResult maps the script's boolean result to a SmokeTestResult.
// A non-nil workflowErr is treated as a failed run so the wizard shows it
// in the diagnostics card rather than returning a 500.
func (*connectivitySmokeTest) InterpretResult(workflowResult any, workflowErr error) modules.SmokeTestResult {
	if workflowErr != nil {
		return modules.SmokeTestResult{
			Status:  modules.SmokeTestFailed,
			Message: "ssh.connectivity script returned an error",
			Details: map[string]string{"error": workflowErr.Error()},
		}
	}

	raw, ok := workflowResult.(json.RawMessage)
	if !ok {
		return modules.SmokeTestResult{
			Status:  modules.SmokeTestFailed,
			Message: fmt.Sprintf("unexpected workflow result type %T; expected json.RawMessage", workflowResult),
		}
	}
	var res connectivitySmokeReturn
	if err := json.Unmarshal(raw, &res); err != nil {
		return modules.SmokeTestResult{
			Status:  modules.SmokeTestFailed,
			Message: "failed to decode connectivity smoke result",
			Details: map[string]string{"error": err.Error()},
		}
	}

	if res.Passed {
		return modules.SmokeTestResult{
			Status:  modules.SmokeTestPassed,
			Message: "SSH and command-transport reachability verified",
		}
	}
	return modules.SmokeTestResult{
		Status:  modules.SmokeTestFailed,
		Message: "SSH or command-transport reachability check failed; see workflow logs for details",
	}
}

func init() {
	modules.RegisterSmokeTest(&connectivitySmokeTest{})
	modules.RegisterSmokeTestScripts("ssh", smokeTestScripts)
}
