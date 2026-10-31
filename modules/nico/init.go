// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nico

import (
	"sync/atomic"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// processCallHomeDispatcher is the router SetCallHomeDispatcher installs. The
// process sets it once at startup and tenant builds read it concurrently,
// hence the atomic.
var processCallHomeDispatcher atomic.Pointer[CallHomeDispatcher]

// SetCallHomeDispatcher gives every nico module the process's Agent call-home
// router. There is one router per process, behind one listener, so it lives
// here instead of on modules.Infra. Call it before any loader builds modules.
// Without it, a build that runs activities for a call-home data hall fails
// with "Agent call-home dispatcher is required".
func SetCallHomeDispatcher(d CallHomeDispatcher) {
	processCallHomeDispatcher.Store(&d)
}

// installedCallHomeDispatcher returns the installed router, or nil when the
// process never set one.
func installedCallHomeDispatcher() CallHomeDispatcher {
	if d := processCallHomeDispatcher.Load(); d != nil {
		return *d
	}
	return nil
}

func init() {
	modules.RegisterConstruct("nico", func(cfg *ModuleConfig, _ *modules.Loader, infra modules.Infra, w worker.Worker) (scriptrt.Module, error) {
		return construct(cfg, infra, w, installedCallHomeDispatcher())
	})
}

// construct takes the dispatcher as an argument so tests can pick one without
// touching the process-wide router.
func construct(cfg *ModuleConfig, infra modules.Infra, w worker.Worker, dispatcher CallHomeDispatcher) (*Module, error) {
	opts := []ModuleOption{WithTenantWorkflowExecutor(infra.TenantWorkflowExecutor)}
	switch {
	case dispatcher != nil:
		opts = append(opts, WithCallHomeDispatcher(dispatcher))
	case infra.MetadataOnly:
		// A metadata-only build never sends a request, so it needs no router.
		opts = append(opts, WithCallHomeBindingsOnly())
	}
	return NewModule(cfg, w, opts...)
}
