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

import (
	"fmt"
	"strings"
)

// ScopedID returns a tenant-scoped ID. Default tenant keeps the original ID for
// backward compatibility; non-default tenants include both human-readable ID
// and stable UUID when both are available.
func ScopedID(tenantID, tenantUUID, originalID string) string {
	if tenantID == DefaultTenantID {
		return originalID
	}
	if tenantID != "" && tenantUUID != "" && strings.HasPrefix(originalID, fmt.Sprintf("%s:%s:", tenantID, tenantUUID)) {
		return originalID
	}
	if tenantUUID == "" || tenantUUID == DefaultTenantUUID.String() {
		if tenantID == "" {
			return originalID
		}
		if strings.HasPrefix(originalID, tenantID+":") {
			return originalID
		}
		return fmt.Sprintf("%s:%s", tenantID, originalID)
	}
	if IDFromScopedID(originalID, tenantUUID) != "" {
		return originalID
	}
	if strings.HasPrefix(originalID, tenantUUID+":") {
		return originalID
	}
	if tenantID == "" || tenantID == tenantUUID {
		return fmt.Sprintf("%s:%s", tenantUUID, originalID)
	}
	return fmt.Sprintf("%s:%s:%s", tenantID, tenantUUID, originalID)
}

// IDFromScopedID returns the human-readable tenant ID from an ID formatted by
// ScopedID, when the scoped ID includes the supplied tenant UUID.
func IDFromScopedID(scopedID, tenantUUID string) string {
	tenantID, _, ok := parseScopedID(scopedID, tenantUUID)
	if !ok {
		return ""
	}
	return tenantID
}

// OriginalIDFromScopedID returns the original ID when scopedID includes the
// supplied tenant UUID.
func OriginalIDFromScopedID(scopedID, tenantUUID string) (string, bool) {
	_, originalID, ok := parseScopedID(scopedID, tenantUUID)
	return originalID, ok
}

func parseScopedID(scopedID, tenantUUID string) (string, string, bool) {
	if tenantUUID == "" {
		return "", "", false
	}
	parts := strings.SplitN(scopedID, ":", 3)
	if len(parts) == 3 && parts[1] == tenantUUID {
		return parts[0], parts[2], true
	}
	if originalID, ok := strings.CutPrefix(scopedID, tenantUUID+":"); ok {
		return "", originalID, true
	}
	return "", "", false
}
