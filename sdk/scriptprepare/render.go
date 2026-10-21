// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptprepare

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/syntax"
)

const (
	registryFile       = "template_registry.bzl"
	templatesDirectory = "_templates"
	configsDirectory   = "_configs"
	templateSuffix     = ".template.star"
	configSuffix       = ".config.star"
)

// assignment matches a line that starts an assignment, including indented ones.
var assignment = regexp.MustCompile(`^[[:space:]]*([A-Za-z_][A-Za-z0-9_]*)[[:space:]]*=`)

type output struct {
	path    string
	content []byte
	// sources are the template and config paths the output was rendered from,
	// with each variant path even when absent, since adding one changes it.
	sources []string
}

type registry struct {
	templates         []string
	variantsDefault   []string
	templateVariants  map[string][]string
	variantScriptDirs map[string]string
}

// render generates every registered template variant, validating all of them
// so one broken template fails preparation for every tenant. settings maps a
// template to assignments layered above its variant configs.
func render(ctx context.Context, root string, selected map[string]bool, settings map[string][]byte) ([]output, error) {
	registry, err := loadRegistry(root)
	if err != nil {
		return nil, err
	}
	if registry == nil {
		if len(settings) > 0 {
			return nil, fmt.Errorf("template settings need %s", registryFile)
		}
		return nil, nil
	}
	templates, err := readSources(root, templatesDirectory, templateSuffix)
	if err != nil {
		return nil, err
	}
	configs, err := readSources(root, configsDirectory, configSuffix)
	if err != nil {
		return nil, err
	}
	for _, name := range slices.Sorted(maps.Keys(configs)) {
		if !validName(strings.TrimSuffix(name, configSuffix)) {
			return nil, fmt.Errorf("invalid config filename: %s", path.Join(configsDirectory, name))
		}
		if err := validateConfigVariables(string(configs[name]), path.Join(configsDirectory, name)); err != nil {
			return nil, err
		}
	}

	for _, template := range slices.Sorted(maps.Keys(settings)) {
		if !slices.Contains(registry.templates, template) {
			return nil, fmt.Errorf("settings for unknown template %q", template)
		}
	}

	var outputs []output
	generated := map[string]bool{}
	for _, template := range registry.templates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		setting := settings[template]
		if len(setting) > 0 && setting[len(setting)-1] != '\n' {
			setting = append(slices.Clip(setting), '\n')
		}
		// Settings apply only to the selected tenants' variants, so a setting
		// must exist in one of their configs.
		set, err := assignmentLines(template+" settings", setting)
		if err != nil {
			return nil, err
		}
		unknown := maps.Clone(set)
		reached := false
		if !validName(template) {
			return nil, fmt.Errorf("invalid template name: %s", template)
		}
		base, ok := templates[template+templateSuffix]
		if !ok {
			return nil, fmt.Errorf("missing template source: %s", path.Join(templatesDirectory, template+templateSuffix))
		}
		variants, ok := registry.templateVariants[template]
		if !ok {
			variants = registry.variantsDefault
		}
		for _, variant := range variants {
			directory, ok := registry.variantScriptDirs[variant]
			if !ok {
				return nil, fmt.Errorf("missing explicit destination for variant: %s", variant)
			}
			name := directory + "/" + template + ".star"
			_, err := os.Lstat(filepath.Join(root, filepath.FromSlash(name)))
			if generated[name] || err == nil {
				return nil, fmt.Errorf("script output collision: %s", name)
			}
			if !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
			generated[name] = true
			sources := []string{
				path.Join(templatesDirectory, template+"-"+variant+templateSuffix),
				path.Join(configsDirectory, template+"-"+variant+"-default"+configSuffix),
				path.Join(configsDirectory, template+"-"+variant+configSuffix),
			}
			source, ok := templates[template+"-"+variant+templateSuffix]
			if !ok {
				source = base
				sources = append(sources, path.Join(templatesDirectory, template+templateSuffix))
			}
			// A variant default replaces the template default rather than layering over it.
			defaults, ok := configs[template+"-"+variant+"-default"+configSuffix]
			if !ok {
				defaults = configs[template+"-default"+configSuffix]
				sources = append(sources, path.Join(configsDirectory, template+"-default"+configSuffix))
			}
			override := configs[template+"-"+variant+configSuffix]
			config := slices.Concat(filterDefaults(override, defaults), override)
			content := slices.Concat(config, source)
			if selected[path.Dir(directory)] {
				reached = true
				if len(setting) > 0 {
					configured, err := assignmentLines(name, config)
					if err != nil {
						return nil, err
					}
					for assigned := range configured {
						delete(unknown, assigned)
					}
					content = slices.Concat(dropAssignments(config, configured, set), setting, source)
				}
			}
			if err := validateScriptVariables(string(content), name); err != nil {
				return nil, err
			}
			outputs = append(outputs, output{path: name, content: content, sources: sources})
		}
		if _, ok := settings[template]; ok && !reached {
			return nil, fmt.Errorf("settings for template %q, which no selected tenant generates", template)
		}
		if len(unknown) > 0 {
			return nil, fmt.Errorf("template %s has no setting %s", template, strings.Join(slices.Sorted(maps.Keys(unknown)), ", "))
		}
	}
	return outputs, nil
}

