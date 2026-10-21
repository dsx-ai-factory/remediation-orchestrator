// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptbundleplan

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptbundle"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptbundlerelease"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptruntimedigest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

// Planner performs server-authoritative validation and diffing without writes.
type Planner struct {
	stateReader    StateReader
	runtimeBuilder RuntimeBuilder
}

// New returns a read-only bundle planner.
func New(stateReader StateReader, runtimeBuilder RuntimeBuilder) *Planner {
	return &Planner{stateReader: stateReader, runtimeBuilder: runtimeBuilder}
}

// Plan validates an exact candidate, including deliberate removals by an editor.
func (p *Planner) Plan(
	ctx context.Context,
	target Target,
	payload scriptbundle.ScriptBundlePayload,
) (*Plan, error) {
	return p.plan(ctx, target, payload, false)
}

// PlanUpload preserves omitted live scripts before validating an uploaded bundle,
// unless the tenant config sets uploads_remove_omitted_scripts.
func (p *Planner) PlanUpload(
	ctx context.Context,
	target Target,
	payload scriptbundle.ScriptBundlePayload,
) (*Plan, error) {
	return p.plan(ctx, target, payload, true)
}

func (p *Planner) plan(
	ctx context.Context,
	target Target,
	payload scriptbundle.ScriptBundlePayload,
	preserveOmitted bool,
) (*Plan, error) {
	// Revalidate the payload so server results never rely on client validation.
	bundle, err := scriptbundle.Validate(ctx, payload)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("%w: %v", ErrInvalidBundle, err)
	}

	// Read generation, runtime config, and visible scripts from one consistent snapshot.
	snapshot, err := p.stateReader.ReadBundleSnapshot(ctx, target.TenantUUID)
	if err != nil {
		return nil, fmt.Errorf("read tenant script state: %w", err)
	}
	if snapshot.ConfigTOML == nil {
		return nil, fmt.Errorf("%w: tenant has no active configuration", ErrInvalidRuntime)
	}
	var config tenant.ParsedConfig
	if _, err = toml.Decode(*snapshot.ConfigTOML, &config); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidRuntime, err)
	}
	if preserveOmitted && !config.UploadsRemoveOmittedScripts {
		bundle, err = scriptbundle.PreserveOmitted(ctx, bundle, snapshot.Scripts)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			return nil, fmt.Errorf("%w: %v", ErrInvalidBundle, err)
		}
	}

	// Derive identity and compatibility from the same snapshotted runtime config.
	runtimeDigestBytes, err := scriptruntimedigest.Compute(*snapshot.ConfigTOML)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidRuntime, err)
	}
	runtimeDigest := scriptbundle.Digest(fmt.Sprintf("%x", runtimeDigestBytes))
	runtime, err := p.runtimeBuilder(ctx, target.TenantUUID, *snapshot.ConfigTOML)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("%w: %v", ErrInvalidRuntime, err)
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}

	// Initialize a valid plan; compatibility checks may add diagnostics below.
	plan := &Plan{
		Valid:          true,
		TenantID:       target.TenantID,
		BaseGeneration: snapshot.Generation,
		ReleaseIdentity: scriptbundle.ReleaseIdentity{
			BundleDigest:        bundle.Digest,
			ScriptRuntimeDigest: runtimeDigest,
		},
		Create:      []string{},
		Update:      []string{},
		Unchanged:   []string{},
		Remove:      []string{},
		Diagnostics: []Diagnostic{},
	}

	// Missing required modules invalidate the plan while preserving useful diagnostics.
	for _, name := range bundle.Payload.Manifest.Compatibility.RequiredModules {
		if !runtime.ModuleLoaded(name) {
			plan.Valid = false
			plan.Diagnostics = append(plan.Diagnostics, Diagnostic{
				Code:    "required_module_missing",
				Message: fmt.Sprintf("tenant runtime does not load required module %q", name),
			})
		}
	}
	// Load scripts only on a compatible runtime, in the same order deploy validates them.
	if plan.Valid {
		_, validationErrors := scriptbundlerelease.LoadScripts(runtime, target.TenantUUID, bundle)
		for _, validationErr := range validationErrors {
			plan.Valid = false
			plan.Diagnostics = append(plan.Diagnostics, Diagnostic{
				Code:    "script_validation_failed",
				Message: validationErr.Error(),
			})
		}
	}

	// Normalize current ordering so output is deterministic for any StateReader.
	currentScripts := slices.Clone(snapshot.Scripts)
	slices.SortFunc(currentScripts, func(a, b scriptbundle.CurrentScript) int {
		return strings.Compare(a.Name, b.Name)
	})
	currentByName := make(map[string]scriptbundle.CurrentScript, len(currentScripts))
	for _, script := range currentScripts {
		currentByName[script.Name] = script
	}
	// Index desired scripts and hashes once for source and dependency comparisons.
	desiredHashes := make(map[string]string, len(bundle.Scripts))
	desiredByName := make(map[string]scriptbundle.Script, len(bundle.Scripts))
	for _, script := range bundle.Scripts {
		desiredHashes[script.Name] = scriptrt.ContentsToHash(script.Content)
		desiredByName[script.Name] = script
	}
	unsafeStableScripts := slices.Clone(snapshot.StableScriptsWithUnpinnedDependencies)
	slices.Sort(unsafeStableScripts)
	for _, name := range unsafeStableScripts {
		if _, retained := desiredByName[name]; !retained {
			continue
		}
		plan.Valid = false
		plan.Diagnostics = append(plan.Diagnostics, Diagnostic{
			Code: "unpinned_dependency_on_stable_script",
			Message: fmt.Sprintf(
				"stable script %q has an unpinned dependency; clear its traffic policy or select a stable version with pinned dependencies before deploying",
				name,
			),
		})
	}

	// Mark scripts whose source or resolved direct dependencies differ.
	changed := make(map[string]bool, len(bundle.Scripts))
	for _, script := range bundle.Scripts {
		current, exists := currentByName[script.Name]
		if !exists {
			changed[script.Name] = true
			continue
		}

		if current.ContentsSHA256 != desiredHashes[script.Name] ||
			!dependenciesMatch(current.Dependencies, script.Dependencies, desiredHashes) {
			changed[script.Name] = true
		}
	}
	// Propagate dependency changes so every affected dependent is updated.
	for _, name := range bundle.DependencyOrder {
		for _, dependency := range desiredByName[name].Dependencies {
			if changed[dependency] {
				changed[name] = true
				break
			}
		}
	}

	// Classify desired scripts; unmatched current scripts become removals.
	for _, script := range bundle.Scripts {
		_, exists := currentByName[script.Name]
		delete(currentByName, script.Name)
		switch {
		case !exists:
			plan.Create = append(plan.Create, script.Name)
		case changed[script.Name]:
			plan.Update = append(plan.Update, script.Name)
		default:
			plan.Unchanged = append(plan.Unchanged, script.Name)
		}
	}
	for _, current := range currentScripts {
		if _, exists := currentByName[current.Name]; exists {
			plan.Remove = append(plan.Remove, current.Name)
			if current.HasTrafficPolicy {
				plan.Valid = false
				plan.Diagnostics = append(plan.Diagnostics, Diagnostic{
					Code: "traffic_policy_on_removed_script",
					Message: fmt.Sprintf(
						"script %q has a traffic policy; clear it before removing the script",
						current.Name,
					),
				})
			}
		}
	}
	return plan, nil
}

func dependenciesMatch(
	current map[string]string,
	desired []string,
	desiredHashes map[string]string,
) bool {
	if len(current) != len(desired) {
		return false
	}
	for _, name := range desired {
		if current[name] != desiredHashes[name] {
			return false
		}
	}
	return true
}
