// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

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
