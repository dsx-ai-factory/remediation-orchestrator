// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// WaitBootArgs contains the arguments for waiting for a node to boot.
type WaitBootArgs struct {
	config       *ClusterConfig
	nodeID       NodeID
	pollInterval time.Duration // Time between POST code checks (default 5 min)
	maxPolls     int           // Maximum number of polling attempts (default 4 = 20 min)
	targetPost   string        // POST code indicating boot complete (default "e3")
}

// WaitBootResult contains the result of the boot wait operation.
type WaitBootResult struct {
	// Booted indicates whether the node successfully reached the target POST code
	Booted bool
	// PostCode is the last observed POST code
	PostCode string
	// StuckDetected indicates if the POST code was unchanged between polls
	StuckDetected bool
}

func (r *WaitBootResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"booted":         scriptrt.MakeStarValue("Whether the node successfully booted.", r.Booted),
		"post_code":      scriptrt.MakeStarValue("The last observed POST code.", r.PostCode),
		"stuck_detected": scriptrt.MakeStarValue("Whether the boot was detected as stuck.", r.StuckDetected),
	}
}

// waitBootImpl monitors POST codes until the target code is reached or a stuck state is detected.
// Returns success when the target POST code (default "e3") is observed.
// Returns stuck=true if the POST code doesn't change between poll intervals.
func waitBootImpl(ctx workflow.Context, m *Module, args *WaitBootArgs) (*WaitBootResult, error) {
	// Set defaults
	pollInterval := args.pollInterval
	if pollInterval == 0 {
		pollInterval = 5 * time.Minute
	}

	maxPolls := args.maxPolls
	if maxPolls == 0 {
		maxPolls = 4 // 20 minutes total with 5 min interval
	}

	targetPost := args.targetPost
	if targetPost == "" {
		targetPost = "e3"
	}

	previousPost := ""

	for poll := 0; poll < maxPolls; poll++ {
		// Wait before checking (gives the system time to boot)
		if err := workflow.Sleep(ctx, pollInterval); err != nil {
			return nil, fmt.Errorf("failed to sleep during boot poll: %w", err)
		}

		// Get current POST code
		postResult, err := m.getPostCodeImpl(ctx, m, &GetPostCodeArgs{
			config: args.config,
			nodeID: args.nodeID,
		})
		if err != nil {
			// POST code query failed - might be temporary, continue polling
			continue
		}

		currentPost := postResult.PostCode

		// Check if we've reached the target POST code
		if currentPost == targetPost {
			return &WaitBootResult{
				Booted:        true,
				PostCode:      currentPost,
				StuckDetected: false,
			}, nil
		}

		// Check if the POST code is stuck (hasn't changed since last poll)
		if currentPost == previousPost && previousPost != "" {
			return &WaitBootResult{
				Booted:        false,
				PostCode:      currentPost,
				StuckDetected: true,
			}, nil
		}

		// Update previous POST code for next comparison
		previousPost = currentPost
	}

	// Timed out waiting for boot
	return &WaitBootResult{
		Booted:        false,
		PostCode:      previousPost,
		StuckDetected: false,
	}, nil
}
