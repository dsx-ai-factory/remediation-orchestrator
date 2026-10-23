// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"

	"go.temporal.io/sdk/workflow"
)

type contextKey struct{}

func WithIdentity(ctx context.Context, id Identity) context.Context {
	return context.WithValue(ctx, contextKey{}, id)
}

func WithIdentityInWorkflow(ctx workflow.Context, id Identity) workflow.Context {
	return workflow.WithValue(ctx, contextKey{}, id)
}

func FromContext(ctx context.Context) Identity {
	id, _ := ctx.Value(contextKey{}).(Identity)
	return id
}

func FromWorkflowContext(ctx workflow.Context) Identity {
	id, _ := ctx.Value(contextKey{}).(Identity)
	return id
}
