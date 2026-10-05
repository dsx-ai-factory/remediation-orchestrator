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
	"fmt"
	"net/http"
	"strings"
	"testing"
)

const (
	testTenantOperationsSiteID = "72771e6a-6f5e-4de4-a5b9-1266c4197811"
	testTenantOperationsVPCID  = "110725e4-687a-5e32-a547-1be03df6b95b"
)

func TestTenantOperationsVPCIDGoldenValue(t *testing.T) {
	const (
		siteID = "72771e6a-6f5e-4de4-a5b9-1266c4197811"
		// Keep this literal so the test detects changes that would orphan an existing VPC.
		want = "110725e4-687a-5e32-a547-1be03df6b95b"
	)
	first, err := deriveTenantOperationsVPCID(siteID)
	if err != nil {
		t.Fatalf("deriveTenantOperationsVPCID returned error: %v", err)
	}
	second, err := deriveTenantOperationsVPCID(strings.ToUpper(siteID))
	if err != nil {
		t.Fatalf("deriveTenantOperationsVPCID returned error for normalized site ID: %v", err)
	}
	if first != want || second != want {
		t.Fatalf("deriveTenantOperationsVPCID = (%q, %q), want %q", first, second, want)
	}
}

func TestDeriveTenantOperationsVPCIDRejectsInvalidSiteID(t *testing.T) {
	_, err := deriveTenantOperationsVPCID("site-1")
	if err == nil || !strings.Contains(err.Error(), "site_id") {
		t.Fatalf("deriveTenantOperationsVPCID error = %v, want site_id error", err)
	}
}

func TestDeriveTenantOperationsVPCIDIsDistinctPerDataHallSite(t *testing.T) {
	first, err := deriveTenantOperationsVPCID("72771e6a-6f5e-4de4-a5b9-1266c4197811")
	if err != nil {
		t.Fatalf("derive first datahall VPC ID: %v", err)
	}
	second, err := deriveTenantOperationsVPCID("33333333-3333-4333-8333-333333333333")
	if err != nil {
		t.Fatalf("derive second datahall VPC ID: %v", err)
	}
	if first == second {
		t.Fatalf("different datahall sites derived the same VPC ID %q", first)
	}
}

func TestValidateTenantOperationsVPC(t *testing.T) {
	vpc, err := validateTenantOperationsVPC(
		testTenantOperationsVPC("Ready"),
		testTenantOperationsVPCID,
		testTenantOperationsSiteID,
	)
	if err != nil {
		t.Fatalf("validateTenantOperationsVPC returned error: %v", err)
	}
	if vpc.ID != testTenantOperationsVPCID {
		t.Fatalf("VPC ID = %q, want %q", vpc.ID, testTenantOperationsVPCID)
	}
}

func TestValidateTenantOperationsVPCRejectsUnexpectedIdentity(t *testing.T) {
	tests := []struct {
		name      string
		vpc       *VPC
		wantError string
	}{
		{name: "empty response", wantError: "empty tenant-operations VPC"},
		{
			name:      "unexpected VPC ID",
			vpc:       &VPC{ID: "22222222-2222-4222-8222-222222222222", SiteID: testTenantOperationsSiteID},
			wantError: "want \"" + testTenantOperationsVPCID + "\"",
		},
		{
			name:      "unexpected site ID",
			vpc:       &VPC{ID: testTenantOperationsVPCID, SiteID: "33333333-3333-4333-8333-333333333333"},
			wantError: "want \"" + testTenantOperationsSiteID + "\"",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := validateTenantOperationsVPC(tt.vpc, testTenantOperationsVPCID, testTenantOperationsSiteID)
			if err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("validateTenantOperationsVPC error = %v, want %q", err, tt.wantError)
			}
		})
	}
}

func TestEnsureTenantOperationsVPCReusesExistingVPC(t *testing.T) {
	nicoClient := restClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v2/org/test/nico/vpc/"+testTenantOperationsVPCID {
			t.Errorf("request = %s %s, want deterministic VPC GET", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		writeJSON(t, w, testTenantOperationsVPC("Ready"))
	})

	vpc, created, err := ensureTenantOperationsVPC(context.Background(), nicoClient, testTenantOperationsSiteID)
	if err != nil {
		t.Fatalf("ensureTenantOperationsVPC returned error: %v", err)
	}
	if created || vpc == nil || vpc.Status != "Ready" {
		t.Fatalf("ensureTenantOperationsVPC = (%#v, %t), want reused Ready VPC", vpc, created)
	}
}

func TestEnsureTenantOperationsVPCReconcilesCreateConflict(t *testing.T) {
	requests := 0
	nicoClient := restClient(t, func(w http.ResponseWriter, _ *http.Request) {
		requests++
		switch requests {
		case 1:
			w.WriteHeader(http.StatusNotFound)
		case 2:
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"message":"VPC already exists"}`)
		case 3:
			writeJSON(t, w, testTenantOperationsVPC("Pending"))
		default:
			t.Errorf("unexpected request %d", requests)
			w.WriteHeader(http.StatusBadRequest)
		}
	})

	vpc, created, err := ensureTenantOperationsVPC(context.Background(), nicoClient, testTenantOperationsSiteID)
	if err != nil {
		t.Fatalf("ensureTenantOperationsVPC returned error: %v", err)
	}
	if created || vpc == nil || vpc.Status != "Pending" || requests != 3 {
		t.Fatalf("ensureTenantOperationsVPC = (%#v, %t) after %d requests, want reconciled Pending VPC", vpc, created, requests)
	}
}

func testTenantOperationsVPC(status string) *VPC {
	return &VPC{
		ID:     testTenantOperationsVPCID,
		Name:   tenantOperationsVPCName,
		SiteID: testTenantOperationsSiteID,
		Status: status,
		Labels: tenantOperationsVPCLabels(),
	}
}
