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
	"strings"
	"testing"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
)

const operatingSystemsTestSiteID = "9b7f8f66-30f3-4f56-9f7e-2a4dc4b1c111"

func TestListOperatingSystemsQueryAndProjection(t *testing.T) {
	c := restClient(t, func(w http.ResponseWriter, r *http.Request) {
		wantQueryValues(t, r.URL.Query(), map[string]string{
			"type":       "Image",
			"siteId":     operatingSystemsTestSiteID,
			"pageSize":   "100",
			"pageNumber": "1",
		})
		writeJSON(t, w, []map[string]any{{
			"id":            "os-1",
			"name":          "screening",
			"type":          "Image",
			"imageUrl":      "https://images.example.com/screening.img",
			"imageSha":      "abc123",
			"rootFsLabel":   "cloudimg-rootfs",
			"userData":      "#cloud-config\nusers: []\n",
			"allowOverride": true,
			"isActive":      true,
			"status":        "Ready",
			"siteAssociations": []map[string]any{
				{"status": "Error", "site": map[string]any{"id": "other-site"}},
				{"status": "Synced", "site": map[string]any{"id": operatingSystemsTestSiteID}},
			},
		}})
	})

	systems, err := c.ListOperatingSystemsOfType(context.Background(), OperatingSystemTypeImage, operatingSystemsTestSiteID)
	if err != nil {
		t.Fatalf("ListOperatingSystems returned error: %v", err)
	}
	if len(systems) != 1 {
		t.Fatalf("len(systems) = %d, want 1", len(systems))
	}
	definition := systems[0]
	if definition.ID != "os-1" || definition.Name != "screening" || definition.ImageSha != "abc123" {
		t.Fatalf("unexpected identifiers: %+v", definition)
	}
	if definition.Type != "Image" || definition.ImageURL != "https://images.example.com/screening.img" {
		t.Fatalf("projection dropped image fields: %+v", definition)
	}
	if !definition.IsActive || !definition.AllowOverride || definition.Status != "Ready" || definition.RootFsLabel != "cloudimg-rootfs" {
		t.Fatalf("projection dropped fields: %+v", definition)
	}
	if definition.UserData != "#cloud-config\nusers: []\n" {
		t.Fatalf("UserData = %q, want the response body verbatim", definition.UserData)
	}
	if definition.SiteSyncStatus != "Synced" {
		t.Fatalf("SiteSyncStatus = %q, want Synced (the queried site's association)", definition.SiteSyncStatus)
	}
	if len(definition.SiteAssociations) != 2 {
		t.Fatalf("len(SiteAssociations) = %d, want 2", len(definition.SiteAssociations))
	}
	if definition.SiteAssociations[0].SiteID != "other-site" || definition.SiteAssociations[0].Status != "Error" {
		t.Fatalf("unexpected first association: %+v", definition.SiteAssociations[0])
	}
	if definition.SiteAssociations[1].SiteID != operatingSystemsTestSiteID || definition.SiteAssociations[1].Status != "Synced" {
		t.Fatalf("unexpected second association: %+v", definition.SiteAssociations[1])
	}
}

func TestListOperatingSystemsSyncStatusRequiresProvenance(t *testing.T) {
	c := restClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, []map[string]any{{
			"id":   "os-1",
			"name": "screening",
			"siteAssociations": []map[string]any{
				{"status": "Synced", "site": map[string]any{"id": "site-a"}},
				{"status": "Error", "site": map[string]any{"id": "site-b"}},
			},
		}})
	})

	systems, err := c.ListOperatingSystemsOfType(context.Background(), OperatingSystemTypeImage, operatingSystemsTestSiteID)
	if err != nil {
		t.Fatalf("ListOperatingSystems returned error: %v", err)
	}
	if got := systems[0].SiteSyncStatus; got != "" {
		t.Fatalf("SiteSyncStatus = %q, want empty when no association matches the queried site", got)
	}
	if len(systems[0].SiteAssociations) != 2 {
		t.Fatalf("len(SiteAssociations) = %d, want 2", len(systems[0].SiteAssociations))
	}
}

