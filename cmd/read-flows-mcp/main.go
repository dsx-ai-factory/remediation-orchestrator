// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Command read-flows-mcp is an MCP server over stdio that lets an assistant start the two read
// flows of examples/starlark/teleport-read-flows on a Remediation Orchestrator instance and
// fetch their results.
//
// It holds no logic of its own. Each tool is one or two calls to the orchestrator's script API,
// made as the caller whose token it was given, so what the caller may start is decided by the
// orchestrator (the workflow:operate scope), not here.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func main() {
	baseURL := flag.String("url", os.Getenv("NRO_URL"), "base URL of the orchestrator, for example https://nro.example.com (default: $NRO_URL)")
	tokenEnv := flag.String("token-env", "NRO_TOKEN", "name of the environment variable that holds the caller's bearer token; empty or unset sends none")
	tenant := flag.String("tenant", os.Getenv("NRO_TENANT"), "tenant to run in (default: $NRO_TENANT; empty lets the orchestrator decide)")
	flag.Parse()
	if *baseURL == "" {
		fmt.Fprintln(os.Stderr, "read-flows-mcp: the orchestrator's base URL is required (--url or NRO_URL)")
		os.Exit(2)
	}
	token := ""
	if *tokenEnv != "" {
		token = os.Getenv(*tokenEnv)
	}
	api, err := newFlowsClient(*baseURL, token, *tenant, nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, "read-flows-mcp:", err)
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err = newServer(api).Run(ctx, &mcp.StdioTransport{}); err != nil && ctx.Err() == nil {
		fmt.Fprintln(os.Stderr, "read-flows-mcp:", err)
		os.Exit(1)
	}
}
