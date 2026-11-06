// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ocicompute

import (
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
)

func firmwareBundleFixture() (core.FirmwareBundle, *OciFirmwareBundle) {
	created := common.SDKTime{Time: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	updated := common.SDKTime{Time: created.Add(time.Hour)}
	return core.FirmwareBundle{
		Id: ptr("bundle-1"), DisplayName: ptr("Test bundle"), Description: ptr("Pinned versions"),
		CompartmentId: ptr("compartment-1"), TimeCreated: &created, TimeUpdated: &updated,
		LifecycleState: core.FirmwareBundleLifecycleStateActive,
		Platforms: []core.PlatformVersions{{Platform: ptr("generic-platform"), Versions: []core.ComponentVersion{{
			ComponentType: ptr("controller"), Version: []string{"1.0", "1.1"},
		}}}},
	}, &OciFirmwareBundle{
		ID: "bundle-1", DisplayName: "Test bundle", Description: "Pinned versions", CompartmentID: "compartment-1",
		TimeCreated: created.String(), TimeUpdated: updated.String(), LifecycleState: "ACTIVE",
		Platforms: []OciFirmwareBundlePlatform{{Platform: "generic-platform", Versions: []OciFirmwareComponentVersion{{
			ComponentType: "controller", Versions: []string{"1.0", "1.1"},
		}}}},
	}
}

func TestListFirmwareBundlesActivity(t *testing.T) {
	bundle, wantBundle := firmwareBundleFixture()
	summary := core.FirmwareBundleSummary{
		Id: bundle.Id, DisplayName: bundle.DisplayName, Description: bundle.Description,
		CompartmentId: bundle.CompartmentId, TimeCreated: bundle.TimeCreated, TimeUpdated: bundle.TimeUpdated,
		LifecycleState: bundle.LifecycleState, Platforms: bundle.Platforms,
	}
	first := core.ListFirmwareBundlesResponse{
		FirmwareBundlesCollection: core.FirmwareBundlesCollection{Items: []core.FirmwareBundleSummary{summary}},
		OpcNextPage:               ptr("page-2"),
	}
	tests := []struct {
		name      string
		args      listFirmwareBundlesArgs
		responses []core.ListFirmwareBundlesResponse
		errors    []error
		want      []*OciFirmwareBundle
		wantCalls int
		wantErr   string
	}{
		{
			name:      "pagination preserves filters and maps populated and sparse bundles",
			args:      listFirmwareBundlesArgs{Platform: "generic-platform", CompartmentOCID: "compartment-1", IsDefaultBundle: true, LifecycleState: "ACTIVE"},
			responses: []core.ListFirmwareBundlesResponse{first, {FirmwareBundlesCollection: core.FirmwareBundlesCollection{Items: []core.FirmwareBundleSummary{{}}}}},
			want:      []*OciFirmwareBundle{wantBundle, {}}, wantCalls: 2,
		},
		{name: "empty unfiltered result", responses: []core.ListFirmwareBundlesResponse{{}}, wantCalls: 1},
		{name: "first page error", errors: []error{errors.New("list unavailable")}, wantCalls: 1, wantErr: "list unavailable"},
		{name: "later page error discards partial result", responses: []core.ListFirmwareBundlesResponse{first}, errors: []error{nil, errors.New("page unavailable")}, wantCalls: 2, wantErr: "page unavailable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestActivityEnvironment()
			mock := &mockComputeClient{listFirmwareBundlesResponses: tt.responses, listFirmwareBundlesErrors: tt.errors}
			a := newActivity(mock)
			env.RegisterActivity(a.listFirmwareBundlesActivity)
			encoded, err := env.ExecuteActivity(a.listFirmwareBundlesActivity, tt.args)
			if len(mock.listFirmwareBundlesRequests) != tt.wantCalls {
				t.Fatalf("ListFirmwareBundles calls = %d, want %d", len(mock.listFirmwareBundlesRequests), tt.wantCalls)
			}
			for i, req := range mock.listFirmwareBundlesRequests {
				if req.Platform == nil || *req.Platform != tt.args.Platform || req.CompartmentId == nil || *req.CompartmentId != tt.args.CompartmentOCID {
					t.Errorf("request filters = %+v, want %+v", req, tt.args)
				}
				if tt.args.IsDefaultBundle {
					if req.IsDefaultBundle == nil || !*req.IsDefaultBundle {
						t.Error("default-bundle filter missing")
					}
				} else if req.IsDefaultBundle != nil {
					t.Error("unspecified default-bundle filter was sent")
				}
				if tt.args.LifecycleState != "" {
					if req.LifecycleState == nil || *req.LifecycleState != tt.args.LifecycleState {
						t.Error("lifecycle filter missing")
					}
				} else if req.LifecycleState != nil {
					t.Error("unspecified lifecycle filter was sent")
				}
				if req.OpcRequestId == nil || *req.OpcRequestId == "" {
					t.Error("request ID missing")
				}
				if i == 0 && req.Page != nil {
					t.Error("first request has a page token")
				}
				if i > 0 && (req.Page == nil || *req.Page != "page-2") {
					t.Error("next-page token was not forwarded")
				}
			}
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var result listFirmwareBundlesResult
			if err := encoded.Get(&result); err != nil {
				t.Fatal(err)
			}
			if len(tt.want) == 0 {
				if len(result.FirmwareBundles) != 0 {
					t.Errorf("bundles = %+v, want empty result", result.FirmwareBundles)
				}
			} else if !reflect.DeepEqual(result.FirmwareBundles, tt.want) {
				t.Errorf("bundles = %+v, want %+v", result.FirmwareBundles, tt.want)
			}
		})
	}
}

