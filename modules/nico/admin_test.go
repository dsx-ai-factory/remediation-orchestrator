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
	"crypto/tls"
	"errors"
	"slices"
	"testing"

	nicopb "github.com/NVIDIA/infra-controller/rest-api/proto/core/gen/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/protobuf/types/known/durationpb"
)

func TestAdminClientInvoke(t *testing.T) {
	var calls int
	conn, err := grpc.NewClient(
		"passthrough:///unused",
		grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12})),
		grpc.WithUnaryInterceptor(func(_ context.Context, method string, request, response any, _ *grpc.ClientConn, _ grpc.UnaryInvoker, _ ...grpc.CallOption) error {
			calls++
			if method != nicopb.Forge_Version_FullMethodName {
				t.Errorf("method = %q, want %q", method, nicopb.Forge_Version_FullMethodName)
			}
			if _, ok := request.(*nicopb.VersionRequest); !ok {
				t.Errorf("request type = %T, want *VersionRequest", request)
			}
			response.(*nicopb.BuildInfo).GitSha = "test-revision"
			return nil
		}),
	)
	if err != nil {
		t.Fatalf("create gRPC connection: %v", err)
	}

	var connections int
	client := &adminClient{connect: func() (*grpc.ClientConn, nicopb.ForgeClient, error) {
		connections++
		return conn, nicopb.NewForgeClient(conn), nil
	}}
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Errorf("close admin client: %v", err)
		}
	})

	for range 2 {
		response := new(nicopb.BuildInfo)
		if err := client.Invoke(context.Background(), nicopb.Forge_Version_FullMethodName, &nicopb.VersionRequest{}, response); err != nil {
			t.Fatalf("invoke version: %v", err)
		}
		if response.GetGitSha() != "test-revision" {
			t.Errorf("git sha = %q, want test-revision", response.GetGitSha())
		}
	}
	if connections != 1 || calls != 2 {
		t.Errorf("connections = %d, calls = %d; want 1 connection and 2 calls", connections, calls)
	}
}

func TestAdminClientInvokeConnectionError(t *testing.T) {
	want := errors.New("connection failed")
	client := &adminClient{connect: func() (*grpc.ClientConn, nicopb.ForgeClient, error) {
		return nil, nil, want
	}}
	if err := client.Invoke(context.Background(), nicopb.Forge_Version_FullMethodName, &nicopb.VersionRequest{}, &nicopb.BuildInfo{}); !errors.Is(err, want) {
		t.Errorf("Invoke() error = %v, want %v", err, want)
	}
}

func TestAdminClientValidateDpuTarget(t *testing.T) {
	conn, err := grpc.NewClient(
		"passthrough:///unused",
		grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12})),
		grpc.WithUnaryInterceptor(func(_ context.Context, method string, _, response any, _ *grpc.ClientConn, _ grpc.UnaryInvoker, _ ...grpc.CallOption) error {
			switch method {
			case nicopb.Forge_FindMachinesByIds_FullMethodName:
				response.(*nicopb.MachineList).Machines = []*nicopb.Machine{
					{Id: &nicopb.MachineId{Id: "host-1"}, MachineType: nicopb.MachineType_HOST},
					{
						Id: &nicopb.MachineId{Id: "dpu-1"}, MachineType: nicopb.MachineType_DPU,
						Status: &nicopb.MachineStatus{AssociatedHostMachineId: &nicopb.MachineId{Id: "host-1"}},
					},
				}
			case nicopb.Forge_FindInstanceByMachineID_FullMethodName:
				response.(*nicopb.InstanceList).Instances = []*nicopb.Instance{{
					Id:     &nicopb.InstanceId{Value: "instance-1"},
					Config: &nicopb.InstanceConfig{Tenant: &nicopb.TenantConfig{TenantOrganizationId: "tenant-1"}},
				}}
			default:
				t.Fatalf("unexpected method %q", method)
			}
			return nil
		}),
	)
	if err != nil {
		t.Fatalf("create gRPC connection: %v", err)
	}
	client := &adminClient{connect: func() (*grpc.ClientConn, nicopb.ForgeClient, error) {
		return conn, nicopb.NewForgeClient(conn), nil
	}}
	t.Cleanup(func() { _ = client.Close() })

	req := DpuTargetRequest{
		HostMachineID: "host-1", DpuMachineID: "dpu-1",
		ExpectedInstanceID: "instance-1", ExpectedTenantID: "tenant-1",
		AcknowledgeAttachedInstance: true,
	}
	if err := client.ValidateDpuTarget(context.Background(), "site-1", req); err != nil {
		t.Fatalf("ValidateDpuTarget() with configured site default error = %v", err)
	}
	req.SiteID = "other-site"
	if err := client.ValidateDpuTarget(context.Background(), "site-1", req); err == nil {
		t.Fatal("ValidateDpuTarget() accepted a mismatched site")
	}
	req.SiteID = ""
	req.ExpectedTenantID = "other-tenant"
	if err := client.ValidateDpuTarget(context.Background(), "site-1", req); err == nil {
		t.Fatal("ValidateDpuTarget() accepted a changed tenant")
	}
}

