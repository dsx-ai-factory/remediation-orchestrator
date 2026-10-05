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
	"strings"
	"testing"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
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

func TestListClaimedNodesProjectsSerialAndIP(t *testing.T) {
	m := claimedNodesModule(t, []*Instance{{
		ID: "inst-1",
		Machine: &Machine{
			ID:           "fm-1",
			SerialNumber: "S889914X3830445",
		},
		Interfaces: []InstanceInterface{{IPAddresses: []string{"10.0.0.7"}}},
	}})

	nodes, err := m.ListClaimedNodesCtx(context.Background(), "dh1")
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
}

func TestListClaimedNodesRejectsMissingMachine(t *testing.T) {
	m := claimedNodesModule(t, []*Instance{{ID: "inst-1"}})
	_, err := m.ListClaimedNodesCtx(context.Background(), "dh1")
	if err == nil || !strings.Contains(err.Error(), "machine relation") {
		t.Fatalf("ListClaimedNodesCtx error = %v, want missing machine relation error", err)
	}
}

func TestListClaimedNodesExcludesInstancesWithoutIP(t *testing.T) {
	m := claimedNodesModule(t, []*Instance{
		{
			ID:      "inst-no-ip",
			Machine: &Machine{ID: "fm-1", SerialNumber: "S1"},
		},
		{
			ID:         "inst-ok",
			Machine:    &Machine{ID: "fm-2", SerialNumber: "S2"},
			Interfaces: []InstanceInterface{{IPAddresses: []string{"10.0.0.9"}}},
		},
	})

	nodes, err := m.ListClaimedNodesCtx(context.Background(), "dh1")
	if err != nil {
		t.Fatalf("ListClaimedNodesCtx returned error: %v", err)
	}
	if len(nodes) != 1 || nodes[0].Serial != "S2" {
		t.Fatalf("nodes = %+v, want only S2", nodes)
	}
}

func TestListClaimedNodesRejectsMalformedIP(t *testing.T) {
	m := claimedNodesModule(t, []*Instance{{
		ID:         "inst-1",
		Machine:    &Machine{ID: "fm-1", SerialNumber: "S1"},
		Interfaces: []InstanceInterface{{IPAddresses: []string{"not-an-ip"}}},
	}})
	_, err := m.ListClaimedNodesCtx(context.Background(), "dh1")
	if err == nil || !strings.Contains(err.Error(), "parse overlay IP") {
		t.Fatalf("ListClaimedNodesCtx error = %v, want parse error", err)
	}
}

func TestListClaimedNodesRequiresSiteID(t *testing.T) {
	m := &Module{activities: &activities{halls: []dataHallEntry{{cluster: "dh1"}}}}
	_, err := m.ListClaimedNodesCtx(context.Background(), "dh1")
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
	m := claimedNodesModule(t, []*Instance{{ID: "inst-1"}}) // no machine relation

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(m.activities.listClaimedNodesActivity)
	_, err := env.ExecuteActivity(m.activities.listClaimedNodesActivity, ListClaimedNodesArgs{DataHall: "dh1"})
	if err == nil {
		t.Fatal("expected error for instance without a machine relation")
	}
	var applicationError *temporal.ApplicationError
	if !errors.As(err, &applicationError) || !applicationError.NonRetryable() {
		t.Fatalf("error = %v, want non-retryable application error", err)
	}
}

func TestDataHallsReturnsConfiguredLabels(t *testing.T) {
	m := &Module{activities: &activities{halls: []dataHallEntry{{cluster: "dh1"}, {cluster: "dh2"}}}}
	halls := m.DataHalls()
	if len(halls) != 2 || halls[0] != "dh1" || halls[1] != "dh2" {
		t.Fatalf("DataHalls = %v, want [dh1 dh2]", halls)
	}
}
