// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// This file defines the screentest pipeline catalog: the registered pipeline
// scopes allowed to own pipeline-scoped mutable state. A registered screentest
// pipeline is identified by its script name and entrypoint name. Keeping this
// catalog in the pipeline package prevents Starlark wrappers, UI code, and
// store validation from duplicating those identity strings
package pipeline

import (
	"fmt"
	"strings"
	"sync"
)

// PipelineID is the stable catalog key, independent of run-selection tags.
type PipelineID string

const (
	// PipelineTouchless is the current touchless screentest pipeline.
	PipelineTouchless PipelineID = "touchless"
	// PipelineTouchlessV3 is the temporary v3 canary scope.
	PipelineTouchlessV3 PipelineID = "touchless-v3"
	// PipelineTouchlessSpecTesting is the spec-driven pipeline under test
	PipelineTouchlessSpecTesting PipelineID = "touchless-spec-testing"

	// E2ETouchlessPipelineTag selects runs that contribute to Touchless pipelines.
	E2ETouchlessPipelineTag = "e2e_touchless_pipeline"
	// MainPipelineTag selects runs launched by the production Touchless pipeline.
	MainPipelineTag = "main"
	// E2EV3CanaryTag selects runs launched by the Touchless v3 pipeline.
	E2EV3CanaryTag = "e2e_v3_canary"
	// E2ETouchlessSpecPipelineTag selects runs launched by the spec-driven pipeline
	E2ETouchlessSpecPipelineTag = "e2e_touchless_spec_pipeline"

	// TouchlessPipelineScriptName and TouchlessPipelineEntrypointName identify
	// the registered touchless pipeline scope
	TouchlessPipelineScriptName               = "e2e_touchless_pipeline.star"
	TouchlessPipelineEntrypointName           = "pipeline_main_live"
	TouchlessPipelineV3CanaryEntrypointName   = "pipeline_main_v3_canary"
	TouchlessPipelineSpecEntrypointName       = "pipeline_spec_main"
	TouchlessPipelineSpecDryRunEntrypointName = "pipeline_spec_dry_run"
)

// RegisteredPipeline describes a screentest pipeline and the metadata its
// consumers need to select its runs and present it to operators.
type RegisteredPipeline struct {
	ID          PipelineID
	Label       string
	Description string
	Help        string
	// RunSelectionTags must all match for a run to contribute to this pipeline.
	RunSelectionTags      []string
	Scope                 PipelineScope
	IncludesPipelineState bool
	SupportsResetHistory  bool
	// DryRunEntrypoints run under Scope so a dry run previews exactly what
	// the pipeline would do; they are never scopes of their own
	DryRunEntrypoints []string
}

// TouchlessPipelineScope returns the registered scope for the touchless pipeline
func TouchlessPipelineScope() PipelineScope {
	return PipelineScope{
		ScriptName:     TouchlessPipelineScriptName,
		EntrypointName: TouchlessPipelineEntrypointName,
	}
}

// TouchlessPipelineV3CanaryScope returns the temporary v3 canary scope.
func TouchlessPipelineV3CanaryScope() PipelineScope {
	return PipelineScope{
		ScriptName:     TouchlessPipelineScriptName,
		EntrypointName: TouchlessPipelineV3CanaryEntrypointName,
	}
}

// TouchlessPipelineSpecScope returns the spec-driven pipeline's scope
func TouchlessPipelineSpecScope() PipelineScope {
	return PipelineScope{
		ScriptName:     TouchlessPipelineScriptName,
		EntrypointName: TouchlessPipelineSpecEntrypointName,
	}
}

// RegisteredPipelines returns the catalog of pipeline scopes recognized by
// screentest pipeline-scoped update APIs
func RegisteredPipelines() []RegisteredPipeline {
	return []RegisteredPipeline{
		{
			ID:                    PipelineTouchless,
			Label:                 "Touchless",
			Description:           "Showing Touchless pipeline runs.",
			Help:                  "Production Touchless pipeline runs, using only its pipeline resets.",
			RunSelectionTags:      []string{E2ETouchlessPipelineTag, MainPipelineTag},
			Scope:                 TouchlessPipelineScope(),
			IncludesPipelineState: true,
			SupportsResetHistory:  true,
		},
		{
			ID:                    PipelineTouchlessV3,
			Label:                 "Touchless v3",
			Description:           "Showing Touchless v3 pipeline runs.",
			Help:                  "Touchless v3 pipeline runs, using only v3 pipeline resets.",
			RunSelectionTags:      []string{E2ETouchlessPipelineTag, E2EV3CanaryTag},
			Scope:                 TouchlessPipelineV3CanaryScope(),
			IncludesPipelineState: true,
			SupportsResetHistory:  true,
		},
		{
			ID:                    PipelineTouchlessSpecTesting,
			Label:                 "Touchless spec (testing)",
			Description:           "Showing Touchless spec pipeline runs.",
			Help:                  "Spec-driven Touchless pipeline runs under test, using only its pipeline resets.",
			RunSelectionTags:      []string{E2ETouchlessSpecPipelineTag},
			Scope:                 TouchlessPipelineSpecScope(),
			IncludesPipelineState: true,
			SupportsResetHistory:  true,
			DryRunEntrypoints:     []string{TouchlessPipelineSpecDryRunEntrypointName},
		},
	}
}

// IsRegisteredPipelineScope reports whether scope is in the screentest pipeline catalog
func IsRegisteredPipelineScope(scope PipelineScope) bool {
	_, registered := PipelineIDForScope(scope)
	return registered
}

func validateRegisteredPipelineScope(scope PipelineScope) error {
	if IsRegisteredPipelineScope(scope) {
		return nil
	}

	known := make([]string, 0, len(RegisteredPipelines()))
	for _, pipeline := range RegisteredPipelines() {
		known = append(known, fmt.Sprintf("%s=%s/%s", pipeline.ID, pipeline.Scope.ScriptName, pipeline.Scope.EntrypointName))
	}
	return fmt.Errorf("unregistered pipeline scope %s/%s; known scopes: %s", scope.ScriptName, scope.EntrypointName, strings.Join(known, ", "))
}

// pipelineIDsByScope memoizes the catalog reshaped for ID lookup: the catalog
// is a fixed compile-time list, so the map is built once
var pipelineIDsByScope = sync.OnceValue(func() map[PipelineScope]PipelineID {
	entries := RegisteredPipelines()
	ids := make(map[PipelineScope]PipelineID, len(entries))
	for _, entry := range entries {
		ids[entry.Scope] = entry.ID
	}
	return ids
})

// PipelineIDForScope returns the catalog ID for scope and whether it is
// registered
func PipelineIDForScope(scope PipelineScope) (PipelineID, bool) {
	id, ok := pipelineIDsByScope()[scope]
	return id, ok
}
