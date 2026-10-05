// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package monitor

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/router"
)

func monitorURL(r *http.Request, path string, values url.Values) string {
	query := url.Values{}
	for key, vals := range values {
		for _, val := range vals {
			query.Add(key, val)
		}
	}
	tenantValue := strings.TrimSpace(r.URL.Query().Get(router.TenantQueryParam))
	if tenantValue == "" {
		tenantValue = router.TenantValueFromRequest(r)
	}
	if tenantValue != "" {
		query.Set(router.TenantQueryParam, tenantValue)
	}
	if len(query) == 0 {
		return path
	}
	return path + "?" + query.Encode()
}
