// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package tenant

// ConfigRef identifies one tenant config row and its content hash.
type ConfigRef struct {
	ConfigID  int64
	ConfigSHA string
}

func (r ConfigRef) IsZero() bool {
	return r.ConfigID == 0
}

// ConfigSnapshot is the selected tenant module configuration plus its stable
// database identity.
type ConfigSnapshot struct {
	ConfigRef
	ConfigTOML string
}
