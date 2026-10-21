// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package dpulivetest

import (
	"context"
	"errors"
	"slices"
	"time"

	nicopb "github.com/NVIDIA/infra-controller/rest-api/proto/core/gen/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type fixtureCore struct {
	nicopb.UnimplementedForgeServer
	f *fixture
}

func (f *fixture) readTarget() (Case, bool, error) {
	tc, ok := f.target()
	if !ok || !f.cfg.ApprovedUntil.After(time.Now()) {
		return tc, false, status.Error(codes.PermissionDenied, "no active approved fixture")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.quarantined {
		return tc, false, status.Error(codes.PermissionDenied, "fixture journal requires cleanup")
	}
	if f.failReads {
		if !slices.Contains(f.applied, "nico-read-failure") {
			f.applied = append(f.applied, "nico-read-failure")
		}
		return tc, false, status.Error(codes.Unavailable, "injected NICo read failure")
	}
	return tc, f.actionStarted, nil
}

func (s *fixtureCore) FindMachinesByIds(ctx context.Context, r *nicopb.MachinesByIdsRequest) (*nicopb.MachineList, error) {
	tc, started, err := s.f.readTarget()
	if err != nil {
		return nil, err
	}
	if len(r.GetMachineIds()) == 0 {
		return nil, status.Error(codes.InvalidArgument, "empty fixture scope")
	}
	for _, id := range r.GetMachineIds() {
		if id.GetId() != tc.HostID && !slices.Contains(tc.DpuIDs, id.GetId()) {
			return nil, status.Error(codes.PermissionDenied, "foreign fixture target")
		}
	}
	result, err := s.f.core.FindMachinesByIds(ctx, r)
	if err != nil {
		return nil, err
	}
	for _, m := range result.GetMachines() {
		if slices.Contains(tc.DpuIDs, m.GetId().GetId()) {
			if !started && tc.Scenario != "stale" {
				m.State = s.f.cfg.Fixture.FailureState
				s.f.recordFault("failure-state-override")
			}
			if started && tc.Action == "restart" && tc.Scenario == "unsuccessful_recovery" {
				m.State = tc.ReadyStates[0]
				s.f.recordFault("hidden-down-transition")
			}
		}
	}
	return result, nil
}

func (s *fixtureCore) FindInstanceByMachineID(ctx context.Context, r *nicopb.MachineId) (*nicopb.InstanceList, error) {
	tc, _, err := s.f.readTarget()
	if err != nil {
		return nil, err
	}
	if r.GetId() != tc.HostID {
		return nil, status.Error(codes.PermissionDenied, "foreign fixture host")
	}
	result, err := s.f.core.FindInstanceByMachineID(ctx, r)
	if err != nil {
		return nil, err
	}
	if tc.Scenario == "assigned" {
		s.f.recordFault("assigned-instance")
		return &nicopb.InstanceList{Instances: []*nicopb.Instance{{}}}, nil
	}
	return result, nil
}

func (s *fixtureCore) ListDpuWaitingForReprovisioning(ctx context.Context, r *nicopb.DpuReprovisioningListRequest) (*nicopb.DpuReprovisioningListResponse, error) {
	tc, started, err := s.f.readTarget()
	if err != nil {
		return nil, err
	}
	result, err := s.f.core.ListDpuWaitingForReprovisioning(ctx, r)
	if err != nil {
		return nil, err
	}
	if result != nil {
		result.Dpus = slices.DeleteFunc(result.Dpus, func(item *nicopb.DpuReprovisioningListResponse_DpuReprovisioningListItem) bool {
			return !slices.Contains(tc.DpuIDs, item.GetId().GetId())
		})
	}
	if started && tc.Action == "firmware" && tc.Scenario == "unsuccessful_recovery" {
		s.f.recordFault("pending-firmware")
		s.f.mu.Lock()
		at := s.f.submittedAt
		s.f.mu.Unlock()
		if result == nil {
			result = &nicopb.DpuReprovisioningListResponse{}
		}
		for _, id := range tc.DpuIDs {
			result.Dpus = slices.DeleteFunc(result.Dpus, func(item *nicopb.DpuReprovisioningListResponse_DpuReprovisioningListItem) bool {
				return item.GetId().GetId() == id
			})
			result.Dpus = append(result.Dpus, &nicopb.DpuReprovisioningListResponse_DpuReprovisioningListItem{Id: &nicopb.MachineId{Id: id}, RequestedAt: timestamppb.New(at), UpdateFirmware: true})
		}
	}
	return result, nil
}

func (f *fixture) dispatchGate(ctx context.Context, tc Case, kind string) error {
	if !f.cfg.ApprovedUntil.After(time.Now()) || tc.Action != kind || !tc.disruptive() {
		return errors.New("fixture dispatch is outside the approved action scenario")
	}
	snapshot, err := f.physicalSnapshot(ctx, tc)
	if err != nil {
		return err
	}
	if snapshot.Assigned || !snapshot.Protected || snapshot.Revision != f.cfg.DeploymentRevision {
		return errors.New("fixture dispatch no longer has the approved protected target")
	}
	if !f.cfg.ApprovedUntil.After(time.Now()) {
		return errors.New("fixture approval expired during dispatch preflight")
	}
	return f.beginAction(tc, kind)
}

func (s *fixtureCore) AdminPowerControl(ctx context.Context, r *nicopb.AdminPowerControlRequest) (*nicopb.AdminPowerControlResponse, error) {
	// Cleanup must not clear the case or journal while dispatch is in flight.
	s.f.opMu.Lock()
	defer s.f.opMu.Unlock()
	tc, ok := s.f.target()
	if !ok || !slices.Contains(tc.DpuIDs, r.GetMachineId()) || r.GetAction() != nicopb.AdminPowerControlRequest_GracefulRestart {
		return nil, status.Error(codes.PermissionDenied, "fixture dispatch target or action denied")
	}
	if err := s.f.dispatchGate(ctx, tc, "restart"); err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	actionCtx, cancel := context.WithDeadline(ctx, s.f.cfg.ApprovedUntil)
	defer cancel()
	result, err := s.f.core.AdminPowerControl(actionCtx, r)
	if err != nil {
		return nil, err
	}
	s.f.mu.Lock()
	s.f.accepted = true
	s.f.mu.Unlock()
	if tc.Scenario == "ambiguous" {
		s.f.recordFault("lost-action-response")
		return nil, status.Error(codes.Unavailable, "injected lost response after upstream acceptance")
	}
	return result, nil
}
