// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nico

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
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

func TestListAllInstancesPagesUntilShortPage(t *testing.T) {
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

	instances, err := listAllInstances(context.Background(), c, InstanceFilter{VPCID: "vpc-1"})
	if err != nil {
		t.Fatalf("listAllInstances returned error: %v", err)
	}
	if len(instances) != defaultPageSize+3 {
		t.Fatalf("len(instances) = %d, want %d", len(instances), defaultPageSize+3)
	}
	if instances[defaultPageSize].ID != "inst-2-0" {
		t.Fatalf("first second-page instance = %q, want inst-2-0", instances[defaultPageSize].ID)
	}
}

func TestListInstancesCtxRejectsUnknownStatusWithoutIO(t *testing.T) {
	failing := restClient(t, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("request sent for an invalid status")
		w.WriteHeader(http.StatusInternalServerError)
	})
	m := &Module{activities: &activities{halls: []dataHallEntry{{cluster: "dh1", client: failing}}}}
	_, err := m.ListInstancesCtx(context.Background(), "dh1", "ready")
	assertNonRetryableNICoError(t, err, `unknown instance status "ready"`)
}

func TestListInstancesCtxRoutesByDataHall(t *testing.T) {
	served := restClient(t, func(w http.ResponseWriter, r *http.Request) {
		wantQueryValues(t, r.URL.Query(), map[string]string{"status": InstanceStatusReady, "includeRelation": "Machine"})
		writeJSON(t, w, []*Instance{{ID: "inst-1", Machine: &Machine{SerialNumber: "S1"}}})
	})
	failing := restClient(t, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("wrong data hall received the request")
		w.WriteHeader(http.StatusInternalServerError)
	})
	m := &Module{activities: &activities{halls: []dataHallEntry{
		{cluster: "dh1", client: failing},
		{cluster: "dh2", client: served},
	}}}

	instances, err := m.ListInstancesCtx(context.Background(), "dh2", InstanceStatusReady)
	if err != nil {
		t.Fatalf("ListInstancesCtx returned error: %v", err)
	}
	if len(instances) != 1 || instances[0].ID != "inst-1" {
		t.Fatalf("instances = %+v, want inst-1 from dh2", instances)
	}
}

// statusFilteringInstancesModule serves instances like NICo does: honoring the
// status query parameter server-side without requiring a vpcId filter.
func statusFilteringInstancesModule(t *testing.T, instances []*Instance) *Module {
	t.Helper()
	c := restClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("vpcId") {
			t.Errorf("unexpected vpcId filter %q", r.URL.Query().Get("vpcId"))
		}
		wantQueryValues(t, r.URL.Query(), map[string]string{"includeRelation": "Machine"})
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
		{cluster: "dh1", client: c},
	}}}
}

func TestListInstancesCtxReturnsRawInstances(t *testing.T) {
	m := statusFilteringInstancesModule(t, []*Instance{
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

func TestListInstancesCtxPassesStatusFilter(t *testing.T) {
	m := statusFilteringInstancesModule(t, []*Instance{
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

func TestListInstancesCtxRefusesUnknownAndEmptyHall(t *testing.T) {
	m := &Module{activities: &activities{halls: []dataHallEntry{{cluster: "dh1"}, {cluster: "dh2"}}}}
	_, err := m.ListInstancesCtx(context.Background(), "dh99", "")
	assertNonRetryableNICoError(t, err, `unknown data hall "dh99"`)
	_, err = m.ListInstancesCtx(context.Background(), "", "")
	assertNonRetryableNICoError(t, err, "data_hall is required")
}
