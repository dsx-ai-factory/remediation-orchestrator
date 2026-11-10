// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package enroot

import (
	_ "embed"
	"strings"
)

//go:embed mount_guard.sh
var mountGuardScript string

// Both privileged children must use the same mount-table validation.
func withMountGuard(script string) string {
	return strings.Replace(script, "# MOUNT_GUARD", strings.ReplaceAll(mountGuardScript, "'", "'\"'\"'"), 1)
}
