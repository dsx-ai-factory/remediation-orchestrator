// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package gcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	computepb "cloud.google.com/go/compute/apiv1/computepb"
	"cloud.google.com/go/logging/logadmin"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/iterator"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/bcm"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/sliceutil"
)

const (
	maxListInstancesPageSize uint32 = 100

	errorInstanceNotFound                     = "INSTANCE_NOT_FOUND"
	noReschedulableUpcomingMaintenanceMessage = "There is no reschedulable upcoming maintenance."
)

func isNoReschedulableUpcomingMaintenanceError(err error) bool {
	var apiError *googleapi.Error
	if !errors.As(err, &apiError) || apiError.Code != 503 {
		return false
	}
	if !strings.Contains(apiError.Message, noReschedulableUpcomingMaintenanceMessage) {
		return false
	}

	for _, detail := range apiError.Errors {
		if detail.Reason == "resourceMigration" {
			return true
		}
	}
	return false
}

func reservationBlockParentName(reservation, block string) string {
	return fmt.Sprintf("reservations/%s/reservationBlocks/%s", reservation, block)
}

type gcpActivities struct {
	clientProvider *lazyGCPClientProvider
	config         *ModuleConfig
	bcmNodeFetcher BCMNodeFetcher
}

func (ga *gcpActivities) clients(ctx context.Context) (*gcpClients, error) {
	clients, err := ga.clientProvider.Clients(ctx)
	if err != nil {
		return nil, fmt.Errorf("resolving GCP clients: %w", err)
	}
	return clients, nil
}

type (
	describeInstanceArgs struct {
		InstanceName string
		Zone         string
	}
	describeInstanceResult struct {
		Instance *computepb.Instance
	}
)

func (ga *gcpActivities) DescribeInstance(ctx context.Context, args describeInstanceArgs) (*describeInstanceResult, error) {
	l := activity.GetLogger(ctx)
	zone := ga.getZone(args.Zone)

	l.Info("starting DescribeInstance activity",
		slog.String("project", ga.config.Project),
		slog.String("zone", zone),
		slog.String("instance", args.InstanceName))

	req := &computepb.GetInstanceRequest{
		Project:  ga.config.Project,
		Zone:     zone,
		Instance: args.InstanceName,
	}

	clients, err := ga.clients(ctx)
	if err != nil {
		return nil, err
	}

	instance, err := clients.instancesClient.Get(ctx, req)
	if err != nil {
		l.Error("DescribeInstance failed", slog.String("error", err.Error()))
		return nil, fmt.Errorf("failed to get instance details: %w", err)
	}

	l.Info("DescribeInstance completed successfully")
	return &describeInstanceResult{Instance: instance}, nil
}

type (
	resetInstanceArgs struct {
		InstanceName string
		Zone         string
	}
	resetInstanceResult struct {
		OperationName string
	}
)

func (ga *gcpActivities) ResetInstance(ctx context.Context, args resetInstanceArgs) (*resetInstanceResult, error) {
	l := activity.GetLogger(ctx)
	zone := ga.getZone(args.Zone)

	l.Info("starting ResetInstance activity",
		slog.String("project", ga.config.Project),
		slog.String("zone", zone),
		slog.String("instance", args.InstanceName))

	req := &computepb.ResetInstanceRequest{
		Project:  ga.config.Project,
		Zone:     zone,
		Instance: args.InstanceName,
	}

	clients, err := ga.clients(ctx)
	if err != nil {
		return nil, err
	}

	op, err := clients.instancesClient.Reset(ctx, req)
	if err != nil {
		l.Error("ResetInstance failed", slog.String("error", err.Error()))
		return nil, fmt.Errorf("failed to reset instance: %w", err)
	}

	return &resetInstanceResult{OperationName: op.Name()}, nil
}

type (
	startInstanceArgs struct {
		InstanceName string
		Zone         string
	}
	startInstanceResult struct {
		OperationName string
	}
)

func (ga *gcpActivities) StartInstance(ctx context.Context, args startInstanceArgs) (*startInstanceResult, error) {
	l := activity.GetLogger(ctx)
	zone := ga.getZone(args.Zone)

	l.Info("starting StartInstance activity",
		slog.String("project", ga.config.Project),
		slog.String("zone", zone),
		slog.String("instance", args.InstanceName))

	req := &computepb.StartInstanceRequest{
		Project:  ga.config.Project,
		Zone:     zone,
		Instance: args.InstanceName,
	}

	clients, err := ga.clients(ctx)
	if err != nil {
		return nil, err
	}

	op, err := clients.instancesClient.Start(ctx, req)
	if err != nil {
		l.Error("StartInstance failed", slog.String("error", err.Error()))
		return nil, fmt.Errorf("failed to start instance: %w", err)
	}

	return &startInstanceResult{OperationName: op.Name()}, nil
}

type (
	reportHostAsFaultyReason struct {
		Behavior    computepb.InstancesReportHostAsFaultyRequestFaultReason_Behavior
		Description string
	}
	reportHostAsFaultyArgs struct {
		InstanceName string
		Zone         string
		// Behavior and Description are retained for replay compatibility with
		// workflow histories created before multiple fault reasons were supported.
		Behavior     computepb.InstancesReportHostAsFaultyRequestFaultReason_Behavior
		Description  string
		FaultReasons []reportHostAsFaultyReason
		RequestID    string
	}
	reportHostAsFaultyResult struct {
		// this operation takes 10-12 minutes, and during the operation, the instance remains as RUNNING
		OperationName string
	}
)

