// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package enroot

import (
	"crypto/sha256"
	"fmt"
	"path"

	"github.com/google/uuid"
	"go.temporal.io/sdk/workflow"
)

const defaultOutputRoot = "/tmp/maestro-container-runs"

type runPaths struct {
	identifier    string
	containerName string
	logDirectory  string
	squashPath    string
}

// Record the random component through SideEffect so replay reuses the original
// node-local identity instead of addressing a different invocation directory.
func newRunPaths(ctx workflow.Context, outputRoot string) (runPaths, error) {
	var nonce string
	if err := workflow.SideEffect(ctx, func(workflow.Context) interface{} {
		return uuid.NewString()
	}).Get(&nonce); err != nil {
		return runPaths{}, fmt.Errorf("recording container run identifier: %w", err)
	}
	execution := workflow.GetInfo(ctx).WorkflowExecution
	return runPathsWithNonce(outputRoot, execution.ID, execution.RunID, nonce), nil
}

// Hash workflow identity and nonce so node-local names are fixed-size and do
// not expose caller-controlled workflow IDs to the shell protocol.
func runPathsWithNonce(outputRoot, workflowID, runID, nonce string) runPaths {
	source := workflowID + "\x00" + runID + "\x00" + nonce
	identifier := fmt.Sprintf("%x", sha256.Sum256([]byte(source)))[:16]
	runDirectory := path.Join(path.Clean(outputRoot), "run-"+identifier)
	return runPaths{
		identifier:    identifier,
		containerName: "maestro-" + identifier,
		logDirectory:  path.Join(runDirectory, "logs"),
		squashPath:    path.Join(runDirectory, "image.sqsh"),
	}
}
