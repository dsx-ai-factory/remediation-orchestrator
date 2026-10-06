// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package mcsenv

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporaltest"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
	"github.com/dsx-ai-factory/remediation-orchestrator/testenv"
	"github.com/dsx-ai-factory/remediation-orchestrator/mcs"
	"github.com/dsx-ai-factory/remediation-orchestrator/mcs/simcore"
)

// The Slurm module runs scontrol on the registry row with this tag.
const scontrolTag = "scontrol"

// Cluster configures an environment's command and slurm modules to reach a
// simulated cluster through a Bridge.
type Cluster struct {
	State *mcs.ClusterState
	// SyncInterval is the Slurm module's sync_interval.
	SyncInterval string
}

// Start implements testenv.Simulator. Its configuration overrides the same
// keys in the environment's config.
func (c *Cluster) Start(context.Context) (string, string, func() error, error) {
	config := fmt.Sprintf(`
[modules.history]

[modules.command]
default_timeout = "30s"
execution_method = "ssh"

[modules.slurm]
sync_enabled = true
cluster_id = %q
sync_interval = %q
polling_interval_override = "500ms"
scontrol_node_tag = %q
breakfix_batch_size = 5
`, c.State.ClusterID(), c.SyncInterval, scontrolTag)
	return "*", config, nil, nil
}

// SeedRegistry adds a registry row per node, named by its serial when it has
// one, and the Slurm control row, before the first Slurm sync runs.
func (c *Cluster) SeedRegistry(env *testenv.Environment) error {
	type row struct{ id, hostname, tag string }
	rows := []row{{simcore.ControlNode, simcore.ControlNode, scontrolTag}}
	for _, node := range c.State.ListNodes() {
		rows = append(rows, row{node.DatacenterNodeID(), node.ID, ""})
	}
	for _, row := range rows {
		tags := []string{}
		if row.tag != "" {
			tags = append(tags, row.tag)
		}
		if _, err := env.Pool.Exec(env.Context(), `
			INSERT INTO datacenter_nodes (datacenter_node_id, cluster_id, hostname, tags, sync_status, last_synced_at, synced_by)
			VALUES (@id, @cluster_id, @hostname, @tags, 'current', now(), 'mcs')`,
			pgx.NamedArgs{"id": row.id, "cluster_id": c.State.ClusterID(), "hostname": row.hostname, "tags": tags}); err != nil {
			return fmt.Errorf("register MCS node %s: %w", row.id, err)
		}
	}
	return nil
}

// SyncOnWait starts a Slurm sync when a script begins waiting for one, so the
// wait does not last until the next scheduled sync. A sync already running read
// Slurm before the wait began and cannot end it, so the new one queues behind it.
func SyncOnWait(next testenv.ActivityHook) testenv.ActivityHook {
	return func(ctx context.Context, name string, attempt int32, args []any) error {
		if name == "slurm/poll_until_last_update_after" && attempt == 1 {
			if err := activity.GetClient(ctx).ScheduleClient().GetHandle(ctx, slurm.SyncSlurmDBScheduleID).Trigger(ctx, client.ScheduleTriggerOptions{Overlap: enums.SCHEDULE_OVERLAP_POLICY_BUFFER_ONE}); err != nil {
				return fmt.Errorf("start Slurm sync: %w", err)
			}
		}
		return next(ctx, name, attempt, args)
	}
}

// Sync runs a Slurm sync that starts after the latest cluster change. A sync
// already running queues the new one behind it.
func Sync(ctx context.Context, c client.Client) error {
	run, err := temporaltest.TriggerScheduledWorkflow(ctx, c, slurm.SyncSlurmDBScheduleID,
		client.ScheduleTriggerOptions{Overlap: enums.SCHEDULE_OVERLAP_POLICY_BUFFER_ONE})
	if err != nil {
		return fmt.Errorf("start Slurm sync: %w", err)
	}
	if err := run.Get(ctx, nil); err != nil {
		return fmt.Errorf("Slurm sync: %w", err)
	}
	return nil
}
