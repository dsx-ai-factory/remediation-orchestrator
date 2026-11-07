// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nico

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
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

func TestListInstancesActivityRejectsUnknownStatusWithoutIO(t *testing.T) {
	failing := restClient(t, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("request sent for an invalid status")
		w.WriteHeader(http.StatusInternalServerError)
	})
	a := &activities{halls: []dataHallEntry{{cluster: "dh1", siteID: tenantOpsTestSiteID, client: failing}}}
	_, err := a.listInstancesActivity(context.Background(), ListInstancesArgs{DataHall: "dh1", Status: "ready"})
	assertNonRetryableNICoError(t, err, `unknown instance status "ready"`)
}

func TestListInstancesActivityRequiresDataHall(t *testing.T) {
	a := &activities{halls: []dataHallEntry{{cluster: "dh1", siteID: "site-1"}, {cluster: "dh2", siteID: "site-2"}}}
	_, err := a.listInstancesActivity(context.Background(), ListInstancesArgs{})
	assertNonRetryableNICoError(t, err, "data_hall is required; configured: dh1, dh2")
}

func TestListInstancesActivityRoutesByDataHallToItsTenantOperationsVPC(t *testing.T) {
	tenantOpsVPC, err := deriveTenantOperationsVPCID(tenantOpsTestSiteID)
	if err != nil {
		t.Fatalf("deriveTenantOperationsVPCID: %v", err)
	}
	served := restClient(t, func(w http.ResponseWriter, r *http.Request) {
		wantQueryValues(t, r.URL.Query(), map[string]string{"vpcId": tenantOpsVPC, "status": InstanceStatusReady, "includeRelation": "Machine"})
		writeJSON(t, w, []*Instance{{ID: "inst-1", Machine: &Machine{SerialNumber: "S1"}}})
	})
	failing := restClient(t, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("wrong data hall received the request")
		w.WriteHeader(http.StatusInternalServerError)
	})
	a := &activities{halls: []dataHallEntry{
		{cluster: "dh1", siteID: "site-1", client: failing},
		{cluster: "dh2", siteID: tenantOpsTestSiteID, client: served},
	}}

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(a.listInstancesActivity)
	encoded, err := env.ExecuteActivity(a.listInstancesActivity, ListInstancesArgs{DataHall: "dh2", Status: InstanceStatusReady})
	if err != nil {
		t.Fatalf("ExecuteActivity returned error: %v", err)
	}
	var result ListInstancesResult
	if err := encoded.Get(&result); err != nil {
		t.Fatalf("decode activity result: %v", err)
	}
	if !result.Success || result.DataHall != "dh2" || result.Count != 1 {
		t.Fatalf("result = %+v, want success from dh2 with one instance", result)
	}
}

const tenantOpsTestSiteID = "72771e6a-6f5e-4de4-a5b9-1266c4197811"

// statusFilteringTenantOpsModule serves instances like NICo does: honoring the
// status query parameter server-side.
func statusFilteringTenantOpsModule(t *testing.T, instances []*Instance) *Module {
	t.Helper()
	vpcID, err := deriveTenantOperationsVPCID(tenantOpsTestSiteID)
	if err != nil {
		t.Fatalf("deriveTenantOperationsVPCID: %v", err)
	}
	c := restClient(t, func(w http.ResponseWriter, r *http.Request) {
		wantQueryValues(t, r.URL.Query(), map[string]string{"vpcId": vpcID, "includeRelation": "Machine"})
		status := r.URL.Query().Get("status")
		matched := make([]*Instance, 0, len(instances))
		for _, instance := range instances {
			if status == "" || instance.Status == status {
				matched = append(matched, instance)
			}
		}
		writeJSON(t, w, matched)
	})
	return &Module{activities: &activities{halls: []dataHallEntry{
		{cluster: "dh1", siteID: tenantOpsTestSiteID, client: c},
	}}}
}

