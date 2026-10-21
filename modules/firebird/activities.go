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
	"strings"
	"time"

	v1 "github.com/firebird-dc/firebird-proto-contracts/gen/go"
	"go.temporal.io/sdk/activity"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const pageSize = 100

type clientAcquirer interface {
	acquire(context.Context, ModuleConfig) (*clientLease, error)
}

type activities struct {
	clients   clientAcquirer
	now       func() time.Time
	sleep     func(context.Context, time.Duration) error
	heartbeat func(context.Context, ...any)
}

func newActivities(clients clientAcquirer) *activities {
	return &activities{
		clients:   clients,
		now:       time.Now,
		sleep:     sleepContext,
		heartbeat: activity.RecordHeartbeat,
	}
}

type projectArgs struct {
	Project string
}

type listBMsResult struct {
	BMs []*BM
}

type getBMArgs struct {
	BM      string
	Project string
}

type getBMResult struct {
	BM *BM
}

type powerBMArgs struct {
	BM      string
	Project string
	Action  string
}

type operationArgs struct {
	OperationID string
}

type operationResult struct {
	Operation *Operation
}

type waitOperationArgs struct {
	OperationID string
	Timeout     string
}

type listMaintenanceEventsArgs struct {
	Status       string
	BM           string
	Project      string
	UpdatedSince string
}

type listMaintenanceEventsResult struct {
	Events []*MaintenanceEvent
}

type maintenanceEventArgs struct {
	EventID string
}

type maintenanceEventResult struct {
	Event *MaintenanceEvent
}

type createMaintenanceEventArgs struct {
	BM       string
	Project  string
	Severity string
	Code     string
	Comment  string
}

func (a *activities) client(ctx context.Context, cfg ModuleConfig) (*clientLease, error) {
	return a.clients.acquire(ctx, cfg.WithDefaults())
}

