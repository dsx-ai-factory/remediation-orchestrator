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

func TestRequestTypeScopeAttrs(t *testing.T) {
	r := &RequestTypeScope{
		ConnectionName: "example",
		ProjectKey:     "DEMO",
		ServiceDeskID:  "123",
		RequestTypeID:  "456",
	}
	attrs := r.Attrs()
	for _, k := range []string{"connection", "project_key", "service_desk_id", "info", "request", "requests", "transition_graph"} {
		if _, ok := attrs[k]; !ok {
			t.Errorf("missing attr %q", k)
		}
	}
	// id/name/description moved to .info(); start_workflow_when is
	// connection-only post Pass 2. Generic issue API lives on
	// Space / WorkTypeScope.
	for _, k := range []string{"id", "name", "description", "start_workflow_when", "workitem", "workitems"} {
		if _, ok := attrs[k]; ok {
			t.Errorf("unexpected attr %q on RequestTypeScope", k)
		}
	}
}

// service_desk.request_type is the only entry point for RequestTypeScope.
// Space (generic project handle) doesn't expose request_type.
func TestServiceDeskRequestTypeAttrExposure(t *testing.T) {
	sd := &ServiceDesk{ConnectionName: "example", ProjectKey: "DEMO", ServiceDeskID: "123"}
	if _, ok := sd.Attrs()["request_type"]; !ok {
		t.Errorf("ServiceDesk missing request_type attr")
	}
	space := &Space{ConnectionName: "example", ProjectKey: "DEMO"}
	if _, ok := space.Attrs()["request_type"]; ok {
		t.Errorf("Space unexpectedly exposes request_type (use service_desk(sd_id).request_type(...) for JSM)")
	}
}
