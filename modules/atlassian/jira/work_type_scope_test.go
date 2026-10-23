// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package jira

import (
	"testing"
)

func TestWorkTypeScopeAttrs(t *testing.T) {
	w := &WorkTypeScope{
		ConnectionName: "example",
		ProjectKey:     "DEMO",
		IssueTypeID:    "10001",
	}
	attrs := w.Attrs()
	for _, k := range []string{"connection", "project_key", "info", "workitem", "workitems", "transition_graph"} {
		if _, ok := attrs[k]; !ok {
			t.Errorf("missing attr %q", k)
		}
	}
	// id/name/description moved to .info(); start_workflow_when is
	// connection-only post Pass 2. JSM-shaped operations live on
	// ServiceDesk / RequestTypeScope.
	for _, k := range []string{"id", "name", "description", "start_workflow_when", "request", "requests"} {
		if _, ok := attrs[k]; ok {
			t.Errorf("unexpected attr %q on WorkTypeScope", k)
		}
	}
}
