// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package nexusidentity carries the calling tenant to module services over
// Nexus.
//
// A module service scopes its work by the tenant it finds in the Nexus
// headers, so those headers are a trust boundary. Only this package writes
// them, from the workflow's own tenant context. A script builds a call's
// arguments but never its headers, so it cannot claim to be another tenant.
package nexusidentity

import (
	nexusrpc "github.com/nexus-rpc/sdk-go/nexus"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// Header keys carrying caller identity to a module service.
//
// A module service reads these, so renaming one breaks every deployed service.
// Nexus lowercases header keys, so these must already be lowercase to survive
// a round trip.
const (
	KeyTenantID   = "maestro-tenant-id"
	KeyTenantUUID = "maestro-tenant-uuid"
	KeyWorkflowID = "maestro-workflow-id"
	KeyRunID      = "maestro-run-id"
)

// Caller identifies the Remediation Orchestrator workflow that invoked an
// operation.
//
// It travels in Nexus headers rather than in the operation input because a
// script can build the input but cannot write workflow headers.
//
// Never put a secret here: headers are recorded in workflow history.
type Caller struct {
	TenantID   string
	TenantUUID string
	WorkflowID string
	RunID      string
}

// FromWorkflow is the caller a workflow's Nexus operations are made on behalf
// of.
func FromWorkflow(ctx workflow.Context) Caller {
	info := workflow.GetInfo(ctx)
	tenantIdentity := tenantcontext.ExecutionTenantIdentityFromWorkflowContext(ctx)
	return Caller{
		TenantID:   tenantIdentity.TenantID,
		TenantUUID: tenantIdentity.TenantUUID,
		WorkflowID: info.WorkflowExecution.ID,
		RunID:      info.WorkflowExecution.RunID,
	}
}

// Write stamps the caller onto a header map, replacing whatever the keys held
// and omitting empty values, so a reader can tell "absent" from "empty string".
//
// Assignments are spelled out rather than looped because this runs on the
// workflow path, where map iteration order is non-deterministic and Temporal's
// workflowcheck analyzer rejects it.
func Write(h nexusrpc.Header, c Caller) {
	set(h, KeyTenantID, c.TenantID)
	set(h, KeyTenantUUID, c.TenantUUID)
	set(h, KeyWorkflowID, c.WorkflowID)
	set(h, KeyRunID, c.RunID)
}

func set(h nexusrpc.Header, key, value string) {
	delete(h, key)
	if value != "" {
		h[key] = value
	}
}

// Read returns the identity stamped on an operation's header, as a module
// service sees it.
func Read(h nexusrpc.Header) Caller {
	return Caller{
		TenantID:   h.Get(KeyTenantID),
		TenantUUID: h.Get(KeyTenantUUID),
		WorkflowID: h.Get(KeyWorkflowID),
		RunID:      h.Get(KeyRunID),
	}
}

// Interceptor stamps the caller onto every outgoing Nexus operation.
//
// This has to be an interceptor because workflow.NexusOperationOptions has no
// header field: the SDK only exposes headers to the interceptor chain. That is
// the property the design relies on, since it also means a script cannot reach
// them.
type Interceptor struct {
	interceptor.WorkerInterceptorBase
}

// NewInterceptor creates the worker interceptor that propagates execution tenant
// identity to Nexus services. Install it in the worker interceptor chain.
func NewInterceptor() *Interceptor {
	return &Interceptor{}
}

// InterceptWorkflow installs caller-header propagation on workflow Nexus commands.
func (i *Interceptor) InterceptWorkflow(
	ctx workflow.Context,
	next interceptor.WorkflowInboundInterceptor,
) interceptor.WorkflowInboundInterceptor {
	inbound := &inboundInterceptor{}
	inbound.Next = next
	return inbound
}

type inboundInterceptor struct {
	interceptor.WorkflowInboundInterceptorBase
}

func (i *inboundInterceptor) Init(outbound interceptor.WorkflowOutboundInterceptor) error {
	o := &outboundInterceptor{}
	o.Next = outbound
	return i.Next.Init(o)
}

type outboundInterceptor struct {
	interceptor.WorkflowOutboundInterceptorBase
}

func (i *outboundInterceptor) ExecuteNexusOperation(
	ctx workflow.Context,
	input interceptor.ExecuteNexusOperationInput,
) workflow.NexusOperationFuture {
	if input.NexusHeader == nil {
		input.NexusHeader = map[string]string{}
	}
	// Write replaces rather than merges: whatever was already on the header, the
	// workflow context is the only authority on who is calling.
	Write(input.NexusHeader, FromWorkflow(ctx))
	return i.Next.ExecuteNexusOperation(ctx, input)
}
