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
	"net/http"
	"reflect"
	"strings"
	"testing"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

const claimedNodesTestSiteID = "72771e6a-6f5e-4de4-a5b9-1266c4197811"

func claimedNodesModule(t *testing.T, instances []*Instance) *Module {
	t.Helper()
	vpcID, err := deriveTenantOperationsVPCID(claimedNodesTestSiteID)
	if err != nil {
		t.Fatalf("deriveTenantOperationsVPCID: %v", err)
	}
	c := restClient(t, func(w http.ResponseWriter, r *http.Request) {
		wantQueryValues(t, r.URL.Query(), map[string]string{"vpcId": vpcID, "includeRelation": "Machine"})
		writeJSON(t, w, instances)
	})
	return &Module{activities: &activities{halls: []dataHallEntry{
		{cluster: "dh1", siteID: claimedNodesTestSiteID, client: c},
	}}}
}

func TestListClaimedNodesProjectsInstanceFields(t *testing.T) {
	m := claimedNodesModule(t, []*Instance{{
		ID:     "inst-1",
		Status: InstanceStatusReady,
		Labels: map[string]string{"hostname": "node-1", "external_validation_request_id": "req-1"},
		Machine: &Machine{
			ID:           "fm-1",
			SerialNumber: "S889914X3830445",
		},
		Interfaces: []InstanceInterface{{IPAddresses: []string{"10.0.0.7"}}},
	}})

	nodes, err := m.ListClaimedNodesCtx(context.Background(), "dh1", "")
	if err != nil {
		t.Fatalf("ListClaimedNodesCtx returned error: %v", err)
	}
	if len(nodes) != 1 {
		t.Fatalf("len(nodes) = %d, want 1", len(nodes))
	}
	node := nodes[0]
	if node.Serial != "S889914X3830445" || node.MachineID != "fm-1" || node.InstanceID != "inst-1" {
		t.Fatalf("unexpected identifiers: %+v", node)
	}
	if node.OverlayIP.String() != "10.0.0.7" {
		t.Fatalf("ip = %s, want 10.0.0.7", node.OverlayIP)
	}
	if node.Status != InstanceStatusReady {
		t.Fatalf("status = %q, want Ready", node.Status)
	}
	if node.Labels["hostname"] != "node-1" || node.Labels["external_validation_request_id"] != "req-1" {
		t.Fatalf("labels = %v, want the instance labels passed through", node.Labels)
	}
}

// An instance with no resolvable serial is skipped, not fatal: one broken
// relation must not stop the hall from being listed.
func TestListClaimedNodesSkipsMissingMachine(t *testing.T) {
	m := claimedNodesModule(t, []*Instance{
		{ID: "inst-no-machine"},
		{
			ID:         "inst-ok",
			Machine:    &Machine{ID: "fm-1", SerialNumber: "S1"},
			Interfaces: []InstanceInterface{{IPAddresses: []string{"10.0.0.7"}}},
		},
	})
	nodes, err := m.ListClaimedNodesCtx(context.Background(), "dh1", "")
	if err != nil {
		t.Fatalf("ListClaimedNodesCtx returned error: %v", err)
	}
	if len(nodes) != 1 || nodes[0].Serial != "S1" {
		t.Fatalf("nodes = %+v, want only S1", nodes)
	}
}

// An instance with no overlay IP yet is still claimed capacity: it must be
// returned with a zero OverlayIP (resolving), not dropped from the list.
func TestListClaimedNodesKeepsInstancesWithoutIP(t *testing.T) {
	m := claimedNodesModule(t, []*Instance{
		{
			ID:      "inst-no-ip",
			Status:  InstanceStatusConfiguring,
			Machine: &Machine{ID: "fm-1", SerialNumber: "S1"},
		},
		{
			ID:         "inst-ok",
			Status:     InstanceStatusReady,
			Machine:    &Machine{ID: "fm-2", SerialNumber: "S2"},
			Interfaces: []InstanceInterface{{IPAddresses: []string{"10.0.0.9"}}},
		},
	})

	nodes, err := m.ListClaimedNodesCtx(context.Background(), "dh1", "")
	if err != nil {
		t.Fatalf("ListClaimedNodesCtx returned error: %v", err)
	}
	if len(nodes) != 2 {
		t.Fatalf("nodes = %+v, want both instances", nodes)
	}
	if nodes[0].Serial != "S1" || nodes[0].OverlayIP.IsValid() {
		t.Fatalf("nodes[0] = %+v, want S1 with no overlay IP yet", nodes[0])
	}
	if nodes[1].Serial != "S2" || nodes[1].OverlayIP.String() != "10.0.0.9" {
		t.Fatalf("nodes[1] = %+v, want S2 at 10.0.0.9", nodes[1])
	}
}