func TestListOperatingSystemsPaginates(t *testing.T) {
	fullPage := make([]map[string]any, defaultPageSize)
	for i := range fullPage {
		fullPage[i] = map[string]any{"id": fmt.Sprintf("os-%d", i), "name": "screening"}
	}
	c := restClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("pageNumber") {
		case "1":
			writeJSON(t, w, fullPage)
		case "2":
			writeJSON(t, w, []map[string]any{{"id": "os-last", "name": "screening"}})
		default:
			t.Errorf("unexpected pageNumber %q", r.URL.Query().Get("pageNumber"))
			w.WriteHeader(http.StatusBadRequest)
		}
	})

	systems, err := c.ListOperatingSystemsOfType(context.Background(), OperatingSystemTypeImage, "")
	if err != nil {
		t.Fatalf("ListOperatingSystems returned error: %v", err)
	}
	if len(systems) != defaultPageSize+1 {
		t.Fatalf("len(systems) = %d, want %d", len(systems), defaultPageSize+1)
	}
	if systems[defaultPageSize].ID != "os-last" {
		t.Fatalf("last id = %q, want os-last", systems[defaultPageSize].ID)
	}
}

func TestListOperatingSystemsSoleAssociationStandsForQueriedSite(t *testing.T) {
	c := restClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, []map[string]any{{
			"id":   "os-1",
			"name": "screening",
			"siteAssociations": []map[string]any{
				{"status": "Syncing", "site": map[string]any{"id": "site-with-other-id"}},
			},
		}})
	})

	systems, err := c.ListOperatingSystemsOfType(context.Background(), OperatingSystemTypeImage, operatingSystemsTestSiteID)
	if err != nil {
		t.Fatalf("ListOperatingSystems returned error: %v", err)
	}
	if got := systems[0].SiteSyncStatus; got != "Syncing" {
		t.Fatalf("SiteSyncStatus = %q, want Syncing from the sole association", got)
	}
}

func TestListOperatingSystemsOmitsSiteIDWhenUnsupplied(t *testing.T) {
	c := restClient(t, func(w http.ResponseWriter, r *http.Request) {
		if _, ok := r.URL.Query()["siteId"]; ok {
			t.Errorf("siteId = %q, want the parameter absent when no site is supplied", r.URL.Query().Get("siteId"))
		}
		writeJSON(t, w, []map[string]any{{"id": "os-1", "name": "screening"}})
	})

	systems, err := c.ListOperatingSystemsOfType(context.Background(), OperatingSystemTypeImage, "")
	if err != nil {
		t.Fatalf("ListOperatingSystems returned error: %v", err)
	}
	if len(systems) != 1 {
		t.Fatalf("len(systems) = %d, want 1", len(systems))
	}
}

func TestListOperatingSystemsStopsAtPageCap(t *testing.T) {
	fullPage := make([]map[string]any, defaultPageSize)
	for i := range fullPage {
		fullPage[i] = map[string]any{"id": fmt.Sprintf("os-%d", i), "name": "screening"}
	}
	requests := 0
	c := restClient(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		writeJSON(t, w, fullPage)
	})

	_, err := c.ListOperatingSystemsOfType(context.Background(), OperatingSystemTypeImage, "")
	if err == nil || !strings.Contains(err.Error(), "did not terminate") {
		t.Fatalf("err = %v, want page-cap termination error", err)
	}
	if requests != 100 {
		t.Fatalf("requests = %d, want exactly the page cap", requests)
	}
}

func TestListOperatingSystemsActivityUnknownHall(t *testing.T) {
	a := twoHallActivities()

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(a.listOperatingSystemsActivity)
	_, err := env.ExecuteActivity(a.listOperatingSystemsActivity, ListOperatingSystemsArgs{DataHall: "dh99"})
	if err == nil || !strings.Contains(err.Error(), "dh1, dh2") {
		t.Fatalf("err = %v, want unknown-hall error listing configured halls", err)
	}
}

func TestListOperatingSystemsActivityAmbiguousRouteRefused(t *testing.T) {
	a := twoHallActivities()

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(a.listOperatingSystemsActivity)
	_, err := env.ExecuteActivity(a.listOperatingSystemsActivity, ListOperatingSystemsArgs{})
	if err == nil || !strings.Contains(err.Error(), "data_hall is required") {
		t.Fatalf("err = %v, want route refusal when several halls are configured and none is named", err)
	}
}

func TestListOperatingSystemsActivityForbiddenIsNonRetryable(t *testing.T) {
	forbidden := restClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	})
	a := &activities{halls: []dataHallEntry{{cluster: "dh1", client: forbidden}}}

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(a.listOperatingSystemsActivity)
	_, err := env.ExecuteActivity(a.listOperatingSystemsActivity, ListOperatingSystemsArgs{DataHall: "dh1"})
	if err == nil {
		t.Fatal("expected error on 403")
	}
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) || !appErr.NonRetryable() {
		t.Fatalf("err = %v, want a non-retryable classification for 403", err)
	}
}

