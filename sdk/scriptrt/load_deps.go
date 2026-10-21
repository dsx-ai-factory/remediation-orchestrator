// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptrt

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/syntax"
)

var ErrInvalidLoadScriptName = errors.New("invalid load() script name")

type DependencyEdge struct {
	Name               string                   `db:"name"`
	DependencyScriptID uuid.UUID                `db:"dependency_script_id"`
	Resolution         DependencyResolutionMode `db:"resolution"`
}

// DependencyResolutionMode records whether an edge used an explicit pin, the
// legacy latest-version fallback, or failed to resolve a usable target.
type DependencyResolutionMode string

const (
	DependencyResolutionPinned  DependencyResolutionMode = "pinned"
	DependencyResolutionLatest  DependencyResolutionMode = "latest"
	DependencyResolutionMissing DependencyResolutionMode = "missing"
)

// DependencyResolution captures how one load() edge was resolved while
// building a transitive dependency closure.
type DependencyResolution struct {
	DependentScriptName string
	DependentScriptID   uuid.UUID
	DependencyName      string
	DependencyScriptID  uuid.UUID
	Resolution          DependencyResolutionMode
}

// LoadDependencyResolver keeps dependency resolution in scriptrt without
// importing store.
type LoadDependencyResolver interface {
	GetScriptDependencies(ctx context.Context, scriptID uuid.UUID) ([]DependencyEdge, error)
	GetScript(ctx context.Context, id uuid.UUID) (*Script, error)
}

// ExtractLoadScriptNames parses a Starlark file and returns the script names referenced by load() statements.
// The returned script names are in the same form used in the Starlark source (e.g. "tool.star").
func ExtractLoadScriptNames(filename string, contents string) ([]string, error) {
	f, err := fileOptions.Parse(filename, contents, 0)
	if err != nil {
		return nil, fmt.Errorf("failed to parse starlark file: %w", err)
	}

	seen := make(map[string]struct{})
	var modules []string
	for _, stmt := range f.Stmts {
		ls, ok := stmt.(*syntax.LoadStmt)
		if !ok {
			continue
		}

		scriptName := strings.TrimSpace(ls.ModuleName())
		if err := validateLoadScriptName(scriptName); err != nil {
			return nil, fmt.Errorf("%w %q: %w", ErrInvalidLoadScriptName, scriptName, err)
		}

		if _, ok := seen[scriptName]; ok {
			continue
		}
		seen[scriptName] = struct{}{}
		modules = append(modules, scriptName)
	}

	slices.Sort(modules)

	return modules, nil
}

// ExtractTopLevelNames parses a Starlark file and returns all top-level def
// and assignment names — the symbols a caller can import via load().
func ExtractTopLevelNames(contents string) []string {
	f, err := fileOptions.Parse("<script>", contents, 0)
	if err != nil {
		return nil
	}

	seen := make(map[string]struct{})
	var names []string
	add := func(name string) {
		if _, ok := seen[name]; !ok {
			seen[name] = struct{}{}
			names = append(names, name)
		}
	}

	for _, stmt := range f.Stmts {
		switch s := stmt.(type) {
		case *syntax.DefStmt:
			add(s.Name.Name)
		case *syntax.AssignStmt:
			if id, ok := s.LHS.(*syntax.Ident); ok {
				add(id.Name)
			}
		}
	}

	slices.Sort(names)
	return names
}

// ResolveLoadDependencyScripts returns the transitive load() closure of root,
// keyed by load() script name and excluding root itself.
func ResolveLoadDependencyScripts(ctx context.Context, resolver LoadDependencyResolver, root *Script) (map[string]*Script, error) {
	deps, _, err := ResolveLoadDependencyScriptsWithResolutions(ctx, resolver, root)
	return deps, err
}

// ResolveLoadDependencyScriptsWithResolutions returns the transitive load()
// closure plus the resolution mode for each edge visited while building it.
func ResolveLoadDependencyScriptsWithResolutions(ctx context.Context, resolver LoadDependencyResolver, root *Script) (map[string]*Script, []DependencyResolution, error) {
	deps := make(map[string]*Script)
	resolutions := []DependencyResolution{}

	var dfs func(cur *Script, stack []string) error
	dfs = func(cur *Script, stack []string) error {
		edges, err := resolver.GetScriptDependencies(ctx, cur.ID)
		if err != nil {
			return fmt.Errorf("failed to fetch dependencies for %s (%s): %w", cur.Name, cur.ID, err)
		}

		for _, edge := range edges {
			if edge.Name == cur.Name {
				return fmt.Errorf("script %q cannot load itself", edge.Name)
			}

			if slices.Contains(stack, edge.Name) {
				path := append(append([]string{}, stack...), edge.Name)
				return fmt.Errorf("circular dependency detected: %s", strings.Join(path, " -> "))
			}

			resolutions = append(resolutions, DependencyResolution{
				DependentScriptName: cur.Name,
				DependentScriptID:   cur.ID,
				DependencyName:      edge.Name,
				DependencyScriptID:  edge.DependencyScriptID,
				Resolution:          edge.Resolution,
			})

			if existing, ok := deps[edge.Name]; ok {
				if existing.ID != edge.DependencyScriptID {
					return fmt.Errorf("dependency %q is pinned to two different versions in the closure of %q: %s and %s", edge.Name, root.Name, existing.ID, edge.DependencyScriptID)
				}
				continue
			}
			depScript, err := resolver.GetScript(ctx, edge.DependencyScriptID)
			if err != nil {
				return fmt.Errorf("failed to get pinned version %s for dependency %q: %w", edge.DependencyScriptID, edge.Name, err)
			}
			deps[edge.Name] = depScript

			if err := dfs(depScript, append(stack, edge.Name)); err != nil {
				return err
			}
		}

		return nil
	}

	if err := dfs(root, []string{root.Name}); err != nil {
		return nil, nil, err
	}

	return deps, resolutions, nil
}

// LoadScriptWithPinnedDependencies loads script with its stored dependency closure.
func LoadScriptWithPinnedDependencies(ctx context.Context, rt *Runtime, resolver LoadDependencyResolver, script *Script, opts ...SessionOption) (*Session, error) {
	deps, err := ResolveLoadDependencyScripts(ctx, resolver, script)
	if err != nil {
		return nil, err
	}
	opts = append(opts, WithDependencyScripts(deps))
	return rt.LoadScript(script, opts...)
}

// DependencyEdgesEqual compares ordered dependency edge slices.
func DependencyEdgesEqual(a, b []DependencyEdge) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name || a[i].DependencyScriptID != b[i].DependencyScriptID {
			return false
		}
	}
	return true
}

func validateLoadScriptName(scriptName string) error {
	if scriptName == "" {
		return errors.New("script name must be non-empty")
	}
	if !strings.HasSuffix(scriptName, ".star") {
		return errors.New("script name must end with .star")
	}
	// DB-backed scripts are referenced by name only (no filesystem paths).
	if strings.ContainsAny(scriptName, `/\`) {
		return errors.New("script name must not contain path separators")
	}
	if strings.Count(scriptName, ".") != 1 {
		return errors.New("script name must contain exactly one period")
	}
	return nil
}
