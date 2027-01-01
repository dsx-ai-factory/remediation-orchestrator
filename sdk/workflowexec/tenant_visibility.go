// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package workflowexec

import (
	"context"
	"fmt"
	"strings"
)

// AllowsUntaggedExecutions preserves access to runs created before tenant tagging
// only in single-tenant deployments.
func (e *TenantExecutor) AllowsUntaggedExecutions() bool {
	return e.mode == ModeSingle
}

// ScopeVisibilityQuery applies the executor's tenant policy to a Temporal
// visibility query while preserving legacy single-tenant visibility.
func (e *TenantExecutor) ScopeVisibilityQuery(ctx context.Context, query string) (string, error) {
	tenantIdentity, err := e.ResolveIdentity(ctx)
	if err != nil {
		return "", err
	}
	if e.mode == ModeSingle {
		return query, nil
	}
	predicate := fmt.Sprintf("%s = '%s'", SearchAttributeTenantUUID, tenantIdentity.TenantUUID)
	filter, orderBy := splitVisibilityOrderBy(query)
	if filter != "" {
		predicate = fmt.Sprintf("(%s) AND %s", filter, predicate)
	}
	if orderBy != "" {
		predicate += " " + orderBy
	}
	return predicate, nil
}

func splitVisibilityOrderBy(query string) (string, string) {
	trimmed := strings.TrimSpace(query)
	var quote byte
	for i := 0; i < len(trimmed); i++ {
		if quote != 0 {
			if trimmed[i] != quote {
				continue
			}
			if i+1 < len(trimmed) && trimmed[i+1] == quote {
				i++
				continue
			}
			quote = 0
			continue
		}
		switch trimmed[i] {
		case '\'', '"', '`':
			quote = trimmed[i]
			continue
		}
		if i > 0 && !isVisibilityWhitespace(trimmed[i-1]) {
			continue
		}
		if len(trimmed)-i < len("ORDER") || !strings.EqualFold(trimmed[i:i+len("ORDER")], "ORDER") {
			continue
		}
		by := i + len("ORDER")
		if by >= len(trimmed) || !isVisibilityWhitespace(trimmed[by]) {
			continue
		}
		for by < len(trimmed) && isVisibilityWhitespace(trimmed[by]) {
			by++
		}
		if len(trimmed)-by < len("BY") || !strings.EqualFold(trimmed[by:by+len("BY")], "BY") {
			continue
		}
		afterBy := by + len("BY")
		if afterBy < len(trimmed) && !isVisibilityWhitespace(trimmed[afterBy]) {
			continue
		}
		return strings.TrimSpace(trimmed[:i]), strings.TrimSpace(trimmed[i:])
	}
	return trimmed, ""
}

func isVisibilityWhitespace(value byte) bool {
	switch value {
	case ' ', '\t', '\n', '\r':
		return true
	default:
		return false
	}
}