// loadRegistry returns nil for repositories without templates.
func loadRegistry(root string) (*registry, error) {
	if _, err := LstatWithoutSymlinks(root, registryFile); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	source, err := os.ReadFile(filepath.Join(root, registryFile))
	if err != nil {
		return nil, err
	}
	result, err := parseRegistry(source)
	if err != nil {
		return nil, err
	}
	for _, variant := range slices.Sorted(maps.Keys(result.variantScriptDirs)) {
		manifest := strings.TrimSuffix(result.variantScriptDirs[variant], "scripts") + "maestro.yaml"
		if info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(manifest))); err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("missing tenant manifest: %s", manifest)
		}
	}
	return result, nil
}

// parseRegistry evaluates registry source without checking the repository.
func parseRegistry(source []byte) (*registry, error) {
	thread := &starlark.Thread{Name: registryFile}
	globals, err := starlark.ExecFileOptions(&syntax.FileOptions{}, thread, registryFile, source, nil)
	if err != nil {
		return nil, fmt.Errorf("evaluate %s: %w", registryFile, err)
	}
	for _, name := range []string{"TEMPLATE_NAMES", "VARIANTS_DEFAULT", "TEMPLATE_VARIANTS", "VARIANT_SCRIPT_DIRS"} {
		if _, ok := globals[name]; !ok {
			return nil, fmt.Errorf("%s must define %s", registryFile, name)
		}
	}
	var result registry
	if result.templates, err = stringList(globals["TEMPLATE_NAMES"]); err != nil {
		return nil, fmt.Errorf("TEMPLATE_NAMES: %w", err)
	}
	if result.variantsDefault, err = stringList(globals["VARIANTS_DEFAULT"]); err != nil {
		return nil, fmt.Errorf("VARIANTS_DEFAULT: %w", err)
	}
	variants, variantsOK := globals["TEMPLATE_VARIANTS"].(*starlark.Dict)
	directories, directoriesOK := globals["VARIANT_SCRIPT_DIRS"].(*starlark.Dict)
	if !variantsOK || !directoriesOK {
		return nil, errors.New("TEMPLATE_VARIANTS and VARIANT_SCRIPT_DIRS must be dicts")
	}
	if len(slices.Compact(slices.Sorted(slices.Values(result.templates)))) != len(result.templates) {
		return nil, errors.New("duplicate template name")
	}
	result.templateVariants = map[string][]string{}
	for _, item := range variants.Items() {
		template, _ := starlark.AsString(item[0])
		if !slices.Contains(result.templates, template) {
			return nil, fmt.Errorf("unknown template in TEMPLATE_VARIANTS: %s", template)
		}
		if result.templateVariants[template], err = stringList(item[1]); err != nil {
			return nil, fmt.Errorf("TEMPLATE_VARIANTS[%q]: %w", template, err)
		}
	}
	result.variantScriptDirs = map[string]string{}
	for _, item := range directories.Items() {
		variant, _ := starlark.AsString(item[0])
		directory, _ := starlark.AsString(item[1])
		if !validName(variant) || !validDestination(directory) {
			return nil, fmt.Errorf("invalid variant destination: %s -> %s", variant, directory)
		}
		result.variantScriptDirs[variant] = directory
	}
	return &result, nil
}

