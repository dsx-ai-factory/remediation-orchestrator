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
	"fmt"

	v1 "github.com/firebird-dc/firebird-proto-contracts/gen/go"
	"google.golang.org/protobuf/proto"
)

type maintenanceEventsPageArgs struct {
	PageToken string
}

type maintenanceEventsPageResult struct {
	Events        []*MaintenanceEvent
	NextPageToken string
}

type maintenanceBMsArgs struct {
	BMIDs []string
}

// Keep each activity result proportional to a page of maintenance, rather than
// returning the entire tenant inventory through Temporal history.
func (a *activities) listOpenMaintenanceEventsPage(ctx context.Context, cfg ModuleConfig, args maintenanceEventsPageArgs) (*maintenanceEventsPageResult, error) {
	lease, err := a.client(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer lease.releaseOnce()
	client := lease.client
	request := &v1.ListMaintenanceEventsRequest{
		PageSize: proto.Int32(pageSize),
		Status:   v1.MaintenanceEventListStatusFilterEnum_OPEN.Enum(),
	}
	if args.PageToken != "" {
		request.PageToken = proto.String(args.PageToken)
	}
	callCtx, cancel := context.WithTimeout(ctx, client.requestTimeout)
	defer cancel()
	response, err := client.maintenance.ListMaintenanceEvents(callCtx, request)
	if err != nil {
		return nil, fmt.Errorf("list open Firebird maintenance events: %w", err)
	}
	result := &maintenanceEventsPageResult{NextPageToken: response.GetNextPageToken()}
	for _, event := range response.GetItems() {
		result.Events = append(result.Events, maintenanceEventFromProto(event))
	}
	return result, nil
}

func (a *activities) getMaintenanceBMs(ctx context.Context, cfg ModuleConfig, args maintenanceBMsArgs) (*listBMsResult, error) {
	if len(args.BMIDs) > pageSize {
		return nil, fmt.Errorf("get Firebird maintenance BMs: at most %d IDs allowed", pageSize)
	}
	result := &listBMsResult{}
	if len(args.BMIDs) == 0 {
		return result, nil
	}
	lease, err := a.client(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer lease.releaseOnce()
	items, err := a.listTenantBMProtos(ctx, lease.client)
	if err != nil {
		return nil, err
	}
	wanted := make(map[string]*BM, len(args.BMIDs))
	for _, id := range args.BMIDs {
		wanted[id] = nil
	}
	for _, bm := range items {
		if _, ok := wanted[bm.GetId()]; ok {
			wanted[bm.GetId()] = bmFromProto(bm)
		}
	}
	for _, id := range args.BMIDs {
		if bm := wanted[id]; bm != nil {
			result.BMs = append(result.BMs, bm)
		}
	}
	return result, nil
}
