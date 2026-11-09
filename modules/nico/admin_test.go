// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nico

import (
	"context"
	"crypto/tls"
	"errors"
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