func TestDpuReprovisionRestartActivityValidatesWithoutREST(t *testing.T) {
	var calls []string
	conn, err := grpc.NewClient(
		"passthrough:///unused",
		grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12})),
		grpc.WithUnaryInterceptor(func(_ context.Context, method string, request, response any, _ *grpc.ClientConn, _ grpc.UnaryInvoker, _ ...grpc.CallOption) error {
			calls = append(calls, method)
			switch method {
			case nicopb.Forge_FindMachinesByIds_FullMethodName:
				response.(*nicopb.MachineList).Machines = []*nicopb.Machine{
					{Id: &nicopb.MachineId{Id: "host-1"}, MachineType: nicopb.MachineType_HOST},
					{
						Id: &nicopb.MachineId{Id: "dpu-1"}, MachineType: nicopb.MachineType_DPU,
						Status: &nicopb.MachineStatus{AssociatedHostMachineId: &nicopb.MachineId{Id: "host-1"}},
					},
				}
			case nicopb.Forge_FindInstanceByMachineID_FullMethodName:
				response.(*nicopb.InstanceList).Instances = nil
			case nicopb.Forge_TriggerDpuReprovisioning_FullMethodName:
				got := request.(*nicopb.DpuReprovisioningRequest)
				if got.GetMachineId().GetId() != "host-1" || got.GetMode() != nicopb.DpuReprovisioningRequest_Restart {
					t.Errorf("reprovision request = %#v", got)
				}
			default:
				t.Fatalf("unexpected method %q", method)
			}
			return nil
		}),
	)
	if err != nil {
		t.Fatalf("create gRPC connection: %v", err)
	}
	client := &adminClient{connect: func() (*grpc.ClientConn, nicopb.ForgeClient, error) {
		return conn, nicopb.NewForgeClient(conn), nil
	}}
	t.Cleanup(func() { _ = client.Close() })

	a := &activities{
		dpuRemediationEnabled: true,
		halls:                 []dataHallEntry{{cluster: "dh1", siteID: "site-1", admin: client}},
	}
	result, err := executeTestActivity(t, a.DpuReprovisionRestartActivity, DpuReprovisionRestartArgs{
		DataHall: "dh1", MachineID: "host-1", DpuMachineID: "dpu-1",
	})
	if err != nil || result == nil || !result.Success {
		t.Fatalf("restart result = %#v, error = %v", result, err)
	}
	wantCalls := []string{
		nicopb.Forge_FindMachinesByIds_FullMethodName,
		nicopb.Forge_FindInstanceByMachineID_FullMethodName,
		nicopb.Forge_TriggerDpuReprovisioning_FullMethodName,
	}
	if !slices.Equal(calls, wantCalls) {
		t.Errorf("gRPC calls = %v, want %v", calls, wantCalls)
	}
}

