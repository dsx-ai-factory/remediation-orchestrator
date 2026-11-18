// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/nexusdiscovery"
)

func newNexusFlushCommand(stdout, stderr io.Writer, client *http.Client) *ffcli.Command {
	flags := newFlagSet("maestroctl nexus flush-discovery", stderr)
	deploymentFile := flags.String("deployment", "", "deployment.yaml with NRO connection and authentication settings")
	tenantUUID := flags.String("tenant", "", "UUID of a tenant applying Nexus; defaults to the server's selected tenant")
	requestID := flags.String("request-id", "", "UUID identifying this flush; reuse it to retry a command idempotently")
	wait := flags.Duration("wait", 2*time.Minute, "timeout waiting for the discovery workflow to apply the flush; 0 uses the request context")
	tunnels := tunnelFlag{}
	flags.Var(tunnels, "tunnel", "local Teleport application tunnel as APP=ADDRESS")
	return &ffcli.Command{
		Name: "flush-discovery", ShortUsage: "maestroctl nexus flush-discovery -deployment FILE [-request-id UUID -wait 2m]",
		ShortHelp: "Clear the shared Nexus discovery cache and rediscover registered services.", FlagSet: flags,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) != 0 || *deploymentFile == "" || *wait < 0 {
				return fmt.Errorf("flush-discovery requires -deployment, a nonnegative -wait, and no positional arguments")
			}
			id := uuid.New()
			if *requestID != "" {
				parsed, err := uuid.Parse(*requestID)
				if err != nil || parsed == uuid.Nil {
					return fmt.Errorf("-request-id must be a nonzero UUID")
				}
				id = parsed
			}
			config, err := readDeploymentConfig(*deploymentFile)
			if err != nil {
				return err
			}
			connections, err := deploymentConnections(ctx, client, []deployment{{name: "nexus", config: config}}, tunnels)
			if err != nil {
				return err
			}
			connection, err := connections["nexus"]()
			if err != nil {
				return err
			}
			endpoint, err := apiEndpoint(connection.server, "api", "v1", "nexus", "discovery", "flush")
			if err != nil {
				return err
			}
			body, err := json.Marshal(nexusdiscovery.FlushRequest{RequestID: id.String()})
			if err != nil {
				return err
			}
			if *wait > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, *wait)
				defer cancel()
			}
			status, err := requestJSON[nexusdiscovery.FlushStatus](ctx, client, apiRequest{
				headers: nexusTenantHeaders(*tenantUUID),
				subject: "Nexus discovery", operation: "flush", method: http.MethodPost, successStatus: http.StatusAccepted, endpoint: endpoint, auth: connection.auth, body: body, mediaType: "application/json",
			})
			if err != nil {
				return err
			}
			return json.NewEncoder(stdout).Encode(status)
		},
	}
}
