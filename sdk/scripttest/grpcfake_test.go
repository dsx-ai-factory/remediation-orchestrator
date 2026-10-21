// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scripttest

import (
	"crypto/tls"
	"crypto/x509"
	"os"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/syntax"
)

func TestGRPCFake(t *testing.T) {
	e := &execution{Execution: Execution{Directory: t.TempDir()}}
	defer func() {
		for _, closer := range e.closers {
			closer()
		}
	}()
	newFake := func(routes string, kwargs ...starlark.Tuple) (*grpcFake, error) {
		thread := &starlark.Thread{}
		value, err := starlark.EvalOptions(&syntax.FileOptions{}, thread, "routes", routes, nil)
		if err != nil {
			t.Fatal(err)
		}
		fake, err := e.grpcFake(thread, nil, starlark.Tuple{value}, kwargs)
		if err != nil {
			return nil, err
		}
		return fake.(*grpcFake), nil
	}
	fake, err := newFake(`{"/grpc.health.v1.Health/Check": [{"json": {"status": "SERVING"}}, {"code": "NOT_FOUND", "message": "gone"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := grpc.NewClient(fake.listener.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	client := healthpb.NewHealthClient(conn)

	response, err := client.Check(t.Context(), &healthpb.HealthCheckRequest{Service: "api"})
	if err != nil || response.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("got %v, %v, want SERVING", response, err)
	}
	_, err = client.Check(t.Context(), &healthpb.HealthCheckRequest{Service: "api"})
	if got := status.Convert(err); got.Code() != codes.NotFound || got.Message() != "gone" {
		t.Fatalf("got %v, want NotFound gone", err)
	}
	_, err = client.List(t.Context(), &healthpb.HealthListRequest{})
	if status.Code(err) != codes.Unimplemented {
		t.Fatalf("got %v, want Unimplemented", err)
	}

	// tls=True serves mTLS, as the nico admin client dials it.
	secure, err := newFake(`{"/grpc.health.v1.Health/Check": [{"json": {"status": "SERVING"}}]}`, starlark.Tuple{starlark.String("tls"), starlark.True})
	if err != nil {
		t.Fatal(err)
	}
	attr := func(name string) string {
		value, attrErr := secure.Attr(name)
		if attrErr != nil {
			t.Fatal(attrErr)
		}
		text, _ := starlark.AsString(value)
		return text
	}
	rootPEM, err := os.ReadFile(attr("ca_path"))
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(rootPEM)
	clientCert, err := tls.LoadX509KeyPair(attr("client_cert_path"), attr("client_key_path"))
	if err != nil {
		t.Fatal(err)
	}
	for name, certificates := range map[string][]tls.Certificate{"with a client certificate": {clientCert}, "without one": nil} {
		conn, err := grpc.NewClient(attr("address"), grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{RootCAs: roots, ServerName: "localhost", Certificates: certificates})))
		if err != nil {
			t.Fatal(err)
		}
		_, err = healthpb.NewHealthClient(conn).Check(t.Context(), &healthpb.HealthCheckRequest{})
		conn.Close()
		if (err == nil) != (certificates != nil) {
			t.Errorf("%s: got %v", name, err)
		}
	}

	for routes, want := range map[string]string{
		`{"grpc.health.v1.Health/Check": [{"json": {}}]}`:                       "must be",
		`{"/grpc.health.v1.Missing/Check": [{"json": {}}]}`:                     "no gRPC service",
		`{"/grpc.health.v1.Health/Missing": [{"json": {}}]}`:                    "has no method",
		`{"/grpc.health.v1.Health/Check": [{"json": {"bogus": 1}}]}`:            "json does not fit",
		`{"/grpc.health.v1.Health/Check": [{"code": "OK"}]}`:                    "not a gRPC error code name",
		`{"/grpc.health.v1.Health/Check": [{"json": {}, "code": "NOT_FOUND"}]}`: "json or code, not both",
		`{"/grpc.health.v1.Health/Check": [{"json": {}, "message": "gone"}]}`:   "message goes with code",
	} {
		if _, err := newFake(routes); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", routes, err, want)
		}
	}
}
