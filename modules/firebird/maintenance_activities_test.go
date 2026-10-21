// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package firebird

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	v1 "github.com/firebird-dc/firebird-proto-contracts/gen/go"
	"google.golang.org/grpc"
)

type maintenancePageService struct {
	maintenanceService
	request *v1.ListMaintenanceEventsRequest
}

func (f *maintenancePageService) ListMaintenanceEvents(_ context.Context, request *v1.ListMaintenanceEventsRequest, _ ...grpc.CallOption) (*v1.ListMaintenanceEventsResponse, error) {
	f.request = request
	return &v1.ListMaintenanceEventsResponse{
		Items:         []*v1.MaintenanceEvent{{Id: "maintenance.requested", BmId: "bm.1", Status: v1.MaintenanceEventStatusEnum_REQUESTED}},
		NextPageToken: "next",
	}, nil
}

func TestListOpenMaintenanceEventsPage(t *testing.T) {
	t.Parallel()
	service := &maintenancePageService{}
	a := newActivities(&staticClientAcquirer{client: &client{maintenance: service, requestTimeout: time.Second}})
	result, err := a.listOpenMaintenanceEventsPage(context.Background(), ModuleConfig{}, maintenanceEventsPageArgs{PageToken: "previous"})
	if err != nil {
		t.Fatal(err)
	}
	if service.request.GetStatus() != v1.MaintenanceEventListStatusFilterEnum_OPEN || service.request.GetPageSize() != pageSize || service.request.GetPageToken() != "previous" {
		t.Fatalf("unexpected request: %v", service.request)
	}
	if result.NextPageToken != "next" || len(result.Events) != 1 || result.Events[0].Status != "REQUESTED" {
		t.Fatalf("unexpected page: %+v", result)
	}
}

func TestGetMaintenanceBMsDoesNotReturnUnrelatedInventory(t *testing.T) {
	t.Parallel()
	service := &fakeBMService{}
	for start := 0; start < 4096; start += pageSize {
		page := &v1.ListBMsResponse{}
		for index := start; index < min(start+pageSize, 4096); index++ {
			page.Items = append(page.Items, &v1.BM{Id: fmt.Sprintf("bm.%d", index), Name: strings.Repeat("n", 100)})
		}
		if start+pageSize < 4096 {
			page.NextPageToken = fmt.Sprint(start + pageSize)
		}
		service.tenantListResponses = append(service.tenantListResponses, page)
	}
	a := newActivities(&staticClientAcquirer{client: &client{bms: service, requestTimeout: time.Second}})
	result, err := a.getMaintenanceBMs(context.Background(), ModuleConfig{}, maintenanceBMsArgs{BMIDs: []string{"bm.4095", "bm.0", "bm.missing"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.BMs) != 2 || result.BMs[0].ID != "bm.4095" || result.BMs[1].ID != "bm.0" {
		t.Fatalf("unexpected selected inventory: %+v", result.BMs)
	}
	payload, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if len(payload) >= 4096 {
		t.Fatalf("activity returned %d bytes for two affected BMs", len(payload))
	}
}

func TestGetMaintenanceBMsBoundsInput(t *testing.T) {
	t.Parallel()
	a := newActivities(nil)
	result, err := a.getMaintenanceBMs(context.Background(), ModuleConfig{}, maintenanceBMsArgs{})
	if err != nil || len(result.BMs) != 0 {
		t.Fatalf("empty request = %+v, %v", result, err)
	}
	_, err = a.getMaintenanceBMs(context.Background(), ModuleConfig{}, maintenanceBMsArgs{BMIDs: make([]string, pageSize+1)})
	if err == nil {
		t.Fatal("oversized request was accepted")
	}
}
