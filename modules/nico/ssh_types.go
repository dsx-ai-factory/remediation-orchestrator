// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nico

import (
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/execartifacts"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/sshexec"
)

// FetchSSHUserCAPublicKeyArgs is the fetch_ssh_user_ca_public_key activity
// input. It is empty — the mount comes from [modules.nico.ssh.vault_config] —
// and exists so the activity keeps the module's args/result signature shape.
type FetchSSHUserCAPublicKeyArgs struct{}

// FetchSSHUserCAPublicKeyResult carries the user CA public key in OpenSSH
// authorized-keys form ("<type> <base64>"), already validated by vaultssh.
// There is no success or error field: Temporal discards an activity's result
// when it returns an error, so the error is the only failure channel a
// workflow ever sees.
type FetchSSHUserCAPublicKeyResult struct {
	PublicKey string `json:"public_key"`
}

// SSHBashArgs is the ssh_bash activity input. There is deliberately no
// username field: the certificate principal always comes from module
// configuration, so a script can never choose its own.
type SSHBashArgs struct {
	DataHall string `json:"data_hall,omitempty"`
	// Host may be host:port; the port defaults to 22.
	Host   string `json:"host"`
	Script string `json:"script"`
	// Env values may be secret references, resolved activity-side.
	Env map[string]string `json:"env,omitempty"`
	// Timeout is the user-supplied bound on the remote command, distinct from
	// every Temporal timeout. On expiry the command is terminated.
	Timeout              time.Duration `json:"timeout,omitempty"`
	KeepDescendantsAlive bool          `json:"keep_descendants_alive,omitempty"`
	// ExecutionHandle names one command across activity attempts, so a retry
	// reattaches instead of relaunching.
	ExecutionHandle string `json:"execution_handle,omitempty"`
}

// SSHBashResult carries the detached command's outcome. A non-zero exit code
// is data here, never an activity error. No success or error field: the
// activity error is the only failure channel a workflow sees.
type SSHBashResult struct {
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	ExitCode int    `json:"exit_code"`
	// Artifacts names the node-local files holding the output.
	Artifacts *execartifacts.Artifacts `json:"artifacts,omitempty"`
}

// Attrs exposes the command outcome to Starlark. Artifact paths stay out:
// a workflow cannot read node-local files.
func (r *SSHBashResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"stdout":    scriptrt.MakeStarValue("Captured standard output", r.Stdout),
		"stderr":    scriptrt.MakeStarValue("Captured standard error", r.Stderr),
		"exit_code": scriptrt.MakeStarValue("The command's exit code; non-zero is data, not an error", r.ExitCode),
	}
}

func newSSHBashResult(exitCode int, stdout, stderr, managementDirectory string) *SSHBashResult {
	paths := sshexec.Paths(managementDirectory)
	return &SSHBashResult{
		Stdout:    stdout,
		Stderr:    stderr,
		ExitCode:  exitCode,
		Artifacts: &paths,
	}
}

// CancelSSHBashArgs is the cancel_ssh_bash activity input. ExecutionHandle is
// required: it is how the cleanup finds the same management directory.
type CancelSSHBashArgs struct {
	DataHall             string `json:"data_hall,omitempty"`
	Host                 string `json:"host"`
	ExecutionHandle      string `json:"execution_handle"`
	KeepDescendantsAlive bool   `json:"keep_descendants_alive,omitempty"`
}

// CancelSSHBashResult carries the cleanup script's outcome, one of the
// sshexec.Outcome* constants.
type CancelSSHBashResult struct {
	Outcome string `json:"outcome"`
}

// sshCleanupFailureDetails is attached to the cleanup-failed error so a caller
// can decode the execution handle of the possibly still-running command.
type sshCleanupFailureDetails struct {
	ExecutionHandle       string `json:"execution_handle"`
	FailureType           string `json:"failure_type"`
	CancellationRequested bool   `json:"cancellation_requested"`
}