func (ga *gcpActivities) ReportHostAsFaulty(ctx context.Context, args reportHostAsFaultyArgs) (*reportHostAsFaultyResult, error) {
	l := activity.GetLogger(ctx)
	zone := ga.getZone(args.Zone)
	faultReasons := args.FaultReasons
	if len(faultReasons) == 0 {
		faultReasons = []reportHostAsFaultyReason{{
			Behavior:    args.Behavior,
			Description: args.Description,
		}}
	}

	requestFaultReasons := make([]*computepb.InstancesReportHostAsFaultyRequestFaultReason, 0, len(faultReasons))
	for _, reason := range faultReasons {
		behaviorString := computepb.InstancesReportHostAsFaultyRequestFaultReason_Behavior_name[int32(reason.Behavior)]
		requestFaultReasons = append(requestFaultReasons, &computepb.InstancesReportHostAsFaultyRequestFaultReason{
			Behavior:    &behaviorString,
			Description: &reason.Description,
		})
	}

	l.Info("starting ReportHostAsFaulty activity",
		slog.String("project", ga.config.Project),
		slog.String("zone", zone),
		slog.Int("fault_reason_count", len(requestFaultReasons)),
		slog.String("request_id", args.RequestID),
		slog.String("instance", args.InstanceName))

	req := &computepb.ReportHostAsFaultyInstanceRequest{
		Instance: args.InstanceName,
		InstancesReportHostAsFaultyRequestResource: &computepb.InstancesReportHostAsFaultyRequest{
			DisruptionSchedule: ptr("IMMEDIATE"),
			FaultReasons:       requestFaultReasons,
		},
		Project: ga.config.Project,
		Zone:    zone,
	}
	if args.RequestID != "" {
		req.RequestId = &args.RequestID
	}

	clients, err := ga.clients(ctx)
	if err != nil {
		return nil, err
	}

	op, err := clients.instancesClient.ReportHostAsFaulty(ctx, req)
	if err != nil {
		l.Error("ReportHostAsFaulty failed", slog.String("error", err.Error()))
		return nil, fmt.Errorf("failed to report host as faulty: %w", err)
	}

	return &reportHostAsFaultyResult{OperationName: op.Name()}, nil
}

type (
	checkOperationDoneArgs struct {
		OperationName string
		Project       string
		Zone          string
	}
	checkOperationDoneResult struct{}
)

func (ga *gcpActivities) CheckOperationDone(ctx context.Context, args checkOperationDoneArgs) (*checkOperationDoneResult, error) {
	zone := ga.getZone(args.Zone)
	project := ga.config.Project
	if args.Project != "" {
		project = ga.getReservationProject(args.Project)
	}

	clients, err := ga.clients(ctx)
	if err != nil {
		return nil, err
	}

	operation, err := clients.zoneOperationsClient.Get(ctx, &computepb.GetZoneOperationRequest{
		Operation: args.OperationName,
		Project:   project,
		Zone:      zone,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to get operation: %w", err)
	}

	if operation.GetStatus() != computepb.Operation_DONE {
		return nil, fmt.Errorf("operation not done yet, status: %s", operation.GetStatus())
	}

	if opErr := operation.GetError(); opErr != nil {
		for _, e := range opErr.GetErrors() {
			if e.GetCode() == "RESOURCE_OPERATION_RATE_EXCEEDED" {
				return nil, temporal.NewNonRetryableApplicationError(
					fmt.Sprintf("repair operation rate exceeded for %s", args.OperationName),
					"OPERATION_RATE_EXCEEDED",
					nil,
				)
			}
		}
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("operation %s completed with error: %v", args.OperationName, opErr),
			"OPERATION_ERROR",
			nil,
		)
	}

	return &checkOperationDoneResult{}, nil
}

const reportFaultySubBlockAlreadyExists = "REPORT_FAULTY_SUBBLOCK_ALREADY_EXISTS"

func isReportFaultySubBlockAlreadyExistsError(err error) bool {
	var apiError *googleapi.Error
	return errors.As(err, &apiError) && strings.Contains(apiError.Message, reportFaultySubBlockAlreadyExists)
}

type (
	checkInstanceHasStatusArgs struct {
		InstanceName string
		Zone         string
		Status       computepb.Instance_Status
	}
	checkInstanceHasStatusResult struct{}
)

