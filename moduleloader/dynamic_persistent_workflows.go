// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package moduleloader

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"sync"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"go.temporal.io/sdk/client"
)

// dynamicPersistentWorkflows belongs to one cached live module build. Only
// explicitly opted-in declarations run; constructing metadata never starts them.
type dynamicPersistentWorkflows struct {
	mu      sync.Mutex
	pending []temporalutil.PersistentWorkflowSpec
}

func collectDynamicPersistentWorkflows(mods map[string]scriptrt.Module) *dynamicPersistentWorkflows {
	out := &dynamicPersistentWorkflows{}
	for _, name := range slices.Sorted(maps.Keys(mods)) {
		if provider, ok := mods[name].(persistentWorkflowProvider); ok {
			for _, spec := range provider.PersistentWorkflowSpecs() {
				if spec.StartOnDynamicLoad && !spec.RegisterOnly {
					out.pending = append(out.pending, spec)
				}
			}
		}
	}
	return out
}

// apply retries failed startup on later live accesses without preventing module
// routes, including database-only administration, from remaining available.
func (p *dynamicPersistentWorkflows) apply(ctx context.Context, tc client.Client, queue string, logger *slog.Logger) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pending = slices.DeleteFunc(p.pending, func(spec temporalutil.PersistentWorkflowSpec) bool {
		if err := temporalutil.StartOrSignalGlobalPersistentWorkflow(ctx, tc, queue, spec); err != nil {
			if logger == nil {
				logger = slog.Default()
			}
			logger.Warn("start dynamic module persistent workflow", "workflow", spec.WorkflowID, "error", err)
			return false
		}
		return true
	})
}
