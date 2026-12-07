// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/dsx-ai-factory/remediation-orchestrator/rocs"
	rocsrender "github.com/dsx-ai-factory/remediation-orchestrator/rocs/render"
	"github.com/dsx-ai-factory/remediation-orchestrator/rocs/simcore"
)

func main() {
	configPath := flag.String("config", "", "path to the ROCS cluster config")
	port := flag.Int("port", 2222, "local SSH port")
	flag.Parse()

	if *configPath == "" {
		fmt.Fprintln(os.Stderr, "error: --config is required")
		os.Exit(2)
	}
	if workspace := os.Getenv("BUILD_WORKSPACE_DIRECTORY"); workspace != "" && !filepath.IsAbs(*configPath) {
		*configPath = filepath.Join(workspace, *configPath)
	}

	cluster, err := rocs.LoadClusterState(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: load cluster: %v\n", err)
		os.Exit(1)
	}
	rocsrender.RegisterDefaults(cluster)

	bridge := simcore.NewSSHBridge(simcore.SSHBridgeConfig{
		Handler:     simcore.NewClusterCommandHandler(cluster),
		BindAddress: "127.0.0.1",
		Port:        *port,
		User:        "rocs",
		Password:    "rocs",
		Logger:      slog.New(slog.NewTextHandler(os.Stderr, nil)),
	})
	address, err := bridge.Start()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: start SSH bridge: %v\n", err)
		os.Exit(1)
	}
	defer bridge.Stop()

	fmt.Printf("ROCS is ready at %s (user: rocs, password: rocs)\n", address)
	fmt.Println("Press Ctrl-C to stop.")

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
}
