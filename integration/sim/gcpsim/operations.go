// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package gcpsim

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"

	"cloud.google.com/go/compute/apiv1/computepb"
	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// Sending buffered replies after processing lets reset and other requests
// proceed even when a client stops reading its response.
func writeResponse(w http.ResponseWriter, response *httptest.ResponseRecorder) {
	for key, values := range response.Header() {
		w.Header()[key] = values
	}
	w.WriteHeader(response.Code)
	_, _ = w.Write(response.Body.Bytes())
}

func writeProto(w http.ResponseWriter, value proto.Message) {
	data, err := protojson.Marshal(value)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

type (
	mutationBodyKey   struct{}
	operationErrorKey struct{}
)

type deduplicatedOperation struct {
	body      [32]byte
	operation *computepb.Operation
}

func prepareMutation(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
		return r, false
	}
	if len(bytes.TrimSpace(body)) == 0 {
		body = []byte("{}")
	}
	var object map[string]any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err = decoder.Decode(&object); err != nil || object == nil {
		http.Error(w, "expected a JSON object", http.StatusBadRequest)
		return r, false
	}
	if err = decoder.Decode(new(any)); err != io.EOF {
		http.Error(w, "unexpected trailing input", http.StatusBadRequest)
		return r, false
	}
	canonical, err := json.Marshal(object)
	if err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return r, false
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	return r.WithContext(context.WithValue(r.Context(), mutationBodyKey{}, canonical)), true
}

// acceptOperation owns request idempotency and action effects as one state
// change. HTTP handlers retain their endpoint-specific validation and replies.
func (s *GCPSimulator) acceptOperation(w http.ResponseWriter, r *http.Request, operation *computepb.Operation) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	project, zone := r.PathValue("project"), r.PathValue("zone")
	body, _ := r.Context().Value(mutationBodyKey{}).([]byte)
	action := path.Base(r.URL.Path)
	if action != "reportHostAsFaulty" && action != "reportFaulty" && string(body) != "{}" {
		http.Error(w, "unexpected mutation body", http.StatusBadRequest)
		return false
	}
	digest := sha256.Sum256(body)
	requestID := r.URL.Query().Get("requestId")
	dedupeKey := ""
	if requestID != "" {
		id, err := uuid.Parse(requestID)
		if err != nil || id == uuid.Nil {
			http.Error(w, "invalid requestId", http.StatusBadRequest)
			return false
		}
		dedupeKey = r.URL.Path + "?requestId=" + id.String()
		if previous, ok := s.deduplicated[dedupeKey]; ok {
			if previous.body != digest {
				http.Error(w, "requestId reused with different body", http.StatusConflict)
				return false
			}
			proto.Reset(operation)
			proto.Merge(operation, previous.operation)
			return true
		}
	}
	if s.deduplicated == nil {
		s.deduplicated = make(map[string]deduplicatedOperation)
	}
	if s.appliedActions == nil {
		s.appliedActions = make(map[string]uint64)
	}
	s.operationCount++
	operation.Name = proto.String(fmt.Sprintf("operation-%d-%d", s.generation, s.operationCount))
	operation.Zone = proto.String("https://www.googleapis.com/compute/v1/projects/" + project + "/zones/" + zone)
	if requestID != "" {
		operation.ClientOperationId = proto.String(requestID)
	}
	if s.seeded {
		operation.Status = computepb.Operation_PENDING.Enum()
	}
	errorCode, _ := r.Context().Value(operationErrorKey{}).(string)
	if errorCode != "" {
		operation.Error = &computepb.Error{Errors: []*computepb.Errors{{Code: proto.String(errorCode), Message: proto.String("injected operation failure")}}}
	} else {
		s.armActionLocked(r, action)
		s.appliedActions[r.URL.Path]++
	}
	s.operations[project+"/"+zone+"/"+operation.GetName()] = proto.Clone(operation).(*computepb.Operation)
	if operation.GetStatus() != computepb.Operation_DONE {
		operation.Error = nil
	}
	if requestID != "" {
		s.deduplicated[dedupeKey] = deduplicatedOperation{body: digest, operation: proto.Clone(operation).(*computepb.Operation)}
	}
	return true
}

