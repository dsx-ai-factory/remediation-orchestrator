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