// One instance's unparseable address must not fail the whole listing: the
// node comes back address-less, like one still resolving an IP. A malformed
// address alongside a valid one still yields the valid address, because the
// flattened list has no privileged index.
func TestListClaimedNodesKeepsNodeWithMalformedIP(t *testing.T) {
	m := claimedNodesModule(t, []*Instance{
		{
			ID:         "inst-all-bad",
			Machine:    &Machine{ID: "fm-1", SerialNumber: "S1"},
			Interfaces: []InstanceInterface{{IPAddresses: []string{"not-an-ip"}}},
		},
		{
			ID:         "inst-bad-then-good",
			Machine:    &Machine{ID: "fm-2", SerialNumber: "S2"},
			Interfaces: []InstanceInterface{{IPAddresses: []string{"not-an-ip", "10.0.0.9"}}},
		},
	})
	nodes, err := m.ListClaimedNodesCtx(context.Background(), "dh1", "")
	if err != nil {
		t.Fatalf("ListClaimedNodesCtx returned error: %v", err)
	}
	if len(nodes) != 2 {
		t.Fatalf("nodes = %+v, want both instances", nodes)
	}
	if nodes[0].Serial != "S1" || nodes[0].OverlayIP.IsValid() {
		t.Fatalf("nodes[0] = %+v, want S1 with no overlay IP", nodes[0])
	}
	if nodes[1].Serial != "S2" || nodes[1].OverlayIP.String() != "10.0.0.9" {
		t.Fatalf("nodes[1] = %+v, want S2 at the first parseable address", nodes[1])
	}
}

func TestListClaimedNodesRequiresSiteID(t *testing.T) {
	m := &Module{activities: &activities{halls: []dataHallEntry{{cluster: "dh1"}}}}
	_, err := m.ListClaimedNodesCtx(context.Background(), "dh1", "")
	if err == nil || !strings.Contains(err.Error(), "site_id") {
		t.Fatalf("ListClaimedNodesCtx error = %v, want site_id error", err)
	}
}

func TestListClaimedNodesActivityReturnsResult(t *testing.T) {
	m := claimedNodesModule(t, []*Instance{{
		ID:         "inst-1",
		Machine:    &Machine{ID: "fm-1", SerialNumber: "S1"},
		Interfaces: []InstanceInterface{{IPAddresses: []string{"10.0.0.7"}}},
	}})

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(m.activities.listClaimedNodesActivity)
	encoded, err := env.ExecuteActivity(m.activities.listClaimedNodesActivity, ListClaimedNodesArgs{DataHall: "dh1"})
	if err != nil {
		t.Fatalf("ExecuteActivity returned error: %v", err)
	}
	var result ListClaimedNodesResult
	if err := encoded.Get(&result); err != nil {
		t.Fatalf("decode activity result: %v", err)
	}
	if !result.Success || result.Count != 1 {
		t.Fatalf("result = %+v, want one claimed node", result)
	}
	node := result.Nodes[0]
	if node.Serial != "S1" || node.OverlayIP.String() != "10.0.0.7" || node.DataHall != "dh1" {
		t.Fatalf("node = %+v, want S1 at 10.0.0.7 from dh1", node)
	}
}

// statusFilteringClaimedNodesModule serves instances like NICo does: honoring
// the status query parameter server-side.
func statusFilteringClaimedNodesModule(t *testing.T, instances []*Instance) *Module {
	t.Helper()
	vpcID, err := deriveTenantOperationsVPCID(claimedNodesTestSiteID)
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
		{cluster: "dh1", siteID: claimedNodesTestSiteID, client: c},
	}}}
}

// The status filter is pushed down to NICo's instance listing as its status
// query parameter.
func TestListClaimedNodesActivityFiltersByStatus(t *testing.T) {
	m := statusFilteringClaimedNodesModule(t, []*Instance{
		{
			ID:         "inst-ready",
			Status:     InstanceStatusReady,
			Machine:    &Machine{ID: "fm-1", SerialNumber: "S1"},
			Interfaces: []InstanceInterface{{IPAddresses: []string{"10.0.0.7"}}},
		},
		{
			ID:      "inst-configuring",
			Status:  InstanceStatusConfiguring,
			Machine: &Machine{ID: "fm-2", SerialNumber: "S2"},
		},
	})

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(m.activities.listClaimedNodesActivity)
	encoded, err := env.ExecuteActivity(m.activities.listClaimedNodesActivity, ListClaimedNodesArgs{DataHall: "dh1", Status: InstanceStatusReady})
	if err != nil {
		t.Fatalf("ExecuteActivity returned error: %v", err)
	}
	var result ListClaimedNodesResult
	if err := encoded.Get(&result); err != nil {
		t.Fatalf("decode activity result: %v", err)
	}
	if result.Count != 1 || result.Nodes[0].Serial != "S1" {
		t.Fatalf("result = %+v, want only the Ready node S1", result)
	}
}

func TestListClaimedNodesActivityRejectsUnknownAndEmptyDataHall(t *testing.T) {
	m := &Module{activities: &activities{halls: []dataHallEntry{{cluster: "dh1", siteID: "site-1"}, {cluster: "dh2", siteID: "site-2"}}}}
	_, err := m.activities.listClaimedNodesActivity(context.Background(), ListClaimedNodesArgs{DataHall: "dh99"})
	assertNonRetryableNICoError(t, err, `unknown data hall "dh99"`)
	_, err = m.activities.listClaimedNodesActivity(context.Background(), ListClaimedNodesArgs{})
	assertNonRetryableNICoError(t, err, "data_hall is required")
}