func TestOptionalStringToString(t *testing.T) {
	if result := optionalStringToString(nil); result != "" {
		t.Fatalf("expected empty string, got: %v", result)
	}

	source := "test"
	if result := optionalStringToString(&source); result != source {
		t.Fatalf("expected %s string, got: %v", source, result)
	}
}

func TestReadStateReason(t *testing.T) {
	if got := readStateReason(nil); got != nil {
		t.Fatalf("expected nil for nil machine, got: %+v", got)
	}

	if got := readStateReason(&nicopb.Machine{}); got != nil {
		t.Fatalf("expected nil for machine with no state reason, got: %+v", got)
	}

	msg := "waiting on BMC"
	machine := &nicopb.Machine{
		StateReason: &nicopb.ControllerStateReason{
			Outcome:    nicopb.ControllerStateOutcome_WAIT,
			OutcomeMsg: &msg,
			SourceRef: &nicopb.ControllerStateSourceReference{
				File: "handler.go",
				Line: 42,
			},
		},
	}

	got := readStateReason(machine)
	if got == nil {
		t.Fatal("expected non-nil StateReason")
	}
	if got.Outcome != "Wait" {
		t.Errorf("Outcome = %q, want %q", got.Outcome, "Wait")
	}
	if got.OutcomeMsg != msg {
		t.Errorf("OutcomeMsg = %q, want %q", got.OutcomeMsg, msg)
	}
	if got.SourceRef == nil || got.SourceRef.File != "handler.go" || got.SourceRef.Line != 42 {
		t.Errorf("SourceRef = %+v, want file=handler.go line=42", got.SourceRef)
	}
}

func TestConvertStateSLA(t *testing.T) {
	got := convertStateSLA(nil)
	if got == nil || got.SLASeconds != 0 || got.TimeInStateAboveSLA {
		t.Errorf("nil sla: got %+v, want zero-value non-exceeded SLA", got)
	}

	got = convertStateSLA(&nicopb.StateSla{Sla: nil})
	if got == nil || got.SLASeconds != 0 || got.TimeInStateAboveSLA {
		t.Errorf("nil sla.Sla: got %+v, want zero-value non-exceeded SLA", got)
	}

	got = convertStateSLA(&nicopb.StateSla{
		Sla:                 &durationpb.Duration{Seconds: 3600},
		TimeInStateAboveSla: true,
	})
	if got == nil || got.SLASeconds != 3600 || !got.TimeInStateAboveSLA {
		t.Errorf("populated sla: got %+v, want SLASeconds=3600 TimeInStateAboveSLA=true", got)
	}
}

func TestReadMachineHealth(t *testing.T) {
	if got := readMachineHealth(nil); got != nil {
		t.Fatalf("expected nil for nil machine, got: %+v", got)
	}

	if got := readMachineHealth(&nicopb.Machine{}); got.Source != "unknown" {
		t.Fatalf("expected unkown source for machine with no health, got: %+v", got.Source)
	}

	target := "nic0"
	machine := &nicopb.Machine{
		Health: &nicopb.HealthReport{
			Source: "carbide",
			Alerts: []*nicopb.HealthProbeAlert{{
				Id:              "LinkDown",
				Target:          &target,
				Message:         "link is down",
				Classifications: []string{"PreventAllocations"},
			}},
		},
	}

	got := readMachineHealth(machine)
	if got == nil {
		t.Fatal("expected non-nil Health")
	}
	if got.Source != "carbide" {
		t.Errorf("Source = %q, want %q", got.Source, "carbide")
	}
	if len(got.Alerts) != 1 {
		t.Fatalf("Alerts = %+v, want 1 alert", got.Alerts)
	}
	if got.Alerts[0].Target != target {
		t.Errorf("Alerts[0].Target = %q, want %q", got.Alerts[0].Target, target)
	}
}

func TestTemplateToSource(t *testing.T) {
	if _, err := templateToSource("unknown-template"); err == nil {
		t.Fatal("expected error for unknown template")
	}

	source, err := templateToSource("host-update")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if source != "overrides.host-update" {
		t.Errorf("source = %q, want %q", source, "overrides.host-update")
	}
}
