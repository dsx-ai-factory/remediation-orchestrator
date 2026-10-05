// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package identity

import (
	"context"
	"fmt"
	"log/slog"

	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/workflow"
)

const headerKey = "identity"

// Propagator carries Identity across workflow/activity boundaries via Temporal
// headers. Shape mirrors tenantcontext.Propagator so both run side-by-side.
type Propagator struct{}

func NewPropagator() *Propagator { return &Propagator{} }

func (p *Propagator) InjectFromWorkflow(ctx workflow.Context, writer workflow.HeaderWriter) error {
	id, ok := ctx.Value(contextKey{}).(Identity)
	if !ok || !id.Valid() {
		return nil
	}
	payload, err := converter.GetDefaultDataConverter().ToPayload(id)
	if err != nil {
		return fmt.Errorf("failed to convert identity to payload: %w", err)
	}
	writer.Set(headerKey, payload)
	return nil
}

func (p *Propagator) Extract(ctx context.Context, reader workflow.HeaderReader) (context.Context, error) {
	if payload, ok := reader.Get(headerKey); ok {
		var id Identity
		if err := converter.GetDefaultDataConverter().FromPayload(payload, &id); err != nil {
			slog.Warn("failed to deserialize identity from Temporal header", "error", err)
			return ctx, nil
		}
		if id.Valid() {
			ctx = context.WithValue(ctx, contextKey{}, id)
		}
	}
	return ctx, nil
}

func (p *Propagator) Inject(ctx context.Context, writer workflow.HeaderWriter) error {
	id, ok := ctx.Value(contextKey{}).(Identity)
	if !ok || !id.Valid() {
		return nil
	}
	payload, err := converter.GetDefaultDataConverter().ToPayload(id)
	if err != nil {
		return fmt.Errorf("failed to convert identity to payload: %w", err)
	}
	writer.Set(headerKey, payload)
	return nil
}

func (p *Propagator) ExtractToWorkflow(ctx workflow.Context, reader workflow.HeaderReader) (workflow.Context, error) {
	if payload, ok := reader.Get(headerKey); ok {
		var id Identity
		if err := converter.GetDefaultDataConverter().FromPayload(payload, &id); err != nil {
			workflow.GetLogger(ctx).Warn("failed to deserialize identity from Temporal header", "error", err)
			return ctx, nil
		}
		if id.Valid() {
			ctx = workflow.WithValue(ctx, contextKey{}, id)
		}
	}
	return ctx, nil
}

var _ workflow.ContextPropagator = (*Propagator)(nil)