func (s *GCPSimulator) armActionLocked(r *http.Request, action string) {
	project, zone := r.PathValue("project"), r.PathValue("zone")
	if instance := r.PathValue("instance"); instance != "" {
		for _, entry := range s.seed.Instances {
			if entry.Project == project && entry.Zone == zone && entry.Resource.GetName() == instance {
				s.instances[project+"/"+zone+"/"+instance].arm(entry.Actions[action])
				return
			}
		}
		return
	}
	key := subBlockKey(project, zone, r.PathValue("reservation"), r.PathValue("block"), r.PathValue("subblock"))
	for _, entry := range s.seed.SubBlocks {
		if subBlockKey(entry.Project, entry.Zone, entry.Reservation, entry.Block, entry.Resource.GetName()) != key {
			continue
		}
		states := entry.Actions[action]
		if len(states) > 0 {
			s.applySubBlockStateLocked(key, states[0])
			s.subBlockTransitions[key] = states[1:]
		}
		return
	}
}

func (s *GCPSimulator) applySubBlockStateLocked(key string, state SubBlockState) {
	resource := s.subBlocks[key]
	resource.HealthInfo = nil
	resource.ReservationSubBlockMaintenance = nil
	if state.Health != nil {
		resource.HealthInfo = proto.Clone(state.Health).(*computepb.ReservationSubBlockHealthInfo)
	}
	if state.Maintenance != nil {
		resource.ReservationSubBlockMaintenance = proto.Clone(state.Maintenance).(*computepb.GroupMaintenanceInfo)
	}
}

func (s *GCPSimulator) startInstance(w http.ResponseWriter, r *http.Request) {
	project, zone := r.PathValue("project"), r.PathValue("zone")
	s.mu.RLock()
	_, exists := s.instances[project+"/"+zone+"/"+r.PathValue("instance")]
	s.mu.RUnlock()
	if !exists {
		http.Error(w, "instance not found", http.StatusNotFound)
		return
	}
	operation := &computepb.Operation{
		OperationType: proto.String("compute.instances.start"),
		Status:        computepb.Operation_DONE.Enum(),
	}
	if !s.acceptOperation(w, r, operation) {
		return
	}
	writeProto(w, operation)
}

func (s *GCPSimulator) reportFaultySubBlock(w http.ResponseWriter, r *http.Request) {
	key := subBlockKey(r.PathValue("project"), r.PathValue("zone"), r.PathValue("reservation"), r.PathValue("block"), r.PathValue("subblock"))
	s.mu.RLock()
	_, exists := s.subBlocks[key]
	s.mu.RUnlock()
	if !exists {
		http.Error(w, "subblock not found", http.StatusNotFound)
		return
	}
	body, _ := r.Context().Value(mutationBodyKey{}).([]byte)
	request := &computepb.ReservationSubBlocksReportFaultyRequest{}
	if err := protojson.Unmarshal(body, request); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if request.GetFailureComponent() == "" || len(request.GetFaultReasons()) == 0 {
		http.Error(w, "failure component and fault reasons required", http.StatusBadRequest)
		return
	}
	component, ok := computepb.ReservationSubBlocksReportFaultyRequest_FailureComponent_value[request.GetFailureComponent()]
	if !ok || component == int32(computepb.ReservationSubBlocksReportFaultyRequest_UNDEFINED_FAILURE_COMPONENT) || component == int32(computepb.ReservationSubBlocksReportFaultyRequest_FAILURE_COMPONENT_UNSPECIFIED) {
		http.Error(w, "invalid failure component", http.StatusBadRequest)
		return
	}
	for _, reason := range request.GetFaultReasons() {
		behavior, valid := computepb.ReservationSubBlocksReportFaultyRequestFaultReason_Behavior_value[reason.GetBehavior()]
		if !valid || behavior == int32(computepb.ReservationSubBlocksReportFaultyRequestFaultReason_UNDEFINED_BEHAVIOR) || behavior == int32(computepb.ReservationSubBlocksReportFaultyRequestFaultReason_FAULT_BEHAVIOR_UNSPECIFIED) || strings.TrimSpace(reason.GetDescription()) == "" {
			http.Error(w, "invalid fault reason", http.StatusBadRequest)
			return
		}
	}
	operation := &computepb.Operation{OperationType: proto.String("compute.reservationSubBlocks.reportFaulty"), Status: computepb.Operation_DONE.Enum()}
	if !s.acceptOperation(w, r, operation) {
		return
	}
	writeProto(w, operation)
}
