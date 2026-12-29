// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nicogrpc

import (
	"slices"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico/common"
	gen "github.com/dsx-ai-factory/remediation-orchestrator/modules/nico/grpc/gen"
)

// ModuleOption configures Module construction.
type ModuleOption func(*Module)

// WithMethodSpecs overrides the one-request, one-response gRPC methods exposed by the module.
func WithMethodSpecs(specs []gen.MethodSpec) ModuleOption {
	return func(module *Module) {
		module.methodSpecs = slices.Clone(specs)
	}
}

// WithServiceMetadata overrides the schema metadata reported by the module.
func WithServiceMetadata(serviceName, sourceRevision string, skippedStreamingMethods []string) ModuleOption {
	return func(module *Module) {
		module.serviceName = serviceName
		module.sourceRevision = sourceRevision
		module.skippedStreamingMethods = slices.Clone(skippedStreamingMethods)
	}
}

// WithRequestTimeout sets the maximum time spent on one NICo gRPC request.
func WithRequestTimeout(timeout time.Duration) ModuleOption {
	return func(module *Module) {
		module.requestTimeout = timeout
	}
}

// WithRedactor sets the response field policy for this module.
func WithRedactor(redactor common.Redactor) ModuleOption {
	return func(m *Module) { m.redactor = redactor }
}
