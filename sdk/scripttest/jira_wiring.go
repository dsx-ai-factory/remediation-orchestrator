// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scripttest

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/integration/sim/jirasim"
)

// jiraSimulators starts a Jira simulator for each connection test.jira
// accepts and returns the module config that points at it. Only connections
// whose fixture data is embedded in this build are offered. It reads the
// connections on each call because a package that imports scripttest
// registers its fixtures after scripttest initializes.
func jiraSimulators() map[string]func(logf func(string, ...any)) (module, config string, stop func(), err error) {
	simulators := map[string]func(logf func(string, ...any)) (module, config string, stop func(), err error){}
	for _, connection := range jirasim.AvailableConnections() {
		simulators[string(connection)] = serveJiraSimulator(connection)
	}
	return simulators
}

func serveJiraSimulator(connection jirasim.ConnectionName) func(logf func(string, ...any)) (string, string, func(), error) {
	return func(logf func(string, ...any)) (string, string, func(), error) {
		simulator, err := jirasim.NewJiraSimulator(connection)
		if err != nil {
			return "", "", nil, err
		}
		url, stop, err := simulator.Serve(logf)
		if err != nil {
			return "", "", nil, err
		}
		module, config, err := simulator.GetModuleConfigSnippet(url)
		if err != nil {
			stop()
			return "", "", nil, err
		}
		return module, config, stop, nil
	}
}
