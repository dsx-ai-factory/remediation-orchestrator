// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// EnsureBootArgs contains the arguments for ensuring a node boots successfully.
type EnsureBootArgs struct {
	config       *ClusterConfig
	nodeID       NodeID
	maxRetries   int           // Maximum number of boot attempts (default 3)
	pollInterval time.Duration // Time between POST code checks (default 5 min)
	maxPolls     int           // Maximum polls per boot attempt (default 4)
	targetPost   string        // POST code indicating boot complete (default "e3")
}

// EnsureBootResult contains the result of the boot verification.
type EnsureBootResult struct {
	// Booted indicates whether the node successfully booted
	Booted bool
	// PostCode is the last observed POST code
	PostCode string
	// Attempts is the number of boot attempts made
	Attempts int
}

func (r *EnsureBootResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"booted":    scriptrt.MakeStarValue("Whether the node successfully booted.", r.Booted),
		"post_code": scriptrt.MakeStarValue("The last observed POST code.", r.PostCode),
		"attempts":  scriptrt.MakeStarValue("The number of boot attempts made.", r.Attempts),
	}
}

// ensureBootImpl attempts to boot a node, retrying with ForceRestart if it gets stuck.
// This provides resilient boot verification that can recover from stuck boot states.
func ensureBootImpl(ctx workflow.Context, m *Module, args *EnsureBootArgs) (*EnsureBootResult, error) {
	// Set defaults
	maxRetries := args.maxRetries
	if maxRetries == 0 {
		maxRetries = 3
	}

	pollInterval := args.pollInterval
	if pollInterval == 0 {
		pollInterval = 5 * time.Minute
	}

	maxPolls := args.maxPolls
	if maxPolls == 0 {
		maxPolls = 4
	}

	targetPost := args.targetPost
	if targetPost == "" {
		targetPost = "e3"
	}

	var lastPostCode string

	for attempt := 1; attempt <= maxRetries; attempt++ {
		// Wait for boot
		bootResult, err := m.waitBootImpl(ctx, m, &WaitBootArgs{
			config:       args.config,
			nodeID:       args.nodeID,
			pollInterval: pollInterval,
			maxPolls:     maxPolls,
			targetPost:   targetPost,
		})
		if err != nil {
			// Error during boot wait - might be recoverable
			continue
		}

		lastPostCode = bootResult.PostCode

		// Check if boot was successful
		if bootResult.Booted {
			return &EnsureBootResult{
				Booted:   true,
				PostCode: lastPostCode,
				Attempts: attempt,
			}, nil
		}

		// If stuck or timed out, try a force restart (unless this is the last attempt)
		if attempt < maxRetries {
			// Force restart the node
			_, err := m.setPowerStateImpl(ctx, m, &SetPowerStateArgs{
				config: args.config,
				nodeID: args.nodeID,
				State:  "ForceRestart",
			})
			if err != nil {
				// Log but continue - the restart might still work
				continue
			}

			// Give the system a moment after restart before polling again
			if err := workflow.Sleep(ctx, 30*time.Second); err != nil {
				return nil, fmt.Errorf("failed to sleep after force restart: %w", err)
			}
		}
	}

	// Failed to boot after all retries
	return &EnsureBootResult{
		Booted:   false,
		PostCode: lastPostCode,
		Attempts: maxRetries,
	}, nil
}
