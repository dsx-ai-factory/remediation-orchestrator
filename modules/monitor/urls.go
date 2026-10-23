// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package monitor

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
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
