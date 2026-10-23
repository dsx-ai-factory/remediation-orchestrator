// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nico

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
)

func TestClientListInstancesBuildsFilters(t *testing.T) {
	c := restClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/org/test/nico/instance" {
			t.Errorf("path = %q, want /v2/org/test/nico/instance", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		query := r.URL.Query()
		wantQueryValues(t, query, map[string]string{
			"vpcId":           "vpc-1",
			"includeRelation": "Machine",
			"pageSize":        "100",
			"pageNumber":      "1",
		})
		writeJSON(t, w, []*Instance{{
			ID:    "inst-1",
			VPCID: "vpc-1",
			Machine: &Machine{
				ID:           "fm-1",
				SerialNumber: "S889914X3830445",
			},
			Interfaces: []InstanceInterface{{IPAddresses: []string{"10.0.0.7"}}},
		}})
	})

	instances, err := c.ListInstances(context.Background(), InstanceFilter{
		VPCID:            "vpc-1",
		IncludeRelations: []string{"Machine"},
	})
	if err != nil {
		t.Fatalf("ListInstances returned error: %v", err)
	}
	if len(instances) != 1 || instances[0].ID != "inst-1" {
		t.Fatalf("unexpected instances: %#v", instances)
	}
	if instances[0].Machine == nil || instances[0].Machine.SerialNumber != "S889914X3830445" {
		t.Fatalf("embedded machine not decoded: %#v", instances[0].Machine)
	}
}

func TestClientListInstancesNotFound(t *testing.T) {
	c := restClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	_, err := c.ListInstances(context.Background(), InstanceFilter{VPCID: "vpc-missing"})
	if err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("ListInstances error = %v, want 404", err)
	}
}

// instancePage returns n instances named after the requested page so
// pagination tests can verify ordering across pages.
func instancePage(page, n int) []*Instance {
	instances := make([]*Instance, n)
	for i := range instances {
		instances[i] = &Instance{
			ID:      fmt.Sprintf("inst-%d-%d", page, i),
			Machine: &Machine{ID: fmt.Sprintf("fm-%d-%d", page, i), SerialNumber: fmt.Sprintf("S%d%04d", page, i)},
		}
	}
	return instances
}

func TestListAllInstancesInVPCPagesUntilShortPage(t *testing.T) {
	c := restClient(t, func(w http.ResponseWriter, r *http.Request) {
		page, err := strconv.Atoi(r.URL.Query().Get("pageNumber"))
		if err != nil {
			t.Errorf("pageNumber = %q, want integer", r.URL.Query().Get("pageNumber"))
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch page {
		case 1:
			writeJSON(t, w, instancePage(1, defaultPageSize))
		case 2:
			writeJSON(t, w, instancePage(2, 3))
		default:
			t.Errorf("unexpected pageNumber %d", page)
			w.WriteHeader(http.StatusBadRequest)
		}
	})

	instances, err := listAllInstancesInVPC(context.Background(), c, InstanceFilter{VPCID: "vpc-1"})
	if err != nil {
		t.Fatalf("listAllInstancesInVPC returned error: %v", err)
	}
	if len(instances) != defaultPageSize+3 {
		t.Fatalf("len(instances) = %d, want %d", len(instances), defaultPageSize+3)
	}
	if instances[defaultPageSize].ID != "inst-2-0" {
		t.Fatalf("first second-page instance = %q, want inst-2-0", instances[defaultPageSize].ID)
	}
}

func TestListInstancesActivityRequiresVPCID(t *testing.T) {
	a := &activities{halls: []dataHallEntry{{cluster: "dh1", siteID: "site-1"}}}
	_, err := a.listInstancesActivity(context.Background(), ListInstancesArgs{})
	var applicationError *temporal.ApplicationError
	if !errors.As(err, &applicationError) || !applicationError.NonRetryable() || !strings.Contains(applicationError.Error(), "vpc_id") {
		t.Fatalf("error = %v, want non-retryable vpc_id error", err)
	}
}

func TestListInstancesActivityRequiresDataHall(t *testing.T) {
	a := &activities{halls: []dataHallEntry{{cluster: "dh1", siteID: "site-1"}, {cluster: "dh2", siteID: "site-2"}}}
	_, err := a.listInstancesActivity(context.Background(), ListInstancesArgs{VPCID: "vpc-1", SiteID: "site-2"})
	assertNonRetryableNICoError(t, err, "data_hall is required; configured: dh1, dh2")
}

func TestListInstancesActivityRoutesByDataHallAndForwardsSite(t *testing.T) {
	served := restClient(t, func(w http.ResponseWriter, r *http.Request) {
		wantQueryValues(t, r.URL.Query(), map[string]string{"vpcId": "vpc-1", "siteId": "site-2", "includeRelation": "Machine"})
		writeJSON(t, w, []*Instance{{ID: "inst-1", Machine: &Machine{SerialNumber: "S1"}}})
	})
	failing := restClient(t, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("wrong data hall received the request")
		w.WriteHeader(http.StatusInternalServerError)
	})
	a := &activities{halls: []dataHallEntry{
		{cluster: "dh1", siteID: "site-1", client: failing},
		{cluster: "dh2", siteID: "site-2", client: served},
	}}

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(a.listInstancesActivity)
	encoded, err := env.ExecuteActivity(a.listInstancesActivity, ListInstancesArgs{DataHall: "dh2", VPCID: "vpc-1", SiteID: "site-2"})
	if err != nil {
		t.Fatalf("ExecuteActivity returned error: %v", err)
	}
	var result ListInstancesResult
	if err := encoded.Get(&result); err != nil {
		t.Fatalf("decode activity result: %v", err)
	}
	if !result.Success || result.DataHall != "dh2" || result.Count != 1 {
		t.Fatalf("result = %+v, want success from site-2's hall with one instance", result)
	}
}
