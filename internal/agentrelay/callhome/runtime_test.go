// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package callhome

import (
	"context"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"google.golang.org/grpc"
)

type runtimeSessionRepository struct {
	*fakeSessionStore
	fakeSessionLookup
}

func TestRuntimeRegistersAgentAndReplicaServices(t *testing.T) {
	runtime, err := NewRuntime(RuntimeConfig{
		Store:                 runtimeSessionRepository{fakeSessionStore: &fakeSessionStore{}},
		IdentityResolver:      IdentityResolverFunc(func(context.Context) (AgentIdentity, error) { return AgentIdentity{}, nil }),
		ReplicaClientResolver: staticReplicaResolver{},
		ReplicaAuthorizer:     allowReplicaAuthorizer{},
		ReplicaID:             "replica-one",
		HeartbeatInterval:     time.Second,
		LeaseDuration:         3 * time.Second,
		OperationTimeout:      time.Minute,
		Logger:                slogt.New(t),
	})
	if err != nil {
		t.Fatalf("NewRuntime() error = %v", err)
	}
	server := grpc.NewServer()
	runtime.RegisterServices(server)
	services := server.GetServiceInfo()
	if _, ok := services["maestro.agentrelay.callhome.v1.AgentCallHome"]; !ok {
		t.Fatalf("registered services = %v, missing AgentCallHome", services)
	}
	if _, ok := services["maestro.agentrelay.callhome.v1.MaestroReplicaRelay"]; !ok {
		t.Fatalf("registered services = %v, missing MaestroReplicaRelay", services)
	}
}

func TestRuntimeRejectsMissingSecurityDependencies(t *testing.T) {
	_, err := NewRuntime(RuntimeConfig{
		Store:             runtimeSessionRepository{fakeSessionStore: &fakeSessionStore{}},
		ReplicaID:         "replica-one",
		OperationTimeout:  time.Minute,
		LeaseDuration:     3 * time.Second,
		HeartbeatInterval: time.Second,
		Logger:            slogt.New(t),
	})
	if err == nil {
		t.Fatal("NewRuntime() error = nil")
	}
}
