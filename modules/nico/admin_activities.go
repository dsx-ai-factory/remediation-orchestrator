// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nico

import (
	"context"
	"fmt"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
)

// grpcClient returns the configured NICo gRPC client or a non-retryable error.
func (dh *dataHallEntry) grpcClient() (*adminClient, error) {
	if dh.admin == nil {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("nico admin gRPC client not configured for data hall %q", dh.cluster),
			"nico_admin_unavailable", nil,
		)
	}
	return dh.admin, nil
}

// AdminListMachinesActivity lists the machines of exactly one named data hall
// through its admin gRPC client.
func (a *activities) AdminListMachinesActivity(ctx context.Context, args AdminListMachinesArgs) (*AdminListMachinesResult, error) {
	entry, err := a.routeEntry(args.DataHall)
	if err != nil {
		return nil, err
	}
	return a.adminListMachinesFromEntry(ctx, entry, args.OnlyUnhealthy, args.OnlyAboveSLA)
}

func (a *activities) adminListMachinesFromEntry(ctx context.Context, entry *dataHallEntry, onlyUnhealthy, onlyAboveSLA bool) (*AdminListMachinesResult, error) {
	log := activity.GetLogger(ctx)
	adminClient, err := entry.grpcClient()
	if err != nil {
		return nil, err
	}

	machines, err := adminClient.ListMachines(ctx, onlyUnhealthy, onlyAboveSLA)
	if err != nil {
		log.Info("nico.admin_list_machines: error", "cluster", entry.cluster, "error", err.Error())
		return &AdminListMachinesResult{
			Success: false,
			Error:   err.Error(),
			Cluster: entry.cluster,
		}, err
	}

	// set the data hall for each machine
	for _, m := range machines {
		m.DataHall = entry.cluster
	}
	log.Info("nico.admin_list_machines: ok", "cluster", entry.cluster, "count", len(machines))
	return &AdminListMachinesResult{
		Success:  true,
		Cluster:  entry.cluster,
		Machines: machines,
		Count:    len(machines),
	}, nil
}
