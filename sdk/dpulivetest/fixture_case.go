// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package dpulivetest

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/mqtt"
)

func (f *fixture) prepare(ctx context.Context, tc Case) (Snapshot, error) {
	if _, active := f.target(); active {
		return Snapshot{}, errors.New("previous fixture requires cleanup")
	}
	original, err := f.kube.routes(ctx, tc)
	if err != nil {
		return Snapshot{}, err
	}
	before, err := f.physicalSnapshot(ctx, tc)
	if err != nil {
		return before, err
	}
	if before.Assigned || !before.Protected || before.Revision != f.cfg.DeploymentRevision {
		return before, errors.New("fixture requires approved revision and protected, physically unassigned target")
	}
	cause := json.RawMessage(f.cfg.Fixture.FailureCauses[tc.Action])
	if !json.Valid(cause) {
		return before, errors.New("approved per-action failure cause must be JSON")
	}
	if err = f.relay.baselineFor(tc); err != nil {
		return before, err
	}
	f.mu.Lock()
	f.active = &tc
	f.powers = 0
	f.sets = 0
	f.attempts = 0
	f.actionStarted = false
	f.accepted = false
	f.failReads = false
	f.applied = nil
	f.mu.Unlock()
	f.beforeID = ""
	if err = f.checkpoint(); err != nil {
		return before, err
	}
	if tc.Scenario == "disabled" {
		changed, changeErr := disabledConfig(original, tc.NICoModule)
		if changeErr != nil {
			return before, changeErr
		}
		f.mu.Lock()
		f.originalConfig = original
		f.mu.Unlock()
		if err = f.checkpoint(); err != nil {
			return before, err
		}
		if err = f.kube.restore(ctx, original, changed); err != nil {
			return before, err
		}
		before.Enabled = false
		f.recordFault("remediation-disabled")
	}
	before, err = f.physicalSnapshot(ctx, tc)
	if err != nil {
		return before, err
	}
	if before.Assigned || !before.Protected || before.Revision != f.cfg.DeploymentRevision {
		return before, errors.New("prepared target no longer matches approved protected identity")
	}
	if tc.Scenario == "assigned" {
		before.Assigned = true
	}
	at := time.Now().UTC()
	event := mqtt.MachineStateEvent{HostMachineID: tc.HostID, Timestamp: at, ManagedHostState: mqtt.ManagedHostState{State: "failed", ComponentMachineID: tc.DpuIDs[0], Details: mqtt.MachineStateDetails{FailedAt: &at, Cause: cause}}}
	before.FixtureFaults = nil
	before.Event, err = json.Marshal(event)
	before.PowerSubmissions = 0
	before.FirmwareSubmissions = 0
	before.DispatchAttempts = 0
	before.ObservedAt = time.Now().UTC()
	return before, err
}

func (f *fixture) cleanup(ctx context.Context, tc Case) (Snapshot, error) {
	f.mu.Lock()
	f.failReads = false
	replicas := f.replicas
	original := f.originalConfig
	f.mu.Unlock()
	f.relay.unblock()
	if replicas > 0 {
		if err := f.kube.resume(ctx, replicas); err != nil {
			return Snapshot{}, err
		}
		f.mu.Lock()
		f.replicas = 0
		f.mu.Unlock()
	}
	if original != "" {
		expected, err := disabledConfig(original, tc.NICoModule)
		if err != nil {
			return Snapshot{}, err
		}
		if err := f.kube.restore(ctx, expected, original); err != nil {
			return Snapshot{}, err
		}
		f.mu.Lock()
		f.originalConfig = ""
		f.mu.Unlock()
	}
	if err := f.relay.restoreRetained(ctx, tc.HostID); err != nil {
		return Snapshot{}, err
	}
	snapshot, err := f.physicalSnapshot(ctx, tc)
	if err != nil {
		return snapshot, err
	}
	f.mu.Lock()
	f.active = nil
	f.quarantined = false
	err = f.checkpointLocked()
	f.mu.Unlock()
	return snapshot, err
}
