// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package gcpsim

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"

	"cloud.google.com/go/compute/apiv1/computepb"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

type GCPSimulator struct {
	mux *http.ServeMux
	log *slog.Logger

	mu                              sync.RWMutex
	instances                       map[string]*GCPSimulatorInstance
	reservations                    map[string]*computepb.Reservation         // key: project/zone/reservation
	blocks                          map[string]*computepb.ReservationBlock    // key: project/zone/reservation/block
	subBlocks                       map[string]*computepb.ReservationSubBlock // key: project/zone/reservation/block/subblock
	lastReportHostAsFaultyRequest   *computepb.InstancesReportHostAsFaultyRequest
	lastReportHostAsFaultyRequestID string
}

type GCPSimulatorInstance struct {
	id                      uint64
	name                    string
	statusHistory           []computepb.Instance_Status
	machineType             string
	currentStatusIndex      int
	maintenanceHistory      []*computepb.UpcomingMaintenance
	currentMaintenanceIndex int
}

// NewGCPSimulatorInstance creates a new GCPSimulatorInstance with the given name, machine type, status history,
// and maintenance history.
// If machineType is empty, it defaults to "A4X".
// The status history is a list of statuses that the instance will move through in order.
// The maintenance history is a list of maintenance states that the instance will move through in order.
// Each successive call to DescribeInstance will move the instance to the next status and maintenance state in the lists.
func NewGCPSimulatorInstance(name string, machineType string, statusHistory []computepb.Instance_Status, maintenanceHistory []*computepb.UpcomingMaintenance) *GCPSimulatorInstance {
	if machineType == "" {
		machineType = "A4X"
	}

	return &GCPSimulatorInstance{
		name:                    name,
		statusHistory:           statusHistory,
		machineType:             machineType,
		currentStatusIndex:      0,
		maintenanceHistory:      maintenanceHistory,
		currentMaintenanceIndex: 0,
	}
}

func (i *GCPSimulatorInstance) GetInstance() *computepb.Instance {
	var resourceStatus *computepb.ResourceStatus
	if len(i.maintenanceHistory) > 0 && i.currentMaintenanceIndex < len(i.maintenanceHistory) {
		resourceStatus = &computepb.ResourceStatus{
			UpcomingMaintenance: i.maintenanceHistory[i.currentMaintenanceIndex],
		}
	}

	return &computepb.Instance{
		Id:             proto.Uint64(i.id),
		Name:           proto.String(i.name),
		Status:         proto.String(i.statusHistory[i.currentStatusIndex].String()),
		MachineType:    proto.String(fmt.Sprintf("projects/test-project/zones/test-zone/machineTypes/%s", i.machineType)),
		Zone:           proto.String("https://www.googleapis.com/compute/v1/projects/test-project/zones/test-zone"),
		ResourceStatus: resourceStatus,
	}
}

// DescribeInstance returns a new instance with the current status.
// The instance will move to the next status in the status history and next maintenance state in the maintenance history on each call.
func (i *GCPSimulatorInstance) DescribeInstance() *computepb.Instance {
	instance := i.GetInstance()

	i.currentStatusIndex = min(i.currentStatusIndex+1, len(i.statusHistory)-1)
	if len(i.maintenanceHistory) > 0 {
		i.currentMaintenanceIndex = min(i.currentMaintenanceIndex+1, len(i.maintenanceHistory)-1)
	}

	return instance
}

