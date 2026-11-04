// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptbundle

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bmatcuk/doublestar/v4"
	"gopkg.in/yaml.v3"
)

// ParseManifest strictly parses one YAML document and returns its normalized
// semantics. Unknown and duplicate fields are rejected by yaml.v3.
func ParseManifest(contents []byte) (ScriptBundleManifest, error) {
	if len(contents) > maxManifestBytes {
		return ScriptBundleManifest{}, fmt.Errorf("manifest exceeds %d bytes", maxManifestBytes)
	}
	if !utf8.Valid(contents) {
		return ScriptBundleManifest{}, errors.New("manifest must be valid UTF-8")
	}

	decoder := yaml.NewDecoder(bytes.NewReader(contents))
	decoder.KnownFields(true)

	var manifest ScriptBundleManifest
	if err := decoder.Decode(&manifest); err != nil {
		return ScriptBundleManifest{}, fmt.Errorf("decode manifest: %w", err)
	}

	var trailing any
	err := decoder.Decode(&trailing)
	if !errors.Is(err, io.EOF) {
		if err == nil {
			return ScriptBundleManifest{}, errors.New("manifest must contain exactly one YAML document")
		}
		return ScriptBundleManifest{}, fmt.Errorf("decode trailing manifest content: %w", err)
	}

	normalized, err := normalizeManifest(manifest)
	if err != nil {
		return ScriptBundleManifest{}, err
	}
	return normalized, nil
}

func normalizeManifest(manifest ScriptBundleManifest) (ScriptBundleManifest, error) {
	if manifest.SchemaVersion != ManifestSchemaVersion {
		return ScriptBundleManifest{}, fmt.Errorf(
			"unsupported manifest schema_version %d; expected %d",
			manifest.SchemaVersion,
			ManifestSchemaVersion,
		)
	}

	if manifest.Scripts.Root == "" {
		manifest.Scripts.Root = DefaultScriptsRoot
	}
	if err := validateRelativePath("scripts.root", manifest.Scripts.Root, false); err != nil {
		return ScriptBundleManifest{}, err
	}

	for _, pattern := range manifest.Scripts.Exclude {
		if strings.HasSuffix(pattern, "/") {
			return ScriptBundleManifest{}, fmt.Errorf("scripts.exclude pattern %q must not end with \"/\"; use %q", pattern, pattern+"**")
		}
		if err := validateRelativePath("scripts.exclude", pattern, true); err != nil {
			return ScriptBundleManifest{}, err
		}
		if !doublestar.ValidatePattern(pattern) {
			return ScriptBundleManifest{}, fmt.Errorf("scripts.exclude contains invalid glob %q", pattern)
		}
	}
	manifest.Scripts.Exclude = slices.Clone(manifest.Scripts.Exclude)

	if len(manifest.Compatibility.RequiredModules) > maxRequiredModules {
		return ScriptBundleManifest{}, fmt.Errorf(
			"compatibility.required_modules exceeds %d entries",
			maxRequiredModules,
		)
	}
	seenModules := make(map[string]struct{}, len(manifest.Compatibility.RequiredModules))
	for _, module := range manifest.Compatibility.RequiredModules {
		if module == "" {
			return ScriptBundleManifest{}, errors.New("compatibility.required_modules must be non-empty")
		}
		if err := validateText("compatibility.required_modules", module, maxModuleNameLength); err != nil {
			return ScriptBundleManifest{}, err
		}
		if _, exists := seenModules[module]; exists {
			return ScriptBundleManifest{}, fmt.Errorf("duplicate required module %q", module)
		}
		seenModules[module] = struct{}{}
	}
	manifest.Compatibility.RequiredModules = slices.Clone(manifest.Compatibility.RequiredModules)
	slices.Sort(manifest.Compatibility.RequiredModules)

	return manifest, nil
}

func validateRelativePath(field, value string, allowStarFile bool) error {
	if value == "" {
		return fmt.Errorf("%s must be non-empty", field)
	}
	if !utf8.ValidString(value) {
		return fmt.Errorf("%s must be valid UTF-8", field)
	}
	if len(value) > maxPathBytes {
		return fmt.Errorf("%s exceeds %d bytes", field, maxPathBytes)
	}
	if strings.Contains(value, `\`) {
		return fmt.Errorf("%s must use forward slashes", field)
	}
	if strings.Contains(value, ":") {
		return fmt.Errorf("%s must not contain a volume separator", field)
	}
	if strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return fmt.Errorf("%s must not contain control characters", field)
	}
	if path.IsAbs(value) {
		return fmt.Errorf("%s must be relative", field)
	}
	if value == "." || value == ".." || path.Clean(value) != value {
		return fmt.Errorf("%s must be a normalized relative path", field)
	}
	for _, element := range strings.Split(value, "/") {
		if element == "" || element == "." || element == ".." {
			return fmt.Errorf("%s must not contain empty, current-directory, or parent-directory elements", field)
		}
	}
	if !allowStarFile && strings.HasSuffix(value, ".star") {
		// A script root may contain a period, but accepting a .star path here
		// most often indicates that the operator supplied a file instead of a
		// directory. Catch it early with a useful error.
		return fmt.Errorf("%s must identify a directory, not a .star file", field)
	}
	return nil
}