func TestListTenantOperationsInstancesReturnsRawInstances(t *testing.T) {
	m := statusFilteringTenantOpsModule(t, []*Instance{
		{
			ID:         "inst-1",
			Status:     InstanceStatusReady,
			Labels:     map[string]string{"hostname": "node-1"},
			Machine:    &Machine{ID: "fm-1", SerialNumber: "S1"},
			Interfaces: []InstanceInterface{{IPAddresses: []string{"10.0.0.7"}}},
		},
		{ID: "inst-no-machine"},
	})
	instances, err := m.ListInstancesCtx(context.Background(), "dh1", "")
	if err != nil {
		t.Fatalf("ListInstancesCtx returned error: %v", err)
	}
	if len(instances) != 2 {
		t.Fatalf("instances = %+v, want both, unfiltered", instances)
	}
	if got := instances[0]; got.Machine == nil || got.Machine.SerialNumber != "S1" || got.Labels["hostname"] != "node-1" {
		t.Fatalf("instances[0] = %+v, want the Machine relation and labels passed through", got)
	}
	if instances[1].Machine != nil {
		t.Fatalf("instances[1].Machine = %+v, want nil", instances[1].Machine)
	}
}

func TestListTenantOperationsInstancesPassesStatusFilter(t *testing.T) {
	m := statusFilteringTenantOpsModule(t, []*Instance{
		{ID: "inst-ready", Status: InstanceStatusReady},
		{ID: "inst-repairing", Status: InstanceStatusRepairing},
	})
	instances, err := m.ListInstancesCtx(context.Background(), "dh1", InstanceStatusReady)
	if err != nil {
		t.Fatalf("ListInstancesCtx returned error: %v", err)
	}
	if len(instances) != 1 || instances[0].ID != "inst-ready" {
		t.Fatalf("instances = %+v, want only inst-ready", instances)
	}
}

func TestListTenantOperationsInstancesRefusesUnknownAndEmptyHall(t *testing.T) {
	m := &Module{activities: &activities{halls: []dataHallEntry{{cluster: "dh1", siteID: "site-1"}, {cluster: "dh2", siteID: "site-2"}}}}
	_, err := m.ListInstancesCtx(context.Background(), "dh99", "")
	assertNonRetryableNICoError(t, err, `unknown data hall "dh99"`)
	_, err = m.ListInstancesCtx(context.Background(), "", "")
	assertNonRetryableNICoError(t, err, "data_hall is required")
}

func TestListTenantOperationsInstancesRequiresSiteID(t *testing.T) {
	m := &Module{activities: &activities{halls: []dataHallEntry{{cluster: "dh1"}}}}
	_, err := m.ListInstancesCtx(context.Background(), "dh1", "")
	assertNonRetryableNICoError(t, err, "site_id")
}

// Exercises the Starlark binding end to end, including the optional status
// keyword: MakeStarFn validates optional-parameter handling only when the
// binding is actually called.
func TestListInstancesBindingFiltersByStatusFromStarlark(t *testing.T) {
	m := statusFilteringTenantOpsModule(t, []*Instance{
		{
			ID:         "inst-ready",
			Status:     InstanceStatusReady,
			Machine:    &Machine{ID: "fm-1", SerialNumber: "S1"},
			Interfaces: []InstanceInterface{{IPAddresses: []string{"10.0.0.7"}}},
		},
		{ID: "inst-repairing", Status: InstanceStatusRepairing, Machine: &Machine{ID: "fm-2", SerialNumber: "S2"}},
	})
	m.listInstancesActFn = temporalutil.NewExecuteActivityFunc[ListInstancesArgs, ListInstancesResult](
		"nico", "list_instances", nil, temporalutil.DefaultFastTimeout,
	)
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(m.activities.listInstancesActivity, activity.RegisterOptions{Name: "nico/list_instances"})
	result, err := executeRackBinding(t, env, m, `def main():
    r = nico.list_instances("dh1", status=nico.INSTANCE_STATUS_READY)
    return [[i.machine.serial_number, i.status] for i in r.instances]
`)
	if err != nil {
		t.Fatalf("list_instances binding: %v", err)
	}
	want := []any{[]any{"S1", InstanceStatusReady}}
	if got, ok := result.([]any); !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("result = %#v, want %#v", result, want)
	}
}