// list_claimed_nodes is not an aggregate: it lists exactly the named hall.
func TestListClaimedNodesActivityTouchesOnlyTheNamedHall(t *testing.T) {
	vpcID, err := deriveTenantOperationsVPCID(claimedNodesTestSiteID)
	if err != nil {
		t.Fatalf("deriveTenantOperationsVPCID: %v", err)
	}
	var otherRequests int
	hallClient := func(serial, ip string) *client {
		return restClient(t, func(w http.ResponseWriter, r *http.Request) {
			wantQueryValues(t, r.URL.Query(), map[string]string{"vpcId": vpcID})
			writeJSON(t, w, []*Instance{{
				ID:         "inst-" + serial,
				Machine:    &Machine{ID: "fm-" + serial, SerialNumber: serial},
				Interfaces: []InstanceInterface{{IPAddresses: []string{ip}}},
			}})
		})
	}
	other := restClient(t, func(w http.ResponseWriter, _ *http.Request) {
		otherRequests++
		writeJSON(t, w, []*Instance{})
	})
	m := &Module{activities: &activities{halls: []dataHallEntry{
		{cluster: "dh1", siteID: claimedNodesTestSiteID, client: other},
		{cluster: "dh2", siteID: claimedNodesTestSiteID, client: hallClient("S2", "10.0.0.8")},
	}}}

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(m.activities.listClaimedNodesActivity)
	encoded, err := env.ExecuteActivity(m.activities.listClaimedNodesActivity, ListClaimedNodesArgs{DataHall: "dh2"})
	if err != nil {
		t.Fatalf("ExecuteActivity returned error: %v", err)
	}
	var result ListClaimedNodesResult
	if err := encoded.Get(&result); err != nil {
		t.Fatalf("decode activity result: %v", err)
	}
	if !result.Success || result.Count != 1 || result.Nodes[0].DataHall != "dh2" {
		t.Fatalf("result = %+v, want one node from dh2", result)
	}
	if otherRequests != 0 {
		t.Fatalf("dh1 requests = %d, want 0", otherRequests)
	}
}

func TestListClaimedNodesActivityDoesNotRetryDeterministicFailures(t *testing.T) {
	// A hall without a configured site_id can never succeed.
	m := &Module{activities: &activities{halls: []dataHallEntry{{cluster: "dh1"}}}}

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(m.activities.listClaimedNodesActivity)
	_, err := env.ExecuteActivity(m.activities.listClaimedNodesActivity, ListClaimedNodesArgs{DataHall: "dh1"})
	if err == nil {
		t.Fatal("expected error for a hall without a site_id")
	}
	var applicationError *temporal.ApplicationError
	if !errors.As(err, &applicationError) || !applicationError.NonRetryable() {
		t.Fatalf("error = %v, want non-retryable application error", err)
	}
}

// Exercises the Starlark binding end to end, including the optional status
// keyword: MakeStarFn validates optional-parameter handling only when the
// binding is actually called.
func TestListClaimedNodesBindingFiltersByStatusFromStarlark(t *testing.T) {
	m := statusFilteringClaimedNodesModule(t, []*Instance{
		{
			ID:         "inst-ready",
			Status:     InstanceStatusReady,
			Labels:     map[string]string{"hostname": "node-1"},
			Machine:    &Machine{ID: "fm-1", SerialNumber: "S1"},
			Interfaces: []InstanceInterface{{IPAddresses: []string{"10.0.0.7"}}},
		},
		{
			ID:      "inst-configuring",
			Status:  InstanceStatusConfiguring,
			Machine: &Machine{ID: "fm-2", SerialNumber: "S2"},
		},
	})
	m.listClaimedNodesActFn = temporalutil.NewExecuteActivityFunc[ListClaimedNodesArgs, ListClaimedNodesResult](
		"nico", "list_claimed_nodes", nil, temporalutil.DefaultFastTimeout,
	)
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(m.activities.listClaimedNodesActivity, activity.RegisterOptions{Name: "nico/list_claimed_nodes"})
	result, err := executeRackBinding(t, env, m, `def main():
    r = nico.list_claimed_nodes("dh1", status=nico.INSTANCE_STATUS_READY)
    return [[n.serial, n.status, n.labels["hostname"], n.overlay_ip] for n in r.nodes]
`)
	if err != nil {
		t.Fatalf("list_claimed_nodes binding: %v", err)
	}
	want := []any{[]any{"S1", InstanceStatusReady, "node-1", "10.0.0.7"}}
	if got, ok := result.([]any); !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("result = %#v, want %#v", result, want)
	}
}

func TestDataHallsReturnsConfiguredLabels(t *testing.T) {
	m := &Module{activities: &activities{halls: []dataHallEntry{{cluster: "dh1"}, {cluster: "dh2"}}}}
	halls := m.DataHalls()
	if len(halls) != 2 || halls[0] != "dh1" || halls[1] != "dh2" {
		t.Fatalf("DataHalls = %v, want [dh1 dh2]", halls)
	}
}
