// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package replserver

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
)

// Session status constants for the repl_sessions table.
const (
	SessionStatusRunning   = "RUNNING"
	SessionStatusCompleted = "COMPLETED"
	SessionStatusFailed    = "FAILED"
	SessionStatusTimedOut  = "TIMED_OUT"
	SessionStatusCancelled = "CANCELLED"
)

type replActivities struct {
	store store.Store
}

// insertREPLSessionArgs contains the arguments for inserting a REPL session.
type insertREPLSessionArgs struct {
	WorkflowID   string
	RunID        string
	UserID       string
	ClusterID    string
	DatacenterID string
	SessionName  string
	StartedAt    time.Time
}

// insertREPLSessionResult contains the result of inserting a REPL session.
type insertREPLSessionResult struct {
	SessionID int64
}

// insertREPLSession inserts a REPL session into the repl_sessions table.
func (ra *replActivities) insertREPLSession(ctx context.Context, args insertREPLSessionArgs) (*insertREPLSessionResult, error) {
	id, err := ra.store.InsertREPLSession(
		ctx,
		args.WorkflowID,
		args.RunID,
		args.UserID,
		args.ClusterID,
		args.DatacenterID,
		args.SessionName,
		args.StartedAt,
	)
	if err != nil {
		return nil, err
	}
	return &insertREPLSessionResult{SessionID: id}, nil
}

// updateREPLSessionStatusArgs contains the arguments for updating a REPL session status.
type updateREPLSessionStatusArgs struct {
	WorkflowID  string
	RunID       string
	Status      string // One of the SessionStatus* constants
	CompletedAt *time.Time
}

// updateREPLSessionStatusResult contains the result of updating a REPL session status.
type updateREPLSessionStatusResult struct{}

// updateREPLSessionStatus updates the status and completion time of a REPL session.
func (ra *replActivities) updateREPLSessionStatus(ctx context.Context, args updateREPLSessionStatusArgs) (*updateREPLSessionStatusResult, error) {
	err := ra.store.UpdateREPLSessionStatus(ctx, args.WorkflowID, args.RunID, args.Status, args.CompletedAt)
	if err != nil {
		return nil, err
	}
	return &updateREPLSessionStatusResult{}, nil
}

type (
	resolveTransitiveLoadDepsArgs struct {
		ScriptName string
	}
	resolveTransitiveLoadDepsResult struct {
		// Scripts is the named script plus its full transitive dependency closure,
		// sorted by name so workflow code can range over the slice deterministically.
		Scripts []*scriptrt.Script
	}
)

// resolveTransitiveLoadDeps fetches a script by name and resolves its full transitive
// dependency closure. Executed as a Temporal activity so all fetched versions are
// recorded in workflow history — replay always loads the same versions, not
// whatever is "latest" at replay time.
func (ra *replActivities) resolveTransitiveLoadDeps(ctx context.Context, args resolveTransitiveLoadDepsArgs) (*resolveTransitiveLoadDepsResult, error) {
	root, err := ra.store.GetLatestVersionOfScript(ctx, args.ScriptName)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch script %q: %w", args.ScriptName, err)
	}

	seen := make(map[string]*scriptrt.Script)
	seen[root.Name] = root
	deps, err := scriptrt.ResolveLoadDependencyScripts(ctx, ra.store, root)
	if err != nil {
		return nil, err
	}
	for name, script := range deps {
		seen[name] = script
	}

	// Convert to a sorted slice so the workflow can range over it deterministically.
	scripts := make([]*scriptrt.Script, 0, len(seen))
	for _, s := range seen {
		scripts = append(scripts, s)
	}
	slices.SortFunc(scripts, func(a, b *scriptrt.Script) int {
		return strings.Compare(a.Name, b.Name)
	})

	return &resolveTransitiveLoadDepsResult{Scripts: scripts}, nil
}
