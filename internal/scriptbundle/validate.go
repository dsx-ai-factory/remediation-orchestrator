// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptbundle

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/toposort"
)

// Validate validates and canonicalizes a complete source-neutral payload.
func Validate(ctx context.Context, payload ScriptBundlePayload) (*Bundle, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if payload.SchemaVersion != PayloadSchemaVersion {
		return nil, fmt.Errorf(
			"unsupported payload schema_version %d; expected %d",
			payload.SchemaVersion,
			PayloadSchemaVersion,
		)
	}

	manifest, err := normalizeManifest(payload.Manifest)
	if err != nil {
		return nil, fmt.Errorf("invalid manifest: %w", err)
	}
	if originErr := validateOrigin(payload.Origin); originErr != nil {
		return nil, fmt.Errorf("invalid origin: %w", originErr)
	}
	if len(payload.Files) == 0 {
		return nil, errors.New("bundle must contain at least one script")
	}
	if limitsErr := validateBundleResourceLimits(payload.Files); limitsErr != nil {
		return nil, limitsErr
	}

	files := slices.Clone(payload.Files)
	slices.SortFunc(files, func(a, b ScriptBundleFile) int {
		return strings.Compare(a.Path, b.Path)
	})

	scripts := make([]Script, 0, len(files))
	byName := make(map[string]struct{}, len(files))
	byPath := make(map[string]struct{}, len(files))
	dependencies := make(map[string][]string, len(files))
	for _, file := range files {
		if contextErr := ctx.Err(); contextErr != nil {
			return nil, contextErr
		}

		name, validationErr := validateScriptFile(manifest.Scripts.Root, file)
		if validationErr != nil {
			return nil, validationErr
		}
		if _, exists := byPath[file.Path]; exists {
			return nil, fmt.Errorf("duplicate script path %q", file.Path)
		}
		byPath[file.Path] = struct{}{}
		if _, exists := byName[name]; exists {
			return nil, fmt.Errorf("duplicate logical script name %q", name)
		}
		byName[name] = struct{}{}

		loads, loadErr := scriptrt.ExtractLoadScriptNames(name, file.Content)
		if loadErr != nil {
			return nil, fmt.Errorf("script %q is invalid: %w", name, loadErr)
		}
		dependencies[name] = loads
		scripts = append(scripts, Script{
			Name:         name,
			Path:         file.Path,
			Content:      file.Content,
			Dependencies: loads,
		})
	}

	for name, loads := range dependencies {
		for _, dependency := range loads {
			if _, exists := byName[dependency]; !exists {
				return nil, fmt.Errorf(
					"script %q loads missing script %q; bundles must contain the complete load() closure",
					name,
					dependency,
				)
			}
		}
	}

	order, err := toposort.Sort(dependencies)
	if err != nil {
		return nil, fmt.Errorf("script load() graph contains a cycle: %w", err)
	}
	slices.SortFunc(scripts, func(a, b Script) int {
		return strings.Compare(a.Name, b.Name)
	})

	normalizedPayload := ScriptBundlePayload{
		SchemaVersion: payload.SchemaVersion,
		Manifest:      manifest,
		Files:         files,
		Origin:        cloneOrigin(payload.Origin),
	}
	digest := digestBundle(manifest, scripts)
	return &Bundle{
		Payload:         normalizedPayload,
		Scripts:         scripts,
		DependencyOrder: order,
		Digest:          digest,
	}, nil
}

func validateScriptFile(root string, file ScriptBundleFile) (string, error) {
	if err := validateRelativePath("script path", file.Path, true); err != nil {
		return "", err
	}
	if file.Path == root || !strings.HasPrefix(file.Path, root+"/") {
		return "", fmt.Errorf("script path %q is outside scripts root %q", file.Path, root)
	}
	if !strings.HasSuffix(file.Path, ".star") {
		return "", fmt.Errorf("script path %q must end with .star", file.Path)
	}
	if !utf8.ValidString(file.Content) {
		return "", fmt.Errorf("script %q content must be valid UTF-8", file.Path)
	}
	if strings.TrimSpace(file.Content) == "" {
		return "", fmt.Errorf("script %q content must be non-empty", file.Path)
	}

	name := path.Base(file.Path)
	if err := validateLogicalName(name); err != nil {
		return "", fmt.Errorf("invalid logical script name derived from %q: %w", file.Path, err)
	}
	return name, nil
}

func validateLogicalName(name string) error {
	if name == "" {
		return errors.New("name must be non-empty")
	}
	if strings.ContainsAny(name, `/\`) {
		return errors.New("name must not contain path separators")
	}
	if len(name) > maxLogicalNameBytes {
		return fmt.Errorf("name exceeds %d bytes", maxLogicalNameBytes)
	}
	if !strings.HasSuffix(name, ".star") {
		return errors.New("name must end with .star")
	}
	if strings.Count(name, ".") != 1 {
		return errors.New("name must contain exactly one period")
	}
	if strings.TrimSuffix(name, ".star") == "" {
		return errors.New("name must contain characters before .star")
	}
	return nil
}

func validateBundleResourceLimits(files []ScriptBundleFile) error {
	if len(files) > MaxScriptCount {
		return fmt.Errorf("bundle exceeds %d scripts", MaxScriptCount)
	}

	totalScriptBytes := 0
	for _, file := range files {
		if len(file.Content) > MaxScriptBytes {
			return fmt.Errorf("script %q exceeds %d bytes", file.Path, MaxScriptBytes)
		}
		if len(file.Content) > MaxBundleScriptBytes-totalScriptBytes {
			return fmt.Errorf("bundle script content exceeds %d bytes", MaxBundleScriptBytes)
		}
		totalScriptBytes += len(file.Content)
	}
	return nil
}

func cloneOrigin(origin *ScriptBundleOrigin) *ScriptBundleOrigin {
	if origin == nil {
		return nil
	}
	cloned := *origin
	return &cloned
}
