// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package tenantcontext

import (
	"fmt"
	"strings"
)

const (
	// TenantPrefix is the prefix for tenant-scoped activity names.
	TenantPrefix = "tenant:"
)

// FormatActivityName constructs a tenant-scoped activity name.
// Format: "tenant:UUID/module/activity"
// Example: "tenant:550e8400-e29b-41d4-a716-446655440000/ssh/execute"
// If tenantUUID is empty, returns the legacy format "module/activity".
func FormatActivityName(tenantUUID, moduleName, activityName string) string {
	baseActivityName := fmt.Sprintf("%s/%s", moduleName, activityName)
	if tenantUUID == "" {
		return baseActivityName
	}
	return fmt.Sprintf("%s%s/%s", TenantPrefix, tenantUUID, baseActivityName)
}

// ParseActivityName extracts tenant UUID, module name, and activity name from a full activity name.
// Supports both formats:
// - New format: "tenant:UUID/module/activity" -> (UUID, module, activity, nil)
// - Legacy format: "module/activity" -> ("", module, activity, nil)
// Returns error if the format is invalid.
func ParseActivityName(fullName string) (tenantUUID, moduleName, activityName string, err error) {
	// Check if it's the new tenant-prefixed format
	if strings.HasPrefix(fullName, TenantPrefix) {
		// Remove prefix and split: "UUID/module/activity"
		rest := strings.TrimPrefix(fullName, TenantPrefix)
		parts := strings.SplitN(rest, "/", 3)
		if len(parts) != 3 {
			return "", "", "", fmt.Errorf("invalid tenant-scoped activity name format: %q (expected tenant:UUID/module/activity)", fullName)
		}
		return parts[0], parts[1], parts[2], nil
	}

	// Legacy format: "module/activity"
	moduleName, activityName, found := strings.Cut(fullName, "/")
	if !found {
		return "", "", "", fmt.Errorf("invalid activity name format: %q (expected module/activity)", fullName)
	}
	return "", moduleName, activityName, nil
}

// IsTenantScoped returns true if the activity name includes a tenant prefix.
func IsTenantScoped(fullName string) bool {
	return strings.HasPrefix(fullName, TenantPrefix)
}
