// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package rocsenv runs a test environment's real ssh, command and slurm modules
// against a simulated ROCS cluster.
package rocsenv

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/dsx-ai-factory/remediation-orchestrator/rocs/simcore"
)

const (
	bridgeUser     = "test"
	bridgePassword = "test"
)

// Bridge is an environment's SSH server: it runs commands with Handler and
// forwards connections to the fakes in Forwards.
type Bridge struct {
	// Handler runs commands. Without one the bridge rejects sessions.
	Handler  simcore.CommandHandler
	Forwards map[string]string
	Logger   *slog.Logger
}

// Start implements testenv.Simulator. Its configuration replaces the
// environment's [modules.ssh], whose other keys, such as a known_hosts_file,
// would break the connection to the bridge.
func (b *Bridge) Start(context.Context) (string, string, func() error, error) {
	server := simcore.NewSSHBridge(simcore.SSHBridgeConfig{Handler: b.Handler, User: bridgeUser, Password: bridgePassword, Logger: b.Logger, Forwards: b.Forwards})
	address, err := server.Start()
	if err != nil {
		return "", "", nil, fmt.Errorf("start SSH bridge: %w", err)
	}
	config := fmt.Sprintf(`
user = %q
password = %q
allow_insecure_host_key = true
dial_address = %q
command_retry_wait = "1s"
`, bridgeUser, bridgePassword, address)
	return "ssh", config, func() error { server.Stop(); return nil }, nil
}