func TestGetFirmwareBundleActivity(t *testing.T) {
	bundle, wantBundle := firmwareBundleFixture()
	tests := []struct {
		name   string
		bundle core.FirmwareBundle
		err    error
		want   *OciFirmwareBundle
	}{
		{name: "populated bundle", bundle: bundle, want: wantBundle},
		{name: "sparse platform versions", bundle: core.FirmwareBundle{Platforms: []core.PlatformVersions{{Versions: []core.ComponentVersion{{Version: []string{"1.0"}}}}}}, want: &OciFirmwareBundle{Platforms: []OciFirmwareBundlePlatform{{Versions: []OciFirmwareComponentVersion{{Versions: []string{"1.0"}}}}}}},
		{name: "service failure", err: errors.New("bundle unavailable")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestActivityEnvironment()
			mock := &mockComputeClient{getFirmwareBundleResponse: core.GetFirmwareBundleResponse{FirmwareBundle: tt.bundle}, getFirmwareBundleError: tt.err}
			a := newActivity(mock)
			env.RegisterActivity(a.getFirmwareBundleActivity)
			encoded, err := env.ExecuteActivity(a.getFirmwareBundleActivity, getFirmwareBundleArgs{FirmwareBundleOCID: "bundle-1"})
			if len(mock.getFirmwareBundleRequests) != 1 {
				t.Fatalf("GetFirmwareBundle calls = %d, want 1", len(mock.getFirmwareBundleRequests))
			}
			req := mock.getFirmwareBundleRequests[0]
			if req.FirmwareBundleId == nil || *req.FirmwareBundleId != "bundle-1" || req.OpcRequestId == nil || *req.OpcRequestId == "" {
				t.Errorf("unexpected request: %+v", req)
			}
			if tt.err != nil {
				if err == nil || !strings.Contains(err.Error(), tt.err.Error()) {
					t.Fatalf("error = %v, want %v", err, tt.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var result getFirmwareBundleResult
			if err := encoded.Get(&result); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(result.FirmwareBundle, tt.want) {
				t.Errorf("bundle = %+v, want %+v", result.FirmwareBundle, tt.want)
			}
		})
	}
}

func TestUpdateDesiredFirmwareBundleOnFabricActivity(t *testing.T) {
	tests := []struct {
		name          string
		level         string
		err           error
		wantLevel     core.MemoryFabricPreferencesDescriptorFabricRecycleLevelEnum
		wantCalls     int
		wantChanged   bool
		wantErr       string
		wantErrorType string
	}{
		{name: "default full recycle", wantLevel: core.MemoryFabricPreferencesDescriptorFabricRecycleLevelFullRecycle, wantCalls: 1, wantChanged: true},
		{name: "explicit full recycle", level: "FULL_RECYCLE", wantLevel: core.MemoryFabricPreferencesDescriptorFabricRecycleLevelFullRecycle, wantCalls: 1, wantChanged: true},
		{name: "skip recycle", level: "SKIP_RECYCLE", wantLevel: core.MemoryFabricPreferencesDescriptorFabricRecycleLevelSkipRecycle, wantCalls: 1, wantChanged: true},
		{name: "opportunistic recycle", level: "OPPORTUNISTIC_FULL_RECYCLE", wantLevel: core.MemoryFabricPreferencesDescriptorFabricRecycleLevelOpportunisticFullRecycle, wantCalls: 1, wantChanged: true},
		{name: "invalid level prevents write", level: "unsupported", wantErr: "invalid fabric_recycle_level", wantErrorType: "invalid_argument"},
		{name: "conflict is unchanged success", err: mockServiceError(http.StatusConflict, "Conflict"), wantLevel: core.MemoryFabricPreferencesDescriptorFabricRecycleLevelFullRecycle, wantCalls: 1},
		{name: "client fault is nonretryable", err: mockServiceError(http.StatusBadRequest, "InvalidParameter"), wantLevel: core.MemoryFabricPreferencesDescriptorFabricRecycleLevelFullRecycle, wantCalls: 1, wantErr: "InvalidParameter", wantErrorType: "oci_client_error"},
		{name: "server error stays retryable", err: mockServiceError(http.StatusServiceUnavailable, "ServiceUnavailable"), wantLevel: core.MemoryFabricPreferencesDescriptorFabricRecycleLevelFullRecycle, wantCalls: 1, wantErr: "ServiceUnavailable"},
		{name: "transport error stays retryable", err: errors.New("connection reset"), wantLevel: core.MemoryFabricPreferencesDescriptorFabricRecycleLevelFullRecycle, wantCalls: 1, wantErr: "connection reset"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestActivityEnvironment()
			mock := &mockComputeClient{updateGpuMemoryFabricError: tt.err}
			a := newActivity(mock)
			env.RegisterActivity(a.updateDesiredFirmwareBundleOnFabric)
			encoded, err := env.ExecuteActivity(a.updateDesiredFirmwareBundleOnFabric, updateDesiredFirmwareBundleOnFabricArgs{ComputeGpuMemoryFabricOCID: "fabric-1", CustomerDesiredFirmwareBundleID: "bundle-1", FabricRecycleLevel: tt.level})
			if len(mock.updateGpuMemoryFabricRequests) != tt.wantCalls {
				t.Fatalf("UpdateComputeGpuMemoryFabric calls = %d, want %d", len(mock.updateGpuMemoryFabricRequests), tt.wantCalls)
			}
			if tt.wantCalls > 0 {
				req := mock.updateGpuMemoryFabricRequests[0]
				if req.ComputeGpuMemoryFabricId == nil || *req.ComputeGpuMemoryFabricId != "fabric-1" || req.OpcRequestId == nil || *req.OpcRequestId == "" {
					t.Errorf("unexpected update request: %+v", req)
				}
				preferences := req.MemoryFabricPreferences
				if preferences == nil || preferences.CustomerDesiredFirmwareBundleId == nil || *preferences.CustomerDesiredFirmwareBundleId != "bundle-1" || preferences.FabricRecycleLevel != tt.wantLevel {
					t.Errorf("preferences = %+v, want bundle-1 with %q", preferences, tt.wantLevel)
				}
			}
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want %q", err, tt.wantErr)
				}
				var appErr *temporal.ApplicationError
				if !errors.As(err, &appErr) {
					t.Fatalf("expected application error, got %v", err)
				}
				if appErr.NonRetryable() != (tt.wantErrorType != "") {
					t.Errorf("NonRetryable = %v, want %v", appErr.NonRetryable(), tt.wantErrorType != "")
				}
				if tt.wantErrorType != "" && appErr.Type() != tt.wantErrorType {
					t.Errorf("error type = %q, want %q", appErr.Type(), tt.wantErrorType)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var result updateDesiredFirmwareBundleOnFabricResult
			if err := encoded.Get(&result); err != nil {
				t.Fatal(err)
			}
			if result.Changed != tt.wantChanged || result.Message == "" {
				t.Errorf("result = %+v, want changed=%v and a nonempty message", result, tt.wantChanged)
			}
		})
	}
}
