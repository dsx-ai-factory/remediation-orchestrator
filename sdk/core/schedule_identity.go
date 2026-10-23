// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"fmt"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

// TenantScopedScheduleID returns the ID format used for tenant-owned scheduled Temporal work.
func TenantScopedScheduleID(tenantUUID, tenantID, originalID string) string {
	if tenantID == "" || tenantID == tenant.DefaultTenantID {
		return originalID
	}
	if tenantUUID == "" {
		return fmt.Sprintf("%s:%s", tenantID, originalID)
	}
	return fmt.Sprintf("%s:%s:%s", tenantID, tenantUUID, originalID)
}

// ScheduleOriginalIDForTenant returns the unprefixed ID when a schedule is owned by the tenant.
func ScheduleOriginalIDForTenant(scheduleID, tenantUUID, tenantID string) (string, bool) {
	if originalID, ok := tenant.OriginalIDFromScopedID(scheduleID, tenantUUID); ok {
		return originalID, true
	}
	if tenantID == "" || tenantID == tenant.DefaultTenantID {
		if strings.Contains(scheduleID, ":") {
			return "", false
		}
		return scheduleID, true
	}
	parts := strings.SplitN(scheduleID, ":", 3)
	if len(parts) >= 3 && parts[1] == tenantUUID {
		return parts[2], true
	}
	if len(parts) == 2 && parts[0] == tenantID {
		return parts[1], true
	}
	return "", false
}