func NewGCPSimulator(l *slog.Logger, instances []*GCPSimulatorInstance) *GCPSimulator {
	sim := &GCPSimulator{
		log:          l,
		instances:    make(map[string]*GCPSimulatorInstance),
		reservations: make(map[string]*computepb.Reservation),
		blocks:       make(map[string]*computepb.ReservationBlock),
		subBlocks:    make(map[string]*computepb.ReservationSubBlock),
	}

	// If no instances are provided, create some default ones for testing
	if len(instances) == 0 {
		testInstance := NewGCPSimulatorInstance("test-instance", "n1-standard-1", []computepb.Instance_Status{computepb.Instance_RUNNING}, nil)
		instances = append(instances, testInstance)

		// Create an instance with pending maintenance for testing
		maintenanceInstance := NewGCPSimulatorInstance("maintenance-instance", "A4X", []computepb.Instance_Status{computepb.Instance_RUNNING}, []*computepb.UpcomingMaintenance{
			{
				MaintenanceStatus:     proto.String("PENDING"),
				Type:                  proto.String(computepb.UpcomingMaintenance_UNSCHEDULED.String()),
				CanReschedule:         proto.Bool(false),
				LatestWindowStartTime: proto.String("2025-06-04T12:00:00Z"),
				WindowEndTime:         proto.String("2025-06-04T12:00:00Z"),
				WindowStartTime:       proto.String("2025-06-04T12:00:00Z"),
			},
		})
		instances = append(instances, maintenanceInstance)

		// Create another instance with pending maintenance but different machine type
		otherMaintenanceInstance := NewGCPSimulatorInstance("other-maintenance-instance", "n1-standard-4", []computepb.Instance_Status{computepb.Instance_RUNNING}, []*computepb.UpcomingMaintenance{
			{
				MaintenanceStatus:     proto.String("PENDING"),
				Type:                  proto.String(computepb.UpcomingMaintenance_UNSCHEDULED.String()),
				CanReschedule:         proto.Bool(false),
				LatestWindowStartTime: proto.String("2025-06-04T12:00:00Z"),
				WindowEndTime:         proto.String("2025-06-04T12:00:00Z"),
				WindowStartTime:       proto.String("2025-06-04T12:00:00Z"),
			},
		})
		instances = append(instances, otherMaintenanceInstance)
	}

	for i, instance := range instances {
		instance.id = uint64(i + 1) // Assign unique IDs to instances
		sim.instances[fmt.Sprintf("%s/%s/%s", "test-project", "test-zone", instance.name)] = instance
	}

	sim.AddSubBlock("test-project", "test-zone", "reservation-1", "block-0001", "subblock-0001", &computepb.ReservationSubBlock{
		Name:              proto.String("subblock-0001"),
		Count:             proto.Int32(18),
		CreationTimestamp: proto.String("2025-11-10T16:00:13.373-08:00"),
		Id:                proto.Uint64(2136894246005752418),
		InUseCount:        proto.Int32(18),
		InUseHostCount:    proto.Int32(18),
		Kind:              proto.String("compute#reservationSubBlock"),
		HealthInfo: &computepb.ReservationSubBlockHealthInfo{
			DegradedHostCount:  proto.Int32(1),
			DegradedInfraCount: proto.Int32(0),
			HealthyHostCount:   proto.Int32(17),
			HealthyInfraCount:  proto.Int32(1),
			HealthStatus:       proto.String("DEGRADED"),
		},
		PhysicalTopology: &computepb.ReservationSubBlockPhysicalTopology{
			Block:    proto.String("blockid"),
			Cluster:  proto.String("us-east4-cluster-suffix"),
			SubBlock: proto.String("subblock-id"),
		},
		ReservationSubBlockMaintenance: &computepb.GroupMaintenanceInfo{
			InstanceMaintenanceOngoingCount:      proto.Int32(1),
			InstanceMaintenancePendingCount:      proto.Int32(0),
			MaintenanceOngoingCount:              proto.Int32(1),
			MaintenancePendingCount:              proto.Int32(0),
			SchedulingType:                       proto.String("GROUPED"),
			SubblockInfraMaintenanceOngoingCount: proto.Int32(0),
			SubblockInfraMaintenancePendingCount: proto.Int32(0),
			UpcomingGroupMaintenance: &computepb.UpcomingMaintenance{
				CanReschedule:         proto.Bool(false),
				LatestWindowStartTime: proto.String("2025-11-11T08:00:00Z"),
				MaintenanceReasons:    []string{"PLANNED_UPDATE"},
				MaintenanceStatus:     proto.String("ONGOING"),
				Type:                  proto.String("SCHEDULED"),
				WindowEndTime:         proto.String("2025-11-11T12:00:00Z"),
				WindowStartTime:       proto.String("2025-11-11T10:00:00Z"),
			},
		},
		SelfLink:       proto.String("https://www.googleapis.com/compute/v1/projects/test-project/zones/test-zone/reservations/reservation-1/reservationBlocks/block-0001/reservationSubBlocks/subblock-0001"),
		SelfLinkWithId: proto.String("https://www.googleapis.com/compute/v1/projects/test-project/zones/test-zone/reservations/reservation-1/reservationBlocks/block-0001/reservationSubBlocks/2132223456"),
		Status:         proto.String("READY"),
		Zone:           proto.String("https://www.googleapis.com/compute/v1/projects/test-project/zones/test-zone"),
	})

	mux := http.NewServeMux()
	mux.HandleFunc("GET /compute/v1/projects/{project}/zones/{zone}/instances/{instance}", sim.getInstance)
	mux.HandleFunc("GET /compute/v1/projects/{project}/zones/{zone}/instances", sim.listInstances)
	mux.HandleFunc("POST /compute/v1/projects/{project}/zones/{zone}/instances/{instance}/reset", sim.resetInstance)
	mux.HandleFunc("POST /compute/v1/projects/{project}/zones/{zone}/instances/{instance}/reportHostAsFaulty", sim.reportHostAsFaulty)
	mux.HandleFunc("GET /compute/v1/projects/{project}/zones/{zone}/operations/{operation}", sim.getOperation)
	mux.HandleFunc("POST /compute/v1/projects/{project}/zones/{zone}/instances/{instance}/performMaintenance", sim.performMaintenance)
	mux.HandleFunc("GET /compute/v1/projects/{project}/zones/{zone}/reservations/{reservation}/reservationBlocks/{block}/reservationSubBlocks/{subblock}", sim.getReservationSubBlock)
	mux.HandleFunc("POST /compute/v1/projects/{project}/zones/{zone}/reservations/{reservation}/reservationBlocks/{block}/reservationSubBlocks/{subblock}/performMaintenance", sim.performSubBlockMaintenance)
	mux.HandleFunc("GET /compute/v1/projects/{project}/zones/{zone}/reservations", sim.listReservations)
	mux.HandleFunc("GET /compute/v1/projects/{project}/zones/{zone}/reservations/{reservation}/reservationBlocks", sim.listReservationBlocks)
	mux.HandleFunc("GET /compute/v1/projects/{project}/zones/{zone}/reservations/{reservation}/reservationBlocks/{block}/reservationSubBlocks", sim.listReservationSubBlocks)

	sim.mux = mux

	return sim
}

