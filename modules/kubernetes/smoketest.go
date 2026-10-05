// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package kubernetes

import (
	"embed"
	"encoding/json"
	"fmt"
	"strconv"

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

func (*connectivitySmokeTest) ID() string          { return "kubernetes.connectivity" }
func (*connectivitySmokeTest) ModuleName() string  { return ModuleName }
func (*connectivitySmokeTest) DisplayName() string { return "Kubernetes connectivity" }

func (*connectivitySmokeTest) Description() string {
	return "Verifies the configured kubeconfig can discover the Kubernetes server and perform bounded node and pod list requests through the configured connection."
}

func (*connectivitySmokeTest) ScriptName() string   { return connectivitySmokeScriptName }
func (*connectivitySmokeTest) FunctionName() string { return connectivitySmokeFunctionName }

func (*connectivitySmokeTest) BuildArgs(sc modules.SmokeTestContext, _ json.RawMessage) (map[string]any, error) {
	var parsed struct {
		Modules struct {
			Kubernetes ModuleConfig `toml:"kubernetes"`
		} `toml:"modules"`
	}
	if _, err := toml.Decode(sc.TenantConfigTOML, &parsed); err != nil {
		return nil, fmt.Errorf("decode tenant config TOML for Kubernetes connectivity check: %w", err)
	}
	if err := parsed.Modules.Kubernetes.Validate(); err != nil {
		return nil, fmt.Errorf("%w: invalid Kubernetes module config: %v", modules.ErrInputRequired, err)
	}
	if _, err := singleConnectivityClusterName(parsed.Modules.Kubernetes.ClusterNames); err != nil {
		return nil, fmt.Errorf("%w: %v", modules.ErrInputRequired, err)
	}
	return map[string]any{}, nil
}

func singleConnectivityClusterName(clusterNames []string) (string, error) {
	if len(clusterNames) != 1 {
		return "", fmt.Errorf(
			"Kubernetes connectivity check requires exactly one entry in [modules.kubernetes] cluster_names; got %d",
			len(clusterNames),
		)
	}
	return clusterNames[0], nil
}

type connectivitySmokeReturn struct {
	Passed        bool   `json:"passed"`
	ClusterName   string `json:"cluster_name"`
	ServerVersion string `json:"server_version"`
	NodeCount     int    `json:"node_count"`
	PodCount      int    `json:"pod_count"`
}

func (*connectivitySmokeTest) InterpretResult(workflowResult any, workflowErr error) modules.SmokeTestResult {
	if workflowErr != nil {
		return modules.SmokeTestResult{
			Status:  modules.SmokeTestFailed,
			Message: "Kubernetes connectivity check returned an error",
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

	var result connectivitySmokeReturn
	if err := json.Unmarshal(raw, &result); err != nil {
		return modules.SmokeTestResult{
			Status:  modules.SmokeTestFailed,
			Message: "failed to decode Kubernetes connectivity result",
			Details: map[string]string{"error": err.Error()},
		}
	}

	details := map[string]string{
		"context":        result.ClusterName,
		"server_version": result.ServerVersion,
		"nodes_returned": strconv.Itoa(result.NodeCount),
		"pods_returned":  strconv.Itoa(result.PodCount),
	}
	if result.Passed {
		return modules.SmokeTestResult{
			Status:  modules.SmokeTestPassed,
			Message: fmt.Sprintf("Kubernetes connectivity verified for context %q", result.ClusterName),
			Details: details,
		}
	}
	return modules.SmokeTestResult{
		Status:  modules.SmokeTestFailed,
		Message: "Kubernetes connectivity check did not pass",
		Details: details,
	}
}

func init() {
	modules.RegisterSmokeTest(&connectivitySmokeTest{})
	modules.RegisterSmokeTestScripts(ModuleName, smokeTestScripts)
}
