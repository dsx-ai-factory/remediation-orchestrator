// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package tenantcontext provides Temporal context propagation for tenant identity.
// This allows tenant information to flow from workflows to activities via Temporal headers.
package tenantcontext

import (
	"context"
	"fmt"
	"log/slog"

	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
)

type contextKey string

const (
	tenantUUIDContextKey contextKey = "tenant_uuid"
	tenantIDContextKey   contextKey = "tenant_id"
	// configRefContextKey carries a pinned tenant config version (a
	// tenant.ConfigRef value) so module activities build their modules from that
	// config rather than the tenant's active config. Set only for onboarding
	// smoke tests; absent otherwise (so normal workflows resolve the active
	// config unchanged).
	configRefContextKey contextKey = "config_ref"
)

const (
	tenantUUIDHeaderKey = "tenant-uuid"
	tenantIDHeaderKey   = "tenant-id"
	configRefHeaderKey  = "config-ref"
)

// Propagator implements workflow.ContextPropagator for tenant identity.
// It propagates tenant UUID and tenant ID from workflow context to activity context via Temporal headers.
type Propagator struct{}

// NewPropagator creates a new tenant context propagator.
func NewPropagator() *Propagator {
	return &Propagator{}
}

// InjectFromWorkflow injects tenant identity from workflow context into headers.
func (p *Propagator) InjectFromWorkflow(ctx workflow.Context, writer workflow.HeaderWriter) error {
	if err := injectWorkflowValue(ctx, writer, tenantUUIDContextKey, tenantUUIDHeaderKey, "tenant UUID"); err != nil {
		return err
	}
	if err := injectWorkflowValue(ctx, writer, tenantIDContextKey, tenantIDHeaderKey, "tenant ID"); err != nil {
		return err
	}
	return injectWorkflowConfigRef(ctx, writer)
}

// Extract extracts tenant identity from headers into activity context.
func (p *Propagator) Extract(ctx context.Context, reader workflow.HeaderReader) (context.Context, error) {
	tenantUUID := stringFromHeader(reader, tenantUUIDHeaderKey, "tenant UUID")
	if tenantUUID != "" {
		ctx = context.WithValue(ctx, tenantUUIDContextKey, tenantUUID)
	}
	tenantID := stringFromHeader(reader, tenantIDHeaderKey, "tenant ID")
	if tenantID != "" {
		ctx = context.WithValue(ctx, tenantIDContextKey, tenantID)
	}
	if ref, ok := configRefFromHeader(reader); ok {
		ctx = context.WithValue(ctx, configRefContextKey, ref)
	}
	return ctx, nil
}

// Inject injects tenant identity from a standard context into Temporal headers.
// Called when starting a workflow from a non-workflow context (e.g. HTTP handler, activity).
func (p *Propagator) Inject(ctx context.Context, writer workflow.HeaderWriter) error {
	if err := injectValue(ctx, writer, tenantUUIDContextKey, tenantUUIDHeaderKey, "tenant UUID"); err != nil {
		return err
	}
	// ConfigRef is intentionally NOT injected from a standard context. A pinned
	// ref propagates workflow->activity (and workflow->child) via
	// InjectFromWorkflow; injecting it here would let an activity that carries an
	// inherited ref (e.g. the executeWorkflow activity behind
	// ExecuteWorkflowFromWorkflow) leak it into a workflow it starts, so that
	// workflow's activities would resolve the inherited draft config even though
	// its own request pinned none. New workflows must pin via their request.
	return injectValue(ctx, writer, tenantIDContextKey, tenantIDHeaderKey, "tenant ID")
}

// ExtractToWorkflow extracts tenant identity from headers into a workflow context.
// Called when a workflow starts (from client, child workflow, or Continue-As-New).
func (p *Propagator) ExtractToWorkflow(ctx workflow.Context, reader workflow.HeaderReader) (workflow.Context, error) {
	tenantUUID := stringFromWorkflowHeader(ctx, reader, tenantUUIDHeaderKey, "tenant UUID")
	if tenantUUID == "" {
		tenantUUID = TenantUUIDFromWorkflowMemo(workflow.GetInfo(ctx).Memo)
	}
	if tenantUUID != "" {
		ctx = workflow.WithValue(ctx, tenantUUIDContextKey, tenantUUID)
	}
	tenantID := stringFromWorkflowHeader(ctx, reader, tenantIDHeaderKey, "tenant ID")
	if tenantID == "" {
		tenantID = TenantIDFromWorkflowMemo(workflow.GetInfo(ctx).Memo)
	}
	if tenantID != "" {
		ctx = workflow.WithValue(ctx, tenantIDContextKey, tenantID)
	}
	if ref, ok := configRefFromWorkflowHeader(ctx, reader); ok {
		ctx = workflow.WithValue(ctx, configRefContextKey, ref)
	}
	return ctx, nil
}

// WithTenantUUID returns a new workflow context with the tenant UUID set.
// Call this in your workflow to set the tenant UUID that will be propagated to activities.
func WithTenantUUID(ctx workflow.Context, tenantUUID string) workflow.Context {
	return workflow.WithValue(ctx, tenantUUIDContextKey, tenantUUID)
}

// WithTenantID returns a new workflow context with the tenant ID set.
func WithTenantID(ctx workflow.Context, tenantID string) workflow.Context {
	return workflow.WithValue(ctx, tenantIDContextKey, tenantID)
}

// WithConfigRef returns a workflow context carrying a pinned tenant config
// version so module activities scheduled by the workflow build their modules
// from that config. A zero ref is a no-op, leaving activities to resolve the
// tenant's active config as usual.
func WithConfigRef(ctx workflow.Context, ref tenant.ConfigRef) workflow.Context {
	if ref.IsZero() {
		return ctx
	}
	return workflow.WithValue(ctx, configRefContextKey, ref)
}