// generated maps each tenant directory to the template-variant pairs the
// registry generates scripts for in it. A nil registry generates nothing.
func (r *registry) generated() map[string]map[string]bool {
	generated := map[string]map[string]bool{}
	if r == nil {
		return generated
	}
	for _, template := range r.templates {
		variants, ok := r.templateVariants[template]
		if !ok {
			variants = r.variantsDefault
		}
		for _, variant := range variants {
			directory := path.Dir(r.variantScriptDirs[variant])
			if generated[directory] == nil {
				generated[directory] = map[string]bool{}
			}
			generated[directory][template+"/"+variant] = true
		}
	}
	return generated
}

func stringList(value starlark.Value) ([]string, error) {
	iterable, ok := value.(starlark.Iterable)
	if !ok {
		return nil, fmt.Errorf("got %s, want list of strings", value.Type())
	}
	var list []string
	for element := range starlark.Elements(iterable) {
		text, ok := starlark.AsString(element)
		if !ok {
			return nil, fmt.Errorf("got %s element, want string", element.Type())
		}
		list = append(list, text)
	}
	return list, nil
}

// readSources reads the top-level sources with suffix, keyed by file name.
func readSources(root, directory, suffix string) (map[string][]byte, error) {
	sources := map[string][]byte{}
	if _, err := LstatWithoutSymlinks(root, directory); errors.Is(err, fs.ErrNotExist) {
		return sources, nil
	} else if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(root, directory))
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), suffix) {
			continue
		}
		name := path.Join(directory, entry.Name())
		if entry.Type()&fs.ModeSymlink != 0 {
			return nil, fmt.Errorf("source symlink is not supported: %s", name)
		}
		if sources[entry.Name()], err = os.ReadFile(filepath.Join(root, filepath.FromSlash(name))); err != nil {
			return nil, err
		}
	}
	return sources, nil
}

// filterDefaults drops each default assignment the override also makes. It
// skips until the next assignment line so multiline values go with it.
func filterDefaults(override, defaults []byte) []byte {
	overridden := map[string]bool{}
	for _, line := range lines(override) {
		if match := assignment.FindSubmatch(line); match != nil {
			overridden[string(match[1])] = true
		}
	}
	var filtered bytes.Buffer
	skip := false
	for _, line := range lines(defaults) {
		match := assignment.FindSubmatch(line)
		if skip && match == nil {
			continue
		}
		skip = match != nil && overridden[string(match[1])]
		if !skip {
			filtered.Write(line)
			filtered.WriteByte('\n')
		}
	}
	return filtered.Bytes()
}

// assignmentLines maps each name content assigns at the top level to the
// lines its assignments span, so a multiline value goes with its name.
func assignmentLines(filename string, content []byte) (map[string][]int, error) {
	file, err := fileOptions.Parse(filename, content, 0)
	if err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	names := map[string][]int{}
	for _, stmt := range file.Stmts {
		assign, ok := stmt.(*syntax.AssignStmt)
		if !ok || assign.Op != syntax.EQ {
			continue
		}
		if ident, ok := assign.LHS.(*syntax.Ident); ok {
			start, end := assign.Span()
			for line := start.Line; line <= end.Line; line++ {
				names[ident.Name] = append(names[ident.Name], int(line))
			}
		}
	}
	return names, nil
}

// dropAssignments drops the lines of each config assignment to a name set
// also assigns.
func dropAssignments(config []byte, configured, set map[string][]int) []byte {
	dropped := map[int]bool{}
	for name := range set {
		for _, line := range configured[name] {
			dropped[line] = true
		}
	}
	var kept bytes.Buffer
	for i, line := range lines(config) {
		if !dropped[i+1] {
			kept.Write(line)
			kept.WriteByte('\n')
		}
	}
	return kept.Bytes()
}

func lines(content []byte) [][]byte {
	if len(content) == 0 {
		return nil
	}
	return bytes.Split(bytes.TrimSuffix(content, []byte("\n")), []byte("\n"))
}

func validName(value string) bool {
	return value != "" && strings.IndexByte("abcdefghijklmnopqrstuvwxyz0123456789", value[0]) >= 0 &&
		strings.Trim(value, "abcdefghijklmnopqrstuvwxyz0123456789_-") == ""
}

// validDestination accepts deployments/<deployment>/tenants/<tenant>/scripts.
func validDestination(value string) bool {
	parts := strings.Split(value, "/")
	if len(parts) != 5 || parts[0] != "deployments" || parts[2] != "tenants" || parts[4] != "scripts" {
		return false
	}
	for _, part := range []string{parts[1], parts[3]} {
		if !validName(part) || strings.Contains(part, "_") || strings.HasSuffix(part, "-") {
			return false
		}
	}
	return true
}