func (ga *gcpActivities) CheckInstanceHasStatus(ctx context.Context, args checkInstanceHasStatusArgs) (*checkInstanceHasStatusResult, error) {
	result, err := ga.DescribeInstance(ctx, describeInstanceArgs{
		InstanceName: args.InstanceName,
		Zone:         args.Zone,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to describe instance: %w", err)
	}
	if *result.Instance.Status != args.Status.String() {
		return nil, fmt.Errorf("instance is not in status %s, currently in status: %s", args.Status.String(), *result.Instance.Status)
	}
	return nil, nil
}

// repairEventMethodNames are the system_event audit-log method names that
// confirm GCE moved the instance into a repair after a report-host-as-faulty
// request. We match these durable log entries instead of polling for the
// transient REPAIRING status, which an instance can pass through faster than a
// status poll observes. restartInPlaceAttempting is the observed "Instance
// entered REPAIR state" event; add more as they are observed.
var repairEventMethodNames = []string{
	"compute.instances.restartInPlaceAttempting", // oss-allow: private-surface public Google Cloud audit-log method
}

type (
	checkRepairEventArgs struct {
		InstanceName string
		Zone         string
		// Since bounds the search to repair events at or after this time so a
		// stale repair from an earlier incident does not satisfy the check.
		Since time.Time
	}
	checkRepairEventResult struct{}
)

// CheckRepairEvent returns nil once a repair event for the instance appears in
// the Cloud Logging system_event audit log at or after args.Since. It errors
// (and is retried by the caller's polling policy) until one shows up.
func (ga *gcpActivities) CheckRepairEvent(ctx context.Context, args checkRepairEventArgs) (*checkRepairEventResult, error) {
	l := activity.GetLogger(ctx)
	zone := ga.getZone(args.Zone)
	project := ga.config.Project

	clients, err := ga.clients(ctx)
	if err != nil {
		return nil, err
	}
	if clients.loggingClient == nil {
		return nil, fmt.Errorf("logging client is not configured; repair-event check is unavailable")
	}

	methodClauses := make([]string, 0, len(repairEventMethodNames))
	for _, name := range repairEventMethodNames {
		methodClauses = append(methodClauses, fmt.Sprintf("protoPayload.methodName=%q", name))
	}

	// Match by resourceName (instance name) rather than instance_id: a repair
	// can relocate the instance to a new machine with a new id but the same name.
	filter := strings.Join([]string{
		fmt.Sprintf("logName=%q", fmt.Sprintf("projects/%s/logs/cloudaudit.googleapis.com%%2Fsystem_event", project)),
		`resource.type="gce_instance"`,
		fmt.Sprintf("protoPayload.resourceName=%q", fmt.Sprintf("projects/%s/zones/%s/instances/%s", project, zone, args.InstanceName)),
		fmt.Sprintf("(%s)", strings.Join(methodClauses, " OR ")),
		fmt.Sprintf("timestamp>=%q", args.Since.UTC().Format(time.RFC3339)),
	}, " AND ")

	l.Info("checking for repair event",
		slog.String("project", project),
		slog.String("zone", zone),
		slog.String("instance", args.InstanceName),
		slog.Time("since", args.Since))

	it := clients.loggingClient.Entries(ctx, logadmin.Filter(filter), logadmin.NewestFirst())
	entry, err := it.Next()
	if errors.Is(err, iterator.Done) {
		return nil, fmt.Errorf("no repair event found for instance %s since %s", args.InstanceName, args.Since.UTC().Format(time.RFC3339))
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read repair events for instance %s: %w", args.InstanceName, err)
	}

	l.Info("found repair event",
		slog.String("instance", args.InstanceName),
		slog.Time("event_time", entry.Timestamp))
	return &checkRepairEventResult{}, nil
}

type (
	checkInstanceRunningArgs struct {
		InstanceName  string
		Zone          string
		FailOnMissing bool
	}
	checkInstanceRunningResult struct{}
)

func (ga *gcpActivities) CheckInstanceRunning(ctx context.Context, args checkInstanceRunningArgs) (*checkInstanceRunningResult, error) {
	_, err := ga.CheckInstanceHasStatus(ctx, checkInstanceHasStatusArgs{
		InstanceName: args.InstanceName,
		Zone:         args.Zone,
		Status:       computepb.Instance_RUNNING,
	})
	if args.FailOnMissing {
		// if the instance is not found, it's very likely that instance id is just gone forever (likely deleted) and the ID won't recycle so we should give the option to fail out here early
		// and either a) let automation try to detect a new instance ID for the host of interest or b) let the operator know
		// it's gone and determine the best course of action rather than waiting weeks for it to timeout
		var apiError *googleapi.Error
		if errors.As(err, &apiError) {
			if apiError.Code == 404 {
				return nil, temporal.NewNonRetryableApplicationError(fmt.Sprintf("instance with name %s not found", args.InstanceName), errorInstanceNotFound, nil)
			}
		}
	}
	return nil, err
}

type (
	listInstancesArgs struct {
		InstanceFilter string // Filter string passed to GCP ListInstances call
	}
	listInstancesResult struct {
		Instances []*Instance
	}
)

// ListInstances function that returns a list of instances
func (ga *gcpActivities) ListInstances(ctx context.Context, args listInstancesArgs) (*listInstancesResult, error) {
	l := activity.GetLogger(ctx)

	l.Info("starting ListInstances activity",
		slog.String("project", ga.config.Project),
		slog.String("zone", ga.config.Zone),
		slog.Any("instance_filter", args.InstanceFilter))

	clients, err := ga.clients(ctx)
	if err != nil {
		return nil, err
	}

	instanceIter := clients.instancesClient.List(ctx, &computepb.ListInstancesRequest{
		Project: ga.config.Project,
		Zone:    ga.config.Zone,
		Filter:  &args.InstanceFilter,
	})

	instances := []*Instance{}
	for i, err := range instanceIter.All() {
		if err != nil {
			return nil, fmt.Errorf("failed to iterate over instances: %w", err)
		}
		instances = append(instances, ConvertComputePBInstanceToInstance(i))
	}

	l.Info("ListInstances completed successfully")
	return &listInstancesResult{Instances: instances}, nil
}

type (
	listInstancesPageArgs struct {
		InstanceFilter string
		PageToken      string
	}
	listInstancesPageResult struct {
		Instances     []*Instance
		NextPageToken string
	}
)

// ListInstances paginated
func (ga *gcpActivities) ListInstancesPage(ctx context.Context, args listInstancesPageArgs) (*listInstancesPageResult, error) {
	l := activity.GetLogger(ctx)

	l.Info("starting ListInstancesPage activity",
		slog.String("project", ga.config.Project),
		slog.String("zone", ga.config.Zone),
		slog.Any("instance_filter", args.InstanceFilter),
		slog.String("page_token", args.PageToken))

	clients, err := ga.clients(ctx)
	if err != nil {
		return nil, err
	}

	instanceIter := clients.instancesClient.List(ctx, &computepb.ListInstancesRequest{
		Project:    ga.config.Project,
		Zone:       ga.config.Zone,
		Filter:     &args.InstanceFilter,
		PageToken:  &args.PageToken,
		MaxResults: ptr(maxListInstancesPageSize),
	})

	_, err = instanceIter.Next()
	if err == iterator.Done {
		return &listInstancesPageResult{Instances: []*Instance{}, NextPageToken: ""}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get next page: %w", err)
	}

	response := instanceIter.Response.(*computepb.InstanceList)

	l.Info("ListInstancesPage completed successfully")
	return &listInstancesPageResult{Instances: sliceutil.Map(response.Items, ConvertComputePBInstanceToInstance), NextPageToken: response.GetNextPageToken()}, nil
}

type (
	getInstancesWithMaintenanceEventsArgs struct {
		InstanceFilter string // Filter string passed to GCP ListInstances call
		PageToken      string
	}
	getInstancesWithMaintenanceEventsResult struct {
		Instances     []*computepb.Instance
		NextPageToken string
	}
)

// Activity to get instances with maintenance events
func (ga *gcpActivities) GetInstancesWithMaintenanceEvents(ctx context.Context, args getInstancesWithMaintenanceEventsArgs) (*getInstancesWithMaintenanceEventsResult, error) {
	l := activity.GetLogger(ctx)

	l.Info("starting GetInstancesWithMaintenanceEvents activity",
		slog.String("project", ga.config.Project),
		slog.String("zone", ga.config.Zone),
		slog.Any("instance_filter", args.InstanceFilter))

	clients, err := ga.clients(ctx)
	if err != nil {
		return nil, err
	}

	instanceIter := clients.instancesClient.List(ctx, &computepb.ListInstancesRequest{
		Project:    ga.config.Project,
		Zone:       ga.config.Zone,
		Filter:     &args.InstanceFilter,
		PageToken:  &args.PageToken,
		MaxResults: ptr(maxListInstancesPageSize),
	})
	_, err = instanceIter.Next()
	if err == iterator.Done {
		return &getInstancesWithMaintenanceEventsResult{Instances: []*computepb.Instance{}, NextPageToken: ""}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get next page: %w", err)
	}
	response, ok := instanceIter.Response.(*computepb.InstanceList)
	if !ok {
		return nil, fmt.Errorf("unexpected response type: %T", instanceIter.Response)
	}
	instancesWithMaintenance := []*computepb.Instance{}
	for _, inst := range response.Items {
		if inst.ResourceStatus == nil ||
			inst.ResourceStatus.UpcomingMaintenance == nil {
			continue
		}
		instancesWithMaintenance = append(instancesWithMaintenance, inst)
	}

	l.Info("GetInstancesWithMaintenanceEvents completed successfully")
	l.Info(fmt.Sprintf("found %d instances for page %s", len(instancesWithMaintenance), args.PageToken))
	return &getInstancesWithMaintenanceEventsResult{Instances: instancesWithMaintenance, NextPageToken: response.GetNextPageToken()}, nil
}

// Activity to perform maintenance on an instance
type (
	performMaintenanceArgs struct {
		InstanceName string
		Zone         string
	}
	performMaintenanceResult struct{}
)

func (ga *gcpActivities) PerformMaintenance(ctx context.Context, args performMaintenanceArgs) (*performMaintenanceResult, error) {
	l := activity.GetLogger(ctx)
	zone := ga.getZone(args.Zone)

	l.Info("starting PerformMaintenance activity",
		slog.String("project", ga.config.Project),
		slog.String("zone", zone),
		slog.String("instance", args.InstanceName))

	req := &computepb.PerformMaintenanceInstanceRequest{
		Instance: args.InstanceName,
		Project:  ga.config.Project,
		Zone:     zone,
	}

	clients, err := ga.clients(ctx)
	if err != nil {
		return nil, err
	}

	_, err = clients.instancesClient.PerformMaintenance(ctx, req)
	if err != nil {
		if !isNoReschedulableUpcomingMaintenanceError(err) {
			l.Error("PerformMaintenance failed", slog.String("error", err.Error()))
			return nil, fmt.Errorf("failed to perform maintenance: %w", err)
		}

		// GCE can start maintenance after the workflow decides to trigger it but
		// before this request arrives. Reconcile the fresh state so the caller can
		// wait for maintenance instead of retrying an action that is no longer valid.
		result, describeErr := ga.DescribeInstance(ctx, describeInstanceArgs(args))
		if describeErr != nil {
			l.Error("PerformMaintenance failed and the instance state could not be reconciled",
				slog.String("error", err.Error()),
				slog.String("describe_error", describeErr.Error()))
			return nil, fmt.Errorf("failed to perform maintenance: %w; failed to reconcile instance state: %v", err, describeErr)
		}

		maintenance := result.Instance.GetResourceStatus().GetUpcomingMaintenance()
		if maintenance.GetMaintenanceStatus() == computepb.UpcomingMaintenance_ONGOING.String() {
			l.Info("maintenance started before PerformMaintenance completed",
				slog.String("perform_maintenance_error", err.Error()))
			return &performMaintenanceResult{}, nil
		}

		l.Error("PerformMaintenance failed", slog.String("error", err.Error()))
		return nil, fmt.Errorf("failed to perform maintenance: %w", err)
	}
	return &performMaintenanceResult{}, nil
}

// Check instance is done with maintenance
type (
	checkInstanceHasNoMaintenanceArgs struct {
		InstanceName string
		Zone         string
	}
	checkInstanceHasNoMaintenanceResult struct{}
)

// Check that an instance has no pending or ongoing maintenance
func (ga *gcpActivities) CheckInstanceHasNoMaintenance(ctx context.Context, args checkInstanceHasNoMaintenanceArgs) (*checkInstanceHasNoMaintenanceResult, error) {
	result, err := ga.DescribeInstance(ctx, describeInstanceArgs(args))
	if err != nil {
		return nil, fmt.Errorf("failed to describe instance: %w", err)
	}
	var maintenanceStatus string

	if result.Instance.ResourceStatus != nil &&
		result.Instance.ResourceStatus.UpcomingMaintenance != nil &&
		result.Instance.ResourceStatus.UpcomingMaintenance.MaintenanceStatus != nil {
		maintenanceStatus = *result.Instance.ResourceStatus.UpcomingMaintenance.MaintenanceStatus
	}

	if maintenanceStatus != "" {
		return nil, fmt.Errorf("instance is in maintenance, currently in status: %s", maintenanceStatus)
	}

	return nil, nil
}

type (
	checkDomainInfraHealthyArgs struct {
		Zone               string
		Reservation        string
		Block              string
		SubBlock           string
		ReservationProject string
	}
	checkDomainInfraHealthyResult struct{}
)

// Check that a reservation sub-block/domain has completed infra-level repair.
// We intentionally key off healthy infra count here rather than maintenance status
// because GCE can rescind maintenance notifications before the underlying repairs are complete.
func (ga *gcpActivities) CheckDomainInfraHealthy(ctx context.Context, args checkDomainInfraHealthyArgs) (*checkDomainInfraHealthyResult, error) {
	result, err := ga.DescribeSubBlock(ctx, describeSubBlockArgs(args))
	if err != nil {
		return nil, fmt.Errorf("failed to describe reservation sub-block: %w", err)
	}

	subBlock := result.SubBlock
	if subBlock == nil {
		return nil, fmt.Errorf("no reservation sub-block returned")
	}

	healthInfo := subBlock.GetHealthInfo()
	if healthInfo.GetHealthyInfraCount() < 1 {
		return nil, fmt.Errorf(
			"reservation sub-block %s/%s/%s infra repair is not complete yet: healthy_infra_count=%d",
			args.Reservation,
			args.Block,
			args.SubBlock,
			healthInfo.GetHealthyInfraCount(),
		)
	}

	return &checkDomainInfraHealthyResult{}, nil
}

func (ga *gcpActivities) getZone(requestZone string) string {
	if requestZone != "" {
		return requestZone
	}
	return ga.config.Zone
}

func (ga *gcpActivities) getProject(requestProject string) string {
	if requestProject != "" {
		return requestProject
	}
	return ga.config.Project
}

// getReservationProject resolves the reservation project for a request,
// falling back to the module-configured reservation project so Starlark callers
// that pass reservation_project="" can use the deployment config.
func (ga *gcpActivities) getReservationProject(requestProject string) string {
	if requestProject != "" {
		return requestProject
	}
	return ga.config.ReservationProject
}

// DescribeSubBlock retrieves information about a specific reservation sub-block.
type (
	describeSubBlockArgs struct {
		Zone               string
		Reservation        string
		Block              string
		SubBlock           string
		ReservationProject string
	}
	describeSubBlockResult struct {
		SubBlock *computepb.ReservationSubBlock
	}
)

func (ga *gcpActivities) DescribeSubBlock(ctx context.Context, args describeSubBlockArgs) (*describeSubBlockResult, error) {
	l := activity.GetLogger(ctx)
	zone := ga.getZone(args.Zone)
	reservation := args.Reservation
	block := args.Block
	subBlockName := args.SubBlock
	reservationProject := ga.getReservationProject(args.ReservationProject)

	l.Info("starting DescribeSubBlock activity",
		slog.String("project", reservationProject),
		slog.String("zone", zone),
		slog.String("reservation", reservation),
		slog.String("block", block),
		slog.String("subblock", subBlockName))

	if reservation == "" {
		return nil, fmt.Errorf("reservation cannot be empty")
	}
	if block == "" {
		return nil, fmt.Errorf("block cannot be empty")
	}
	if subBlockName == "" {
		return nil, fmt.Errorf("subblock cannot be empty")
	}
	if reservationProject == "" {
		return nil, fmt.Errorf("reservation project cannot be empty")
	}

	parentName := reservationBlockParentName(reservation, block)

	req := &computepb.GetReservationSubBlockRequest{
		Project:             reservationProject,
		Zone:                zone,
		ParentName:          parentName,
		ReservationSubBlock: subBlockName,
	}

	clients, err := ga.clients(ctx)
	if err != nil {
		return nil, err
	}

	response, err := clients.reservationSubBlocksClient.Get(ctx, req)
	if err != nil {
		l.Error("DescribeSubBlock failed",
			slog.String("error", err.Error()),
			slog.String("request_project", req.Project),
			slog.String("request_zone", req.Zone),
			slog.String("request_parent_name", req.ParentName),
			slog.String("request_reservation_sub_block", req.ReservationSubBlock))
		return nil, fmt.Errorf("failed to describe reservation sub-block: %w", err)
	}

	subBlock := response.GetResource()
	if subBlock == nil {
		return nil, fmt.Errorf("no resource returned in response")
	}

	l.Info("DescribeSubBlock completed successfully")

	return &describeSubBlockResult{SubBlock: subBlock}, nil
}

// Activity to perform maintenance on a subblock
type (
	performMaintenanceOnSubBlockArgs struct {
		Zone               string
		Reservation        string
		Block              string
		SubBlock           string
		ReservationProject string
	}
	performMaintenanceOnSubBlockResult struct{}
)

func (ga *gcpActivities) PerformMaintenanceOnSubBlock(ctx context.Context, args performMaintenanceOnSubBlockArgs) (*performMaintenanceOnSubBlockResult, error) {
	l := activity.GetLogger(ctx)
	zone := ga.getZone(args.Zone)
	reservation := args.Reservation
	block := args.Block
	subBlockName := args.SubBlock
	reservationProject := ga.getReservationProject(args.ReservationProject)

	l.Info("starting PerformMaintenanceOnSubBlock activity",
		slog.String("project", reservationProject),
		slog.String("zone", zone),
		slog.String("reservation", reservation),
		slog.String("block", block),
		slog.String("subblock", subBlockName))

	if reservation == "" {
		return nil, fmt.Errorf("reservation cannot be empty")
	}
	if block == "" {
		return nil, fmt.Errorf("block cannot be empty")
	}
	if subBlockName == "" {
		return nil, fmt.Errorf("subblock cannot be empty")
	}
	if reservationProject == "" {
		return nil, fmt.Errorf("reservation project cannot be empty")
	}

	parentName := reservationBlockParentName(reservation, block)

	req := &computepb.PerformMaintenanceReservationSubBlockRequest{
		Project:             reservationProject,
		Zone:                zone,
		ParentName:          parentName,
		ReservationSubBlock: subBlockName,
	}

	clients, err := ga.clients(ctx)
	if err != nil {
		return nil, err
	}

	_, err = clients.reservationSubBlocksClient.PerformMaintenance(ctx, req)
	if err != nil {
		l.Error("PerformMaintenanceOnSubBlock failed",
			slog.String("error", err.Error()),
			slog.String("request_project", req.Project),
			slog.String("request_zone", req.Zone),
			slog.String("request_parent_name", req.ParentName),
			slog.String("request_reservation_sub_block", req.ReservationSubBlock))
		return nil, fmt.Errorf("failed to perform maintenance on reservation sub-block: %w", err)
	}

	l.Info("PerformMaintenanceOnSubBlock completed successfully")

	return &performMaintenanceOnSubBlockResult{}, nil
}

type (
	reportFaultySubBlockArgs struct {
		Zone               string
		Reservation        string
		Block              string
		SubBlock           string
		ReservationProject string
		FailureComponent   string
		Behavior           string
		Description        string
		RequestID          string
	}
	reportFaultySubBlockResult struct {
		OperationName     string
		AlreadyInProgress bool
		Project           string
		Zone              string
	}
)

func (ga *gcpActivities) ReportFaultySubBlock(ctx context.Context, args reportFaultySubBlockArgs) (*reportFaultySubBlockResult, error) {
	l := activity.GetLogger(ctx)
	zone := ga.getZone(args.Zone)
	reservationProject := ga.getReservationProject(args.ReservationProject)

	if args.Reservation == "" {
		return nil, fmt.Errorf("reservation cannot be empty")
	}
	if args.Block == "" {
		return nil, fmt.Errorf("block cannot be empty")
	}
	if args.SubBlock == "" {
		return nil, fmt.Errorf("subblock cannot be empty")
	}
	if reservationProject == "" {
		return nil, fmt.Errorf("reservation project cannot be empty")
	}
	if args.FailureComponent == "" {
		return nil, fmt.Errorf("failure component cannot be empty")
	}
	if args.Behavior == "" {
		return nil, fmt.Errorf("fault behavior cannot be empty")
	}

	req := &computepb.ReportFaultyReservationSubBlockRequest{
		Project:             reservationProject,
		Zone:                zone,
		ParentName:          reservationBlockParentName(args.Reservation, args.Block),
		ReservationSubBlock: args.SubBlock,
		ReservationSubBlocksReportFaultyRequestResource: &computepb.ReservationSubBlocksReportFaultyRequest{
			DisruptionSchedule: ptr(computepb.ReservationSubBlocksReportFaultyRequest_IMMEDIATE.String()),
			FailureComponent:   &args.FailureComponent,
			FaultReasons: []*computepb.ReservationSubBlocksReportFaultyRequestFaultReason{{
				Behavior:    &args.Behavior,
				Description: &args.Description,
			}},
		},
	}
	if args.RequestID != "" {
		req.RequestId = &args.RequestID
	}

	clients, err := ga.clients(ctx)
	if err != nil {
		return nil, err
	}

	op, err := clients.reservationSubBlocksClient.ReportFaulty(ctx, req)
	if err != nil {
		if isReportFaultySubBlockAlreadyExistsError(err) {
			l.Info("reservation sub-block fault report already in progress",
				slog.String("project", reservationProject),
				slog.String("zone", zone),
				slog.String("reservation", args.Reservation),
				slog.String("block", args.Block),
				slog.String("subblock", args.SubBlock))
			return &reportFaultySubBlockResult{AlreadyInProgress: true}, nil
		}
		return nil, fmt.Errorf("failed to report reservation sub-block as faulty: %w", err)
	}

	return &reportFaultySubBlockResult{
		OperationName: op.Name(),
		Project:       reservationProject,
		Zone:          zone,
	}, nil
}

type (
	listReservationsArgs struct {
		ReservationProject string
	}
	listReservationsResult struct {
		Reservations []*computepb.Reservation
	}
)

func (ga *gcpActivities) ListReservations(ctx context.Context, args listReservationsArgs) (*listReservationsResult, error) {
	l := activity.GetLogger(ctx)

	project := ga.getReservationProject(args.ReservationProject)

	l.Info("starting ListReservations activity",
		slog.String("project", project),
		slog.String("zone", ga.config.Zone))

	clients, err := ga.clients(ctx)
	if err != nil {
		return nil, err
	}

	iter := clients.reservationsClient.List(ctx, &computepb.ListReservationsRequest{
		Project: project,
		Zone:    ga.config.Zone,
	})

	var reservations []*computepb.Reservation
	for r, err := range iter.All() {
		if err != nil {
			var apiError *googleapi.Error
			if errors.As(err, &apiError) && apiError.Code == 404 {
				return nil, temporal.NewNonRetryableApplicationError(
					"reservations not found", "NOT_FOUND", err)
			}
			return nil, fmt.Errorf("failed to iterate over reservations: %w", err)
		}
		reservations = append(reservations, r)
	}

	l.Info("ListReservations completed successfully")
	return &listReservationsResult{Reservations: reservations}, nil
}

type (
	listReservationBlocksArgs struct {
		ReservationProject string
		Reservation        string
	}
	listReservationBlocksResult struct {
		ReservationBlocks []*computepb.ReservationBlock
	}
)

func (ga *gcpActivities) ListReservationBlocks(ctx context.Context, args listReservationBlocksArgs) (*listReservationBlocksResult, error) {
	l := activity.GetLogger(ctx)

	if args.Reservation == "" {
		return nil, temporal.NewNonRetryableApplicationError("reservation cannot be empty", "INVALID_ARGUMENT", nil)
	}

	project := ga.getReservationProject(args.ReservationProject)

	l.Info("starting ListReservationBlocks activity",
		slog.String("project", project),
		slog.String("zone", ga.config.Zone),
		slog.String("reservation", args.Reservation))

	clients, err := ga.clients(ctx)
	if err != nil {
		return nil, err
	}

	iter := clients.reservationBlocksClient.List(ctx, &computepb.ListReservationBlocksRequest{
		Project:     project,
		Zone:        ga.config.Zone,
		Reservation: args.Reservation,
	})

	var blocks []*computepb.ReservationBlock
	for b, err := range iter.All() {
		if err != nil {
			var apiError *googleapi.Error
			if errors.As(err, &apiError) && apiError.Code == 404 {
				return nil, temporal.NewNonRetryableApplicationError(
					fmt.Sprintf("reservation %s not found", args.Reservation), "NOT_FOUND", err)
			}
			return nil, fmt.Errorf("failed to iterate over reservation blocks: %w", err)
		}
		blocks = append(blocks, b)
	}

	l.Info("ListReservationBlocks completed successfully")
	return &listReservationBlocksResult{ReservationBlocks: blocks}, nil
}

type (
	listReservationSubBlocksArgs struct {
		ReservationProject string
		Reservation        string
		Block              string
		Filter             string
	}
	listReservationSubBlocksResult struct {
		ReservationSubBlocks []*computepb.ReservationSubBlock
	}
)

func (ga *gcpActivities) ListReservationSubBlocks(ctx context.Context, args listReservationSubBlocksArgs) (*listReservationSubBlocksResult, error) {
	l := activity.GetLogger(ctx)

	if args.Reservation == "" {
		return nil, temporal.NewNonRetryableApplicationError("reservation cannot be empty", "INVALID_ARGUMENT", nil)
	}
	if args.Block == "" {
		return nil, temporal.NewNonRetryableApplicationError("block cannot be empty", "INVALID_ARGUMENT", nil)
	}

	project := ga.getReservationProject(args.ReservationProject)
	parentName := reservationBlockParentName(args.Reservation, args.Block)

	l.Info("starting ListReservationSubBlocks activity",
		slog.String("project", project),
		slog.String("zone", ga.config.Zone),
		slog.String("parent_name", parentName),
		slog.String("filter", args.Filter))

	req := &computepb.ListReservationSubBlocksRequest{
		Project:    project,
		Zone:       ga.config.Zone,
		ParentName: parentName,
	}
	if args.Filter != "" {
		req.Filter = &args.Filter
	}

	clients, err := ga.clients(ctx)
	if err != nil {
		return nil, err
	}

	iter := clients.reservationSubBlocksClient.List(ctx, req)

	var subBlocks []*computepb.ReservationSubBlock
	for sb, err := range iter.All() {
		if err != nil {
			var apiError *googleapi.Error
			if errors.As(err, &apiError) && apiError.Code == 404 {
				return nil, temporal.NewNonRetryableApplicationError(
					fmt.Sprintf("reservation %s block %s not found", args.Reservation, args.Block), "NOT_FOUND", err)
			}
			return nil, fmt.Errorf("failed to iterate over reservation sub-blocks: %w", err)
		}
		subBlocks = append(subBlocks, sb)
	}

	l.Info("ListReservationSubBlocks completed successfully")
	return &listReservationSubBlocksResult{ReservationSubBlocks: subBlocks}, nil
}

type (
	getSubblocksWithMaintenanceEventsArgs struct {
		Filter string
	}
	getSubblocksWithMaintenanceEventsResult struct {
		SubblockMaintenanceEvents []SubblockMaintenanceEvent
	}
	SubblockMaintenanceEvent struct {
		SubblockInfo     *ReservationSubBlockInfo
		MaintenanceEvent *MaintenanceEvent
		Instance         *Instance
	}
)

func (ga *gcpActivities) GetSubblocksWithMaintenanceEvents(ctx context.Context, args getSubblocksWithMaintenanceEventsArgs) (*getSubblocksWithMaintenanceEventsResult, error) {
	l := activity.GetLogger(ctx)
	project := ga.config.ReservationProject
	reservationProjectID := ga.config.ReservationProjectID

	l.Info("starting GetSubblocksWithMaintenanceEvents activity",
		slog.String("project", project),
		slog.String("reservation_project_id", reservationProjectID),
		slog.String("zone", ga.config.Zone),
		slog.String("filter", args.Filter))

	reservationReq := &computepb.ListReservationsRequest{
		Project: project,
		Zone:    ga.config.Zone,
	}
	clients, err := ga.clients(ctx)
	if err != nil {
		return nil, err
	}

	reservationIter := clients.reservationsClient.List(ctx, reservationReq)

	var results []SubblockMaintenanceEvent

	for reservation, err := range reservationIter.All() {
		if err != nil {
			return nil, fmt.Errorf("failed to iterate over reservations: %w", err)
		}
		reservationName := reservation.GetName()

		blockIter := clients.reservationBlocksClient.List(ctx, &computepb.ListReservationBlocksRequest{
			Project:     project,
			Zone:        ga.config.Zone,
			Reservation: reservationName,
		})

		for block, err := range blockIter.All() {
			if err != nil {
				return nil, fmt.Errorf("failed to iterate over blocks for reservation %s: %w", reservationName, err)
			}
			blockName := block.GetName()
			parentName := reservationBlockParentName(reservationName, blockName)

			req := &computepb.ListReservationSubBlocksRequest{
				Project:    project,
				Zone:       ga.config.Zone,
				ParentName: parentName,
			}
			if args.Filter != "" {
				req.Filter = &args.Filter
			}

			subblockIter := clients.reservationSubBlocksClient.List(ctx, req)
			for sb, err := range subblockIter.All() {
				if err != nil {
					return nil, fmt.Errorf("failed to iterate over sub-blocks for reservation %s block %s: %w", reservationName, blockName, err)
				}
				if sb.GetReservationSubBlockMaintenance() == nil {
					continue
				}
				upcoming := sb.GetReservationSubBlockMaintenance().GetUpcomingGroupMaintenance()
				if upcoming == nil {
					continue
				}

				subblockName := sb.GetName()
				instanceFilter := reservationSubblockAffinityFilter(reservationProjectID, reservationName, blockName, subblockName)
				instanceIter := clients.instancesClient.List(ctx, &computepb.ListInstancesRequest{
					Project:    ga.config.Project,
					Zone:       ga.config.Zone,
					Filter:     &instanceFilter,
					MaxResults: ptr(uint32(1)),
				})
				inst, err := instanceIter.Next()
				if err != nil {
					l.Warn("no instance found for subblock",
						slog.String("reservation", reservationName),
						slog.String("block", blockName),
						slog.String("subblock", subblockName),
						slog.String("instance_filter", instanceFilter),
						slog.String("error", err.Error()))
					continue
				}

				results = append(results, SubblockMaintenanceEvent{
					SubblockInfo:     ConvertReservationSubBlockToInfo(sb, reservationName, blockName),
					MaintenanceEvent: convertComputePBInstanceToMaintenanceEvent(upcoming),
					Instance:         ConvertComputePBInstanceToInstance(inst),
				})
			}
		}
	}

	l.Info("GetSubblocksWithMaintenanceEvents completed successfully", slog.Int("count", len(results)))
	return &getSubblocksWithMaintenanceEventsResult{SubblockMaintenanceEvents: results}, nil
}

func reservationSubblockAffinityFilter(projectID, reservation, block, subblock string) string {
	return fmt.Sprintf("reservationAffinity.values:%q", reservationSubblockAffinityValue(projectID, reservation, block, subblock))
}

func reservationSubblockAffinityValue(projectID, reservation, block, subblock string) string {
	return fmt.Sprintf("projects/%s/reservations/%s/reservationBlocks/%s/reservationSubBlocks/%s", projectID, reservation, block, subblock)
}

func ptr[T any](t T) *T { return &t }

// BCMNodeFetcher fetches BCM nodes with cloud settings via direct RPC (no Temporal activity boundary).
type BCMNodeFetcher interface {
	FetchNodesWithCloudSettings(ctx context.Context) ([]bcm.NodeWithCloudSettings, error)
}

type (
	fetchBCMCloudSelfLinksArgs   struct{}
	fetchBCMCloudSelfLinksResult struct {
		// SelfLinks is the set of cloud instance IDs (e.g. "projects/foo/zones/us-east4-b/instances/123")
		// known to BCM. Keyed by self-link for O(1) lookup.
		SelfLinks map[string]struct{}
	}
)

// FetchBCMCloudSelfLinks calls the BCM getNodes RPC directly (no Temporal activity boundary for
// the full node payload) and extracts just the cloud instance self-links. The large BCM response
// (~1MB+) stays in activity process memory; only the small set of self-link strings is returned
// through Temporal workflow history.
//
// The returned self-link set scales at ~80 bytes per node. At current scale this is well under
// Temporal's 256KB warning / 2MB error thresholds, but if the node count grows past ~25k this
// will need to change. The approach would be to cache the BCM response on the
// gcpActivities struct with a TTL and move the comparison into a per-GCP-page
// activity that reads from that cache, so no large payload crosses the Temporal
// boundary at all.
func (ga *gcpActivities) FetchBCMCloudSelfLinks(ctx context.Context, _ fetchBCMCloudSelfLinksArgs) (*fetchBCMCloudSelfLinksResult, error) {
	l := activity.GetLogger(ctx)

	l.Info("fetching BCM nodes with cloud settings")

	bcmNodes, err := ga.bcmNodeFetcher.FetchNodesWithCloudSettings(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch BCM nodes with cloud settings: %w", err)
	}

	selfLinks := make(map[string]struct{}, len(bcmNodes))
	for _, node := range bcmNodes {
		if node.CloudSettings != nil && node.CloudSettings.InstanceID != "" {
			selfLinks[node.CloudSettings.InstanceID] = struct{}{}
		}
	}

	l.Info("fetched BCM cloud self-links", slog.Int("bcm_node_count", len(bcmNodes)), slog.Int("self_link_count", len(selfLinks)))
	return &fetchBCMCloudSelfLinksResult{SelfLinks: selfLinks}, nil
}