// ConfigRefFromActivityContext extracts a pinned tenant config ref propagated to
// an activity, or the zero ConfigRef when none was pinned.
func ConfigRefFromActivityContext(ctx context.Context) tenant.ConfigRef {
	ref, _ := ctx.Value(configRefContextKey).(tenant.ConfigRef)
	return ref
}

// WithTenantUUIDInContext returns a new standard context with the tenant UUID set.
// Use this before calling client.ExecuteWorkflow so the propagator can inject it into headers.
func WithTenantUUIDInContext(ctx context.Context, tenantUUID string) context.Context {
	return context.WithValue(ctx, tenantUUIDContextKey, tenantUUID)
}

// WithTenantIDInContext returns a new standard context with the tenant ID set.
func WithTenantIDInContext(ctx context.Context, tenantID string) context.Context {
	return context.WithValue(ctx, tenantIDContextKey, tenantID)
}

// FromActivityContext extracts the tenant UUID from a Temporal activity context.
// Use this in activities to get the tenant UUID propagated from the parent workflow.
func FromActivityContext(ctx context.Context) string {
	tenantUUID, _ := ctx.Value(tenantUUIDContextKey).(string)
	return tenantUUID
}

// TenantIDFromActivityContext extracts the tenant ID from a Temporal activity context.
func TenantIDFromActivityContext(ctx context.Context) string {
	tenantID, _ := ctx.Value(tenantIDContextKey).(string)
	return tenantID
}

// FromWorkflowContext extracts the tenant UUID from a workflow context.
// Use this when formatting activity names in workflow code.
func FromWorkflowContext(ctx workflow.Context) string {
	tenantUUID, _ := ctx.Value(tenantUUIDContextKey).(string)
	return tenantUUID
}

// TenantIDFromWorkflowContext extracts the tenant ID from a workflow context.
func TenantIDFromWorkflowContext(ctx workflow.Context) string {
	tenantID, _ := ctx.Value(tenantIDContextKey).(string)
	return tenantID
}

func injectWorkflowValue(ctx workflow.Context, writer workflow.HeaderWriter, key contextKey, headerKey, name string) error {
	value, ok := ctx.Value(key).(string)
	if !ok || value == "" {
		return nil
	}
	return writeHeaderValue(writer, headerKey, name, value)
}

func injectValue(ctx context.Context, writer workflow.HeaderWriter, key contextKey, headerKey, name string) error {
	value, ok := ctx.Value(key).(string)
	if !ok || value == "" {
		return nil
	}
	return writeHeaderValue(writer, headerKey, name, value)
}

func writeHeaderValue(writer workflow.HeaderWriter, headerKey, name, value string) error {
	payload, err := converter.GetDefaultDataConverter().ToPayload(value)
	if err != nil {
		return fmt.Errorf("failed to convert %s to payload: %w", name, err)
	}
	writer.Set(headerKey, payload)
	return nil
}

func stringFromHeader(reader workflow.HeaderReader, headerKey, name string) string {
	payload, ok := reader.Get(headerKey)
	if !ok {
		return ""
	}
	var value string
	if err := converter.GetDefaultDataConverter().FromPayload(payload, &value); err != nil {
		slog.Warn("failed to deserialize "+name+" from Temporal header", "error", err)
		return ""
	}
	return value
}

func stringFromWorkflowHeader(ctx workflow.Context, reader workflow.HeaderReader, headerKey, name string) string {
	payload, ok := reader.Get(headerKey)
	if !ok {
		return ""
	}
	var value string
	if err := converter.GetDefaultDataConverter().FromPayload(payload, &value); err != nil {
		workflow.GetLogger(ctx).Warn("failed to deserialize "+name+" from Temporal header", "error", err)
		return ""
	}
	return value
}

// injectWorkflowConfigRef serializes a pinned ConfigRef as a single header
// payload. A zero ref is skipped so non-smoke workflows carry no config header.
func injectWorkflowConfigRef(ctx workflow.Context, writer workflow.HeaderWriter) error {
	ref, ok := ctx.Value(configRefContextKey).(tenant.ConfigRef)
	if !ok || ref.IsZero() {
		return nil
	}
	payload, err := converter.GetDefaultDataConverter().ToPayload(ref)
	if err != nil {
		return fmt.Errorf("failed to convert config ref to payload: %w", err)
	}
	writer.Set(configRefHeaderKey, payload)
	return nil
}

func configRefFromHeader(reader workflow.HeaderReader) (tenant.ConfigRef, bool) {
	payload, ok := reader.Get(configRefHeaderKey)
	if !ok {
		return tenant.ConfigRef{}, false
	}
	var ref tenant.ConfigRef
	if err := converter.GetDefaultDataConverter().FromPayload(payload, &ref); err != nil {
		slog.Warn("failed to deserialize config ref from Temporal header", "error", err)
		return tenant.ConfigRef{}, false
	}
	return ref, true
}

func configRefFromWorkflowHeader(ctx workflow.Context, reader workflow.HeaderReader) (tenant.ConfigRef, bool) {
	payload, ok := reader.Get(configRefHeaderKey)
	if !ok {
		return tenant.ConfigRef{}, false
	}
	var ref tenant.ConfigRef
	if err := converter.GetDefaultDataConverter().FromPayload(payload, &ref); err != nil {
		workflow.GetLogger(ctx).Warn("failed to deserialize config ref from Temporal header", "error", err)
		return tenant.ConfigRef{}, false
	}
	return ref, true
}

var _ workflow.ContextPropagator = (*Propagator)(nil)