func (s *GCPSimulator) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *GCPSimulator) AdditionalModuleConfig(handlerAddress string) (string, string) {
	return "gcp", `
project = "test-project"
zone = "test-zone"
endpoint = "http://` + handlerAddress + `"
poll_interval = "1m"
`
}

func (s *GCPSimulator) getInstance(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	zone := r.PathValue("zone")
	instance := r.PathValue("instance")

	key := fmt.Sprintf("%s/%s/%s", project, zone, instance)
	s.log.Info("getting instance",
		"project", project,
		"zone", zone,
		"instance", instance,
		"key", key,
		"available_keys", fmt.Sprintf("%v", s.listAvailableKeys()))

	s.mu.RLock()
	inst, exists := s.instances[key]
	s.mu.RUnlock()

	if !exists {
		s.log.Error("instance not found",
			"key", key,
			"available_keys", fmt.Sprintf("%v", s.listAvailableKeys()))
		http.Error(w, fmt.Sprintf("instance %s not found", key), http.StatusNotFound)
		return
	}

	data, err := protojson.Marshal(inst.DescribeInstance())
	if err != nil {
		s.log.Error("failed to marshal instance", "error", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Write(data)
}

func (s *GCPSimulator) resetInstance(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	zone := r.PathValue("zone")
	instance := r.PathValue("instance")

	key := fmt.Sprintf("%s/%s/%s", project, zone, instance)

	s.mu.RLock()
	_, exists := s.instances[key]
	s.mu.RUnlock()

	if !exists {
		http.Error(w, fmt.Sprintf("instance %s not found", key), http.StatusNotFound)
		return
	}

	operation := &computepb.Operation{
		Name:          proto.String("operation-123"),
		OperationType: proto.String("compute.instances.reset"),
		Status:        computepb.Operation_DONE.Enum(),
		StatusMessage: proto.String("Reset completed successfully"),
	}

	data, err := protojson.Marshal(operation)
	if err != nil {
		s.log.Error("failed to marshal operation", "error", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Write(data)
}

func (s *GCPSimulator) reportHostAsFaulty(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	zone := r.PathValue("zone")
	instance := r.PathValue("instance")

	key := fmt.Sprintf("%s/%s/%s", project, zone, instance)

	s.mu.RLock()
	_, exists := s.instances[key]
	s.mu.RUnlock()

	if !exists {
		http.Error(w, fmt.Sprintf("instance %s not found", key), http.StatusNotFound)
		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	request := &computepb.InstancesReportHostAsFaultyRequest{}
	if unmarshalErr := protojson.Unmarshal(body, request); unmarshalErr != nil {
		http.Error(w, unmarshalErr.Error(), http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	s.lastReportHostAsFaultyRequest = request
	s.lastReportHostAsFaultyRequestID = r.URL.Query().Get("requestId")
	s.mu.Unlock()

	operation := &computepb.Operation{
		Name:          proto.String("operation-123"),
		OperationType: proto.String("compute.instances.reportHostAsFaulty"),
		Status:        computepb.Operation_DONE.Enum(),
		StatusMessage: proto.String("Reported host as faulty successfully"),
	}

	data, err := protojson.Marshal(operation)
	if err != nil {
		s.log.Error("failed to marshal operation", "error", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Write(data)
}

// LastReportHostAsFaultyRequest gives tests an isolated snapshot so assertions
// cannot mutate the simulator's recorded provider request.
func (s *GCPSimulator) LastReportHostAsFaultyRequest() (*computepb.InstancesReportHostAsFaultyRequest, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.lastReportHostAsFaultyRequest == nil {
		return nil, ""
	}
	return proto.Clone(s.lastReportHostAsFaultyRequest).(*computepb.InstancesReportHostAsFaultyRequest), s.lastReportHostAsFaultyRequestID
}

func (s *GCPSimulator) performMaintenance(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	zone := r.PathValue("zone")
	instance := r.PathValue("instance")

	key := fmt.Sprintf("%s/%s/%s", project, zone, instance)

	s.mu.RLock()
	_, exists := s.instances[key]
	s.mu.RUnlock()

	if !exists {
		http.Error(w, fmt.Sprintf("instance %s not found", key), http.StatusNotFound)
		return
	}

	operation := &computepb.Operation{
		Name:          proto.String("operation-123"),
		OperationType: proto.String("compute.instances.performMaintenance"),
		Status:        computepb.Operation_DONE.Enum(),
		StatusMessage: proto.String("Maintenance performed successfully"),
	}

	data, err := protojson.Marshal(operation)
	if err != nil {
		s.log.Error("failed to marshal operation", "error", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Write(data)
}

func (s *GCPSimulator) getOperation(w http.ResponseWriter, r *http.Request) {
	operation := &computepb.Operation{
		Name:          proto.String("operation-123"),
		OperationType: proto.String("compute.instances.reset"),
		Status:        computepb.Operation_DONE.Enum(),
		StatusMessage: proto.String("Reset completed successfully"),
	}

	data, err := protojson.Marshal(operation)
	if err != nil {
		s.log.Error("failed to marshal operation", "error", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Write(data)
}

func (s *GCPSimulator) listInstances(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	zone := r.PathValue("zone")
	filter := r.URL.Query().Get("filter")

	s.log.Info("listing instances",
		"project", project,
		"zone", zone,
		"filter", filter)

	s.mu.RLock()
	defer s.mu.RUnlock()

	instances := make([]*computepb.Instance, 0)
	for key, instance := range s.instances {
		computepbInstance := instance.GetInstance()
		// Simple key matching for this zone/project
		expectedKey := fmt.Sprintf("%s/%s/", project, zone)
		if len(key) >= len(expectedKey) && key[:len(expectedKey)] == expectedKey {
			// Apply filter if specified. Supports a subset of GCP filter syntax:
			//   machineType=VALUE        (exact match on short machine type name)
			//   name=VALUE               (exact match on instance name)
			//   name=PREFIX*             (prefix wildcard match on instance name)
			if filter != "" && !matchesFilter(computepbInstance, filter) {
				continue
			}
			instances = append(instances, computepbInstance)
		}
	}

	response := &computepb.InstanceList{
		Items: instances,
	}

	data, err := protojson.Marshal(response)
	if err != nil {
		s.log.Error("failed to marshal instance list", "error", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Write(data)
}

// matchesFilter checks whether a GCP instance matches a filter expression.
//
// The real GCP Compute instances.list API (documented in computepb.ListInstancesRequest)
// supports two mutually exclusive filter modes:
//
//  1. AIP-160 expressions: `field = value`, `field != value`, `field : value`, etc.
//     Operators =, !=, <, >, <=, >=, : are supported. No wildcard support; = is exact equality.
//
//  2. Regular expression mode: `field eq "re2pattern"` / `field ne "re2pattern"`.
//     The pattern uses GoogleRE2 syntax and must match the *entire* field value.
//     Example: `name eq "example-cluster-v1-nvl72.*"` matches any instance whose name
//     starts with that prefix (the trailing `.*` consumes the rest of the name).
//     Example: `name eq ".*nvl72"` matches names ending with "nvl72".
//
// This simulator implements a subset sufficient for tests:
//   - AIP-160 exact match:  `name = value` and `machineType = value`
//   - Regex mode:           `name eq "re2pattern"` and `machineType eq "re2pattern"`
//
// Note: for machineType the real API compares against the full resource URL
// (e.g. ".../machineTypes/a3-highgpu-8g"), so an AIP-160 filter like
// `machineType = a3-highgpu-8g` would NOT match in production. In the simulator
// the machine type is stored as a full URL and the eq-regex path is the correct
// way to filter by machine type name (e.g. `machineType eq ".*a3-highgpu-8g"`).
// The legacy `machineType = SHORT_NAME` path is retained for existing tests only.
func matchesFilter(instance *computepb.Instance, filter string) bool {
	// Regex mode: `field eq "pattern"` or `field ne "pattern"` (with or without quotes).
	// Split on the first space to isolate the field name, then on " eq " or " ne ".
	if field, rest, ok := strings.Cut(filter, " eq "); ok {
		pattern := strings.Trim(strings.TrimSpace(rest), `"'`)
		re, err := regexp.Compile("^(?:" + pattern + ")$")
		if err != nil {
			return true // malformed regex; pass through
		}
		return matchField(instance, strings.TrimSpace(field), re)
	}
	if field, rest, ok := strings.Cut(filter, " ne "); ok {
		pattern := strings.Trim(strings.TrimSpace(rest), `"'`)
		re, err := regexp.Compile("^(?:" + pattern + ")$")
		if err != nil {
			return true
		}
		return !matchField(instance, strings.TrimSpace(field), re)
	}

	// AIP-160 exact equality: `field = value`.
	field, value, found := strings.Cut(filter, "=")
	if !found {
		return true // unrecognised format; pass through
	}
	field = strings.TrimSpace(field)
	value = strings.TrimSpace(value)

	switch field {
	case "name":
		return instance.Name != nil && *instance.Name == value
	case "machineType":
		// Simulator-only shorthand: compare against the short name extracted from the URL.
		// The real GCP API compares against the full resource URL; use `machineType eq ".*SHORT_NAME"` for accuracy.
		if instance.MachineType == nil {
			return false
		}
		parts := strings.Split(*instance.MachineType, "/")
		return parts[len(parts)-1] == value
	}

	return true // unrecognised field; pass through
}

// matchField returns true if the named field of instance matches re.
func matchField(instance *computepb.Instance, field string, re *regexp.Regexp) bool {
	switch field {
	case "name":
		return instance.Name != nil && re.MatchString(*instance.Name)
	case "machineType":
		return instance.MachineType != nil && re.MatchString(*instance.MachineType)
	}
	return true // unrecognised field; pass through
}

func (s *GCPSimulator) listAvailableKeys() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	keys := make([]string, 0, len(s.instances))
	for k := range s.instances {
		keys = append(keys, k)
	}
	return keys
}

func subBlockKey(project, zone, reservation, block, subBlock string) string {
	return fmt.Sprintf("%s/%s/%s/%s/%s", project, zone, reservation, block, subBlock)
}

func (s *GCPSimulator) AddSubBlock(project, zone, reservation, block, subBlock string, resource *computepb.ReservationSubBlock) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if resource == nil {
		resource = &computepb.ReservationSubBlock{}
	}
	if resource.Name == nil {
		resource.Name = proto.String(subBlock)
	}

	s.subBlocks[subBlockKey(project, zone, reservation, block, subBlock)] = resource
}

func (s *GCPSimulator) getReservationSubBlockWithParts(w http.ResponseWriter, project, zone, reservation, block, subBlock string) {
	key := subBlockKey(project, zone, reservation, block, subBlock)

	s.mu.RLock()
	resource, exists := s.subBlocks[key]
	s.mu.RUnlock()

	if !exists {
		http.Error(w, fmt.Sprintf("reservation subblock %s not found", key), http.StatusNotFound)
		return
	}

	response := &computepb.ReservationSubBlocksGetResponse{
		Resource: resource,
	}

	data, err := protojson.Marshal(response)
	if err != nil {
		s.log.Error("failed to marshal reservation sub-block response", "error", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

func (s *GCPSimulator) getReservationSubBlock(w http.ResponseWriter, r *http.Request) {
	s.getReservationSubBlockWithParts(
		w,
		r.PathValue("project"),
		r.PathValue("zone"),
		r.PathValue("reservation"),
		r.PathValue("block"),
		r.PathValue("subblock"),
	)
}

func reservationKey(project, zone, reservation string) string {
	return fmt.Sprintf("%s/%s/%s", project, zone, reservation)
}

func blockKey(project, zone, reservation, block string) string {
	return fmt.Sprintf("%s/%s/%s/%s", project, zone, reservation, block)
}

func (s *GCPSimulator) AddReservation(project, zone string, reservation *computepb.Reservation) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reservations[reservationKey(project, zone, reservation.GetName())] = reservation
}

func (s *GCPSimulator) AddBlock(project, zone, reservation string, block *computepb.ReservationBlock) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blocks[blockKey(project, zone, reservation, block.GetName())] = block
}

func (s *GCPSimulator) listReservations(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	zone := r.PathValue("zone")
	filter := r.URL.Query().Get("filter")
	prefix := fmt.Sprintf("%s/%s/", project, zone)

	s.mu.RLock()
	defer s.mu.RUnlock()

	var items []*computepb.Reservation
	for key, res := range s.reservations {
		if strings.HasPrefix(key, prefix) {
			if filter != "" && !matchesReservationFilter(res, filter) {
				continue
			}
			items = append(items, res)
		}
	}

	data, err := protojson.Marshal(&computepb.ReservationList{Items: items})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(data)
}

func matchesReservationFilter(res *computepb.Reservation, filter string) bool {
	filter = unwrapFilterParens(strings.TrimSpace(filter))
	if filter == "" {
		return true
	}

	if parts := splitTopLevelFilter(filter, " OR "); len(parts) > 1 {
		for _, part := range parts {
			if matchesReservationFilter(res, part) {
				return true
			}
		}
		return false
	}
	if parts := splitTopLevelFilter(filter, " AND "); len(parts) > 1 {
		for _, part := range parts {
			if !matchesReservationFilter(res, part) {
				return false
			}
		}
		return true
	}

	field, value, found := strings.Cut(filter, "=")
	if !found {
		return true
	}
	field = strings.TrimSpace(field)
	value = strings.Trim(strings.TrimSpace(value), `"'`)

	upcoming := res.GetResourceStatus().GetReservationMaintenance().GetUpcomingGroupMaintenance()
	switch field {
	case "name":
		return res.GetName() == value
	case "resourceStatus.reservationMaintenance.upcomingGroupMaintenance.type":
		return upcoming.GetType() == value
	case "resourceStatus.reservationMaintenance.upcomingGroupMaintenance.maintenanceStatus":
		return upcoming.GetMaintenanceStatus() == value
	}
	return true
}

func unwrapFilterParens(filter string) string {
	for strings.HasPrefix(filter, "(") && strings.HasSuffix(filter, ")") && hasBalancedOuterParens(filter) {
		filter = strings.TrimSpace(filter[1 : len(filter)-1])
	}
	return filter
}

func hasBalancedOuterParens(filter string) bool {
	depth := 0
	for i, r := range filter {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 && i != len(filter)-1 {
				return false
			}
		}
		if depth < 0 {
			return false
		}
	}
	return depth == 0
}

func splitTopLevelFilter(filter, sep string) []string {
	var parts []string
	depth := 0
	start := 0
	for i := 0; i < len(filter); i++ {
		switch filter[i] {
		case '(':
			depth++
		case ')':
			depth--
		}
		if depth == 0 && strings.HasPrefix(filter[i:], sep) {
			parts = append(parts, strings.TrimSpace(filter[start:i]))
			start = i + len(sep)
			i = start - 1
		}
	}
	if len(parts) == 0 {
		return nil
	}
	parts = append(parts, strings.TrimSpace(filter[start:]))
	return parts
}

func (s *GCPSimulator) listReservationBlocks(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	zone := r.PathValue("zone")
	reservation := r.PathValue("reservation")
	prefix := fmt.Sprintf("%s/%s/%s/", project, zone, reservation)

	s.mu.RLock()
	defer s.mu.RUnlock()

	var items []*computepb.ReservationBlock
	for key, blk := range s.blocks {
		if strings.HasPrefix(key, prefix) {
			items = append(items, blk)
		}
	}

	data, err := protojson.Marshal(&computepb.ReservationBlocksListResponse{Items: items})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(data)
}

func (s *GCPSimulator) listReservationSubBlocks(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	zone := r.PathValue("zone")
	reservation := r.PathValue("reservation")
	block := r.PathValue("block")
	filter := r.URL.Query().Get("filter")
	prefix := subBlockKey(project, zone, reservation, block, "")

	s.mu.RLock()
	defer s.mu.RUnlock()

	var items []*computepb.ReservationSubBlock
	for key, sb := range s.subBlocks {
		if strings.HasPrefix(key, prefix) {
			if filter != "" && !matchesReservationSubBlockFilter(sb, filter) {
				continue
			}
			items = append(items, sb)
		}
	}

	data, err := protojson.Marshal(&computepb.ReservationSubBlocksListResponse{Items: items})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(data)
}

func matchesReservationSubBlockFilter(sb *computepb.ReservationSubBlock, filter string) bool {
	filter = unwrapFilterParens(strings.TrimSpace(filter))
	if filter == "" {
		return true
	}

	if parts := splitTopLevelFilter(filter, " OR "); len(parts) > 1 {
		for _, part := range parts {
			if matchesReservationSubBlockFilter(sb, part) {
				return true
			}
		}
		return false
	}
	if parts := splitTopLevelFilter(filter, " AND "); len(parts) > 1 {
		for _, part := range parts {
			if !matchesReservationSubBlockFilter(sb, part) {
				return false
			}
		}
		return true
	}

	field, value, found := strings.Cut(filter, "=")
	if !found {
		return true
	}
	field = strings.TrimSpace(field)
	value = strings.Trim(strings.TrimSpace(value), `"'`)

	upcoming := sb.GetReservationSubBlockMaintenance().GetUpcomingGroupMaintenance()
	switch field {
	case "name":
		return sb.GetName() == value
	case "reservationSubBlockMaintenance.upcomingGroupMaintenance.type":
		return upcoming.GetType() == value
	case "reservationSubBlockMaintenance.upcomingGroupMaintenance.maintenanceStatus":
		return upcoming.GetMaintenanceStatus() == value
	}
	return true
}

func (s *GCPSimulator) performSubBlockMaintenance(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	zone := r.PathValue("zone")
	reservation := r.PathValue("reservation")
	block := r.PathValue("block")
	subBlock := r.PathValue("subblock")

	key := subBlockKey(project, zone, reservation, block, subBlock)

	s.mu.RLock()
	_, exists := s.subBlocks[key]
	s.mu.RUnlock()

	if !exists {
		http.Error(w, fmt.Sprintf("reservation subblock %s not found", key), http.StatusNotFound)
		return
	}

	operation := &computepb.Operation{
		Name:          proto.String("operation-123"),
		OperationType: proto.String("compute.reservationSubBlocks.performMaintenance"),
		Status:        computepb.Operation_DONE.Enum(),
		StatusMessage: proto.String("Sub-block maintenance performed successfully"),
	}

	data, err := protojson.Marshal(operation)
	if err != nil {
		s.log.Error("failed to marshal sub-block maintenance operation", "error", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}