func TestListOperatingSystemsActivitySingleHall(t *testing.T) {
	c := restClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, []map[string]any{{"id": "os-1", "name": "screening"}})
	})
	a := &activities{halls: []dataHallEntry{{cluster: "dh1", client: c}}}

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(a.listOperatingSystemsActivity)
	encoded, err := env.ExecuteActivity(a.listOperatingSystemsActivity, ListOperatingSystemsArgs{DataHall: "dh1"})
	if err != nil {
		t.Fatalf("ExecuteActivity returned error: %v", err)
	}
	var result ListOperatingSystemsResult
	if err := encoded.Get(&result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if !result.Success || result.Cluster != "dh1" || result.Count != 1 {
		t.Fatalf("unexpected result: %+v", result)
	}
	if result.OperatingSystems[0].DataHall != "dh1" {
		t.Fatalf("DataHall = %q, want dh1", result.OperatingSystems[0].DataHall)
	}
}

// TestListOperatingSystemsActivityType pins the type contract: empty keeps the
// Image default the Starlark binding was written with, iPXE is forwarded, and
// anything else is refused before NICo is asked.
func TestListOperatingSystemsActivityType(t *testing.T) {
	for name, tc := range map[string]struct {
		osType    OperatingSystemType
		wantQuery OperatingSystemType
		wantErr   string
	}{
		"empty sends no type filter":  {osType: ""},
		"ipxe is forwarded":           {osType: OperatingSystemTypeIPXE, wantQuery: OperatingSystemTypeIPXE},
		"templated ipxe is forwarded": {osType: OperatingSystemTypeTemplatedIPXE, wantQuery: OperatingSystemTypeTemplatedIPXE},
		"unknown is refused":          {osType: "Disk", wantErr: "must be empty, Image, iPXE or TemplatedIpxe"},
	} {
		t.Run(name, func(t *testing.T) {
			served := false
			c := restClient(t, func(w http.ResponseWriter, r *http.Request) {
				served = true
				if tc.wantQuery == "" {
					if r.URL.Query().Has("type") {
						t.Errorf("type must be omitted when no filter is asked for, got %q", r.URL.Query().Get("type"))
					}
				} else {
					wantQueryValues(t, r.URL.Query(), map[string]string{"type": string(tc.wantQuery)})
				}
				writeJSON(t, w, []map[string]any{})
			})
			a := &activities{halls: []dataHallEntry{{cluster: "dh1", client: c}}}

			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestActivityEnvironment()
			env.RegisterActivity(a.listOperatingSystemsActivity)
			_, err := env.ExecuteActivity(a.listOperatingSystemsActivity, ListOperatingSystemsArgs{DataHall: "dh1", Type: tc.osType})
			if tc.wantErr != "" {
				wantNonRetryable(t, err)
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				if served {
					t.Fatal("an unknown type must be refused before NICo is asked")
				}
				return
			}
			if err != nil {
				t.Fatalf("ExecuteActivity returned error: %v", err)
			}
			if !served {
				t.Fatal("the listing was never requested")
			}
		})
	}
}

func TestListOperatingSystemsOfTypeSendsTypeAndOmitsSiteID(t *testing.T) {
	c := restClient(t, func(w http.ResponseWriter, r *http.Request) {
		wantQueryValues(t, r.URL.Query(), map[string]string{
			"type":       "iPXE",
			"pageSize":   "100",
			"pageNumber": "1",
		})
		if r.URL.Query().Has("siteId") {
			t.Errorf("siteId must be omitted when not supplied, got %q", r.URL.Query().Get("siteId"))
		}
		writeJSON(t, w, []map[string]any{{
			"id": "os-1", "name": "maestro-screening-3fa85f64", "type": "iPXE", "isActive": true, "status": "Ready",
		}})
	})
	systems, err := c.ListOperatingSystemsOfType(context.Background(), OperatingSystemTypeIPXE, "")
	if err != nil {
		t.Fatalf("ListOperatingSystemsOfType returned error: %v", err)
	}
	if len(systems) != 1 || systems[0].Type != "iPXE" || systems[0].SiteSyncStatus != "" {
		t.Fatalf("projection = %+v, want the iPXE definition with no site status", systems)
	}
}