func (a *activities) listBMs(ctx context.Context, cfg ModuleConfig, args projectArgs) (*listBMsResult, error) {
	lease, err := a.client(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer lease.releaseOnce()
	client := lease.client
	projectID, err := a.resolveProject(ctx, client, cfg, args.Project)
	if err != nil {
		return nil, err
	}
	items, err := a.listProjectBMs(ctx, client, projectID)
	if err != nil {
		return nil, err
	}
	return &listBMsResult{BMs: convertBMs(items)}, nil
}

func (a *activities) listTenantBMs(ctx context.Context, cfg ModuleConfig, _ struct{}) (*listBMsResult, error) {
	lease, err := a.client(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer lease.releaseOnce()
	client := lease.client
	items, err := a.listTenantBMProtos(ctx, client)
	if err != nil {
		return nil, err
	}
	return &listBMsResult{BMs: convertBMs(items)}, nil
}

func (a *activities) getBM(ctx context.Context, cfg ModuleConfig, args getBMArgs) (*getBMResult, error) {
	lease, err := a.client(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer lease.releaseOnce()
	client := lease.client
	projectID, bmID, err := a.resolveBM(ctx, client, cfg, args.Project, args.BM)
	if err != nil {
		return nil, err
	}
	bm, err := a.getBMByID(ctx, client, projectID, bmID)
	if err != nil {
		return nil, err
	}
	return &getBMResult{BM: bmFromProto(bm)}, nil
}

func (a *activities) powerBM(ctx context.Context, cfg ModuleConfig, args powerBMArgs) (*operationResult, error) {
	lease, err := a.client(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer lease.releaseOnce()
	client := lease.client
	projectID, bmID, err := a.resolveBM(ctx, client, cfg, args.Project, args.BM)
	if err != nil {
		return nil, err
	}
	bm, err := a.getBMByID(ctx, client, projectID, bmID)
	if err != nil {
		return nil, err
	}
	request := &v1.PowerControlBMRequest{ProjectId: projectID, BmId: bmID}
	var powerControl func(context.Context) (*v1.OperationResponse, error)
	switch args.Action {
	case "power_on":
		if bm.GetPowerState() == v1.BMPowerStatus_ON {
			return nil, fmt.Errorf("Firebird BM %q is already powered on", args.BM)
		}
		powerControl = func(callCtx context.Context) (*v1.OperationResponse, error) {
			return client.bms.PowerOnBM(callCtx, request)
		}
	case "power_off":
		if bm.GetPowerState() == v1.BMPowerStatus_OFF {
			return nil, fmt.Errorf("Firebird BM %q is already powered off", args.BM)
		}
		powerControl = func(callCtx context.Context) (*v1.OperationResponse, error) {
			return client.bms.PowerOffBM(callCtx, request)
		}
	case "reboot":
		if bm.GetPowerState() == v1.BMPowerStatus_OFF {
			return nil, fmt.Errorf("cannot reboot Firebird BM %q while it is powered off", args.BM)
		}
		powerControl = func(callCtx context.Context) (*v1.OperationResponse, error) {
			return client.bms.RebootBM(callCtx, request)
		}
	default:
		return nil, fmt.Errorf("unsupported Firebird power action %q", args.Action)
	}

	callCtx, cancel := context.WithTimeout(ctx, client.requestTimeout)
	defer cancel()
	response, err := powerControl(callCtx)
	if err != nil {
		return nil, fmt.Errorf("%s Firebird BM %q: %w", args.Action, args.BM, err)
	}
	return &operationResult{Operation: operationFromProto(response.GetOperation())}, nil
}

func (a *activities) getOperation(ctx context.Context, cfg ModuleConfig, args operationArgs) (*operationResult, error) {
	lease, err := a.client(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer lease.releaseOnce()
	client := lease.client
	operation, err := a.getOperationProto(ctx, client, args.OperationID)
	if err != nil {
		return nil, err
	}
	return &operationResult{Operation: operationFromProto(operation)}, nil
}

func (a *activities) waitOperation(ctx context.Context, cfg ModuleConfig, args waitOperationArgs) (*operationResult, error) {
	lease, err := a.client(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer lease.releaseOnce()
	client := lease.client
	timeout := cfg.operationWaitTimeout()
	if args.Timeout != "" {
		timeout, err = positiveDuration("timeout", args.Timeout)
		if err != nil {
			return nil, err
		}
	}
	deadline := a.now().Add(timeout)
	consecutiveFailures := 0
	for {
		if !a.now().Before(deadline) {
			return nil, fmt.Errorf("timed out waiting for Firebird operation %q after %s; the operation may continue in Firebird", args.OperationID, timeout)
		}
		operation, pollErr := a.getOperationProto(ctx, client, args.OperationID)
		if pollErr != nil {
			if !isRetryable(status.Code(pollErr), true) {
				return nil, pollErr
			}
			consecutiveFailures++
			a.heartbeat(ctx, args.OperationID, "retryable_error", consecutiveFailures)
			if consecutiveFailures >= maxConsecutivePollFailures {
				return nil, fmt.Errorf("poll Firebird operation %q: stopped after %d consecutive retryable failures: %w", args.OperationID, consecutiveFailures, pollErr)
			}
		} else {
			consecutiveFailures = 0
			a.heartbeat(ctx, args.OperationID, operation.GetStatus().String())
			switch operation.GetStatus() {
			case v1.OperationStatus_COMPLETED:
				return &operationResult{Operation: operationFromProto(operation)}, nil
			case v1.OperationStatus_FAILED:
				domain := operationFromProto(operation)
				return nil, fmt.Errorf("Firebird operation %q failed (%s): %s", domain.ID, domain.ErrorCode, domain.ErrorMessage)
			}
		}
		delay := min(defaultOperationPollPeriod, deadline.Sub(a.now()))
		if err := a.sleep(ctx, delay); err != nil {
			return nil, err
		}
	}
}

func (a *activities) listMaintenanceEvents(ctx context.Context, cfg ModuleConfig, args listMaintenanceEventsArgs) (*listMaintenanceEventsResult, error) {
	lease, err := a.client(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer lease.releaseOnce()
	client := lease.client
	filter, err := maintenanceStatus(args.Status)
	if err != nil {
		return nil, err
	}
	updatedSince, err := parseUpdatedSince(args.UpdatedSince)
	if err != nil {
		return nil, err
	}
	var bmID *string
	if args.BM != "" {
		_, resolvedBMID, resolveErr := a.resolveBM(ctx, client, cfg, args.Project, args.BM)
		if resolveErr != nil {
			return nil, resolveErr
		}
		bmID = proto.String(resolvedBMID)
	}

	var events []*MaintenanceEvent
	seen := map[string]struct{}{}
	for token := ""; ; {
		request := &v1.ListMaintenanceEventsRequest{
			PageSize:     proto.Int32(pageSize),
			Status:       filter.Enum(),
			UpdatedSince: updatedSince,
			BmId:         bmID,
		}
		if token != "" {
			request.PageToken = proto.String(token)
		}
		callCtx, cancel := context.WithTimeout(ctx, client.requestTimeout)
		response, callErr := client.maintenance.ListMaintenanceEvents(callCtx, request)
		cancel()
		if callErr != nil {
			return nil, fmt.Errorf("list Firebird maintenance events: %w", callErr)
		}
		for _, event := range response.GetItems() {
			events = append(events, maintenanceEventFromProto(event))
		}
		next := response.GetNextPageToken()
		if next == "" {
			return &listMaintenanceEventsResult{Events: events}, nil
		}
		if _, repeated := seen[next]; repeated {
			return nil, fmt.Errorf("list Firebird maintenance events: repeated page token")
		}
		seen[next] = struct{}{}
		token = next
	}
}

func (a *activities) getMaintenanceEvent(ctx context.Context, cfg ModuleConfig, args maintenanceEventArgs) (*maintenanceEventResult, error) {
	lease, err := a.client(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer lease.releaseOnce()
	client := lease.client
	callCtx, cancel := context.WithTimeout(ctx, client.requestTimeout)
	defer cancel()
	response, err := client.maintenance.GetMaintenanceEvent(callCtx, &v1.GetMaintenanceEventRequest{EventId: args.EventID})
	if err != nil {
		return nil, fmt.Errorf("get Firebird maintenance event %q: %w", args.EventID, err)
	}
	return &maintenanceEventResult{Event: maintenanceEventFromProto(response.GetEvent())}, nil
}

func (a *activities) createMaintenanceEvent(ctx context.Context, cfg ModuleConfig, args createMaintenanceEventArgs) (*maintenanceEventResult, error) {
	if strings.TrimSpace(args.Code) == "" {
		return nil, fmt.Errorf("Firebird maintenance event code must not be empty")
	}
	lease, err := a.client(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer lease.releaseOnce()
	client := lease.client
	_, bmID, err := a.resolveBM(ctx, client, cfg, args.Project, args.BM)
	if err != nil {
		return nil, err
	}
	eventSeverity, err := severity(args.Severity)
	if err != nil {
		return nil, err
	}
	request := &v1.CreateMaintenanceEventForInstanceRequest{
		BmId:     bmID,
		Code:     proto.String(args.Code),
		Severity: eventSeverity,
	}
	if args.Comment != "" {
		request.Comment = proto.String(args.Comment)
	}
	callCtx, cancel := context.WithTimeout(ctx, client.requestTimeout)
	defer cancel()
	response, err := client.maintenance.CreateMaintenanceEventForInstance(callCtx, request)
	if err != nil {
		return nil, fmt.Errorf("create Firebird maintenance event for BM %q: %w", args.BM, err)
	}
	return &maintenanceEventResult{Event: maintenanceEventFromProto(response.GetEvent())}, nil
}

func (a *activities) ackMaintenanceEvent(ctx context.Context, cfg ModuleConfig, args maintenanceEventArgs) (*maintenanceEventResult, error) {
	lease, err := a.client(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer lease.releaseOnce()
	client := lease.client
	callCtx, cancel := context.WithTimeout(ctx, client.requestTimeout)
	defer cancel()
	response, err := client.maintenance.AckMaintenanceEvent(callCtx, &v1.AckMaintenanceEventRequest{EventId: args.EventID})
	if err != nil {
		return nil, fmt.Errorf("acknowledge Firebird maintenance event %q: %w", args.EventID, err)
	}
	return &maintenanceEventResult{Event: maintenanceEventFromProto(response.GetEvent())}, nil
}

func (a *activities) ackMaintenanceEventsForBM(ctx context.Context, cfg ModuleConfig, args getBMArgs) (*maintenanceEventResult, error) {
	lease, err := a.client(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer lease.releaseOnce()
	client := lease.client
	_, bmID, err := a.resolveBM(ctx, client, cfg, args.Project, args.BM)
	if err != nil {
		return nil, err
	}
	callCtx, cancel := context.WithTimeout(ctx, client.requestTimeout)
	defer cancel()
	response, err := client.maintenance.AckMaintenanceEventsForInstance(callCtx, &v1.AckMaintenanceEventsForInstanceRequest{BmId: bmID})
	if err != nil {
		return nil, fmt.Errorf("acknowledge Firebird maintenance events for BM %q: %w", args.BM, err)
	}
	return &maintenanceEventResult{Event: maintenanceEventFromProto(response.GetEvent())}, nil
}

func (a *activities) getOperationProto(ctx context.Context, client *client, operationID string) (*v1.Operation, error) {
	callCtx, cancel := context.WithTimeout(ctx, client.requestTimeout)
	defer cancel()
	response, err := client.operations.GetOperation(callCtx, &v1.GetOperationRequest{OperationId: operationID})
	if err != nil {
		return nil, fmt.Errorf("get Firebird operation %q: %w", operationID, err)
	}
	return response.GetOperation(), nil
}

func parseUpdatedSince(raw string) (*timestamppb.Timestamp, error) {
	if raw == "" {
		return nil, nil
	}
	value, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil, fmt.Errorf("`updated_since` must use RFC3339 format: %w", err)
	}
	return timestamppb.New(value), nil
}

func maintenanceStatus(raw string) (v1.MaintenanceEventListStatusFilterEnum_MaintenanceEventListStatusFilter, error) {
	switch strings.ToLower(raw) {
	case "", "all":
		return v1.MaintenanceEventListStatusFilterEnum_ALL, nil
	case "active":
		return v1.MaintenanceEventListStatusFilterEnum_ACTIVE, nil
	case "cleared":
		return v1.MaintenanceEventListStatusFilterEnum_CLEARED, nil
	case "requested":
		return v1.MaintenanceEventListStatusFilterEnum_REQUESTED, nil
	case "open":
		return v1.MaintenanceEventListStatusFilterEnum_OPEN, nil
	default:
		return 0, fmt.Errorf("unsupported maintenance event status %q", raw)
	}
}

func severity(raw string) (v1.MaintenanceEventSeverityEnum_MaintenanceEventSeverity, error) {
	name := strings.ToUpper(raw)
	if value, ok := v1.MaintenanceEventSeverityEnum_MaintenanceEventSeverity_value[name]; ok && value != 0 {
		return v1.MaintenanceEventSeverityEnum_MaintenanceEventSeverity(value), nil
	}
	return 0, fmt.Errorf("unsupported maintenance event severity %q", raw)
}
