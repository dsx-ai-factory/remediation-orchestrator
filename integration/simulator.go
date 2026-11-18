// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package integration

import (
	"net/http"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/testenv"
)

// LocalSimulator is the original interface, primarily for HTTP-based simulators.
// Deprecated: New simulators should implement ManagedSimulator for more flexibility.
type LocalSimulator interface {
	// a simulator always includes a handler that will be registered with a http server and launched
	http.Handler
	// AdditionalModuleConfig returns the module base name (e.g., "shoreline")
	// and the TOML configuration snippet for that module.
	AdditionalModuleConfig(handlerAddress string) (moduleBasename string, configSnippet string)
}

// ManagedSimulator is a more generic interface for simulators that manage their own lifecycle.
type ManagedSimulator interface {
	// Start launches the simulator.
	// It's the simulator's responsibility to manage its lifecycle,
	// typically by picking a free port and running its service.
	// It should register any necessary cleanup with t.Cleanup().
	// It returns the "address" (e.g., "http://host:port" for HTTP, "host:port" for SSH)
	// that the Remediation Orchestrator module under test will use to connect.
	Start(t *testing.T) (address string, err error)

	// GetModuleConfigSnippet provides the TOML string snippet necessary to configure
	// the relevant Remediation Orchestrator module to communicate with this simulator, using the
	// address returned by Start().
	// It returns:
	// - moduleBasename: The base name for the module in the config (e.g., "shoreline", "ssh_my_test_server").
	// - configSnippet: The TOML configuration string for that module.
	// - error: If any error occurs.
	GetModuleConfigSnippet(address string) (moduleBasename string, configSnippet string, err error)
}

// LaunchSimulator remains for backward compatibility with the old LocalSimulator interface.
func LaunchSimulator(t *testing.T, local LocalSimulator) (string, error) {
	address, closeServer, err := testenv.StartHTTP(t.Context(), local)
	if err != nil {
		return "", err
	}
	t.Cleanup(func() {
		if closeErr := closeServer(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	return address, nil
}
