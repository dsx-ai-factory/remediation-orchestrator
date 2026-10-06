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
	"context"
	"errors"
	"net/http"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/vaultssh"
)

// Separate types so a workflow can tell "fix Maestro's config" from "fix
// Vault's side".
const (
	nicoSSHConfigErrorType = "NICoSSHConfigError"
	nicoSSHVaultErrorType  = "NICoSSHVaultError"
)

// sshCertAuthoritySource reads a Vault SSH mount's CA public key.
// vaultssh.SignerSource implements it; a test can stand in for Vault.
type sshCertAuthoritySource interface {
	CAPublicKey(ctx context.Context, mount string) (string, error)
}

// FetchSSHUserCAPublicKeyActivity reads the user CA public key from the Vault
// SSH mount that signs Maestro's SSH certificates. One step of the screening
// operating system reconciler: the key becomes the TrustedUserCAKeys material
// create_screening_operating_system embeds. User scripts never call it.
func (a *activities) FetchSSHUserCAPublicKeyActivity(ctx context.Context, _ FetchSSHUserCAPublicKeyArgs) (*FetchSSHUserCAPublicKeyResult, error) {
	if a.sshSigner == nil {
		return nil, temporal.NewNonRetryableApplicationError(
			"nico ssh is not configured; add a [modules.nico.ssh] section", nicoSSHConfigErrorType, nil)
	}
	key, err := a.sshSigner.CAPublicKey(ctx, a.sshUserCAMount)
	if err != nil {
		// The error carries the Vault URL and response body into workflow
		// history. Deliberate: history is operator-only, the same audience as
		// the config holding the address, and the body is Vault's errors JSON,
		// never credential material.
		return nil, classifySSHError(err, activity.GetInfo(ctx).Attempt)
	}
	return &FetchSSHUserCAPublicKeyResult{PublicKey: key}, nil
}

// classifySSHError fails fast on failures no retry can fix, mirroring
// classifyNICoActivityError: retry-worthy statuses are allowlisted and every
// other Vault response is permanent.
func classifySSHError(err error, attempt int32) error {
	var vaultErr *vaultssh.ResponseError
	if !errors.As(err, &vaultErr) {
		// Non-HTTP failures stay retryable: vaultssh does not type its
		// permanent ones yet, and over-retrying is the safer default.
		return err
	}
	switch {
	case vaultErr.StatusCode == http.StatusUnauthorized,
		vaultErr.StatusCode == http.StatusForbidden:
		// Vault answers 403 both for an expired token and for a policy that
		// denies the path, and the two are indistinguishable. vaultssh drops
		// its cached token on these, so the retry logs in again: if a second
		// attempt is still denied the token was never the problem.
		if attempt > 1 {
			return temporal.NewNonRetryableApplicationError(err.Error(), nicoSSHVaultErrorType, err)
		}
		return err
	// 412 is Vault's performance-standby stale-read signal.
	case vaultErr.StatusCode == http.StatusPreconditionFailed,
		vaultErr.StatusCode == http.StatusRequestTimeout,
		vaultErr.StatusCode == http.StatusTooEarly,
		vaultErr.StatusCode == http.StatusTooManyRequests,
		vaultErr.StatusCode >= http.StatusInternalServerError:
		return err
	}
	return temporal.NewNonRetryableApplicationError(err.Error(), nicoSSHVaultErrorType, err)
}
