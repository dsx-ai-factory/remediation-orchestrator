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
