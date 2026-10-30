// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package moduleloader

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// The spec list merges the hand-written specs with the registry's: one per
// registered constructor and one per configured member of a registered
// family. A name that a hand-written spec and RegisterConstruct both define
// fails the load, because a silent winner would hide which constructor and
// config the module got. Family members never collide, since an exact spec
// keeps its table out of every family.

// registryConfig decodes the module's table for a registered constructor the
// way getConfig does for a hand-written spec: PrimitiveDecode into the
// registered type, then Validate. The loading shape decides what an absent
// table means.
func registryConfig(parsed *ParsedTOMLConfig, r modules.Registered) (modules.ModuleConfig, error) {
	cfg := r.NewConfig()
	prim, ok := parsed.modules[r.Name]
	switch {
	case ok:
		if err := parsed.metadata.PrimitiveDecode(prim, cfg); err != nil {
			return nil, fmt.Errorf("failed to decode config for module %s: %w", r.Name, err)
		}
	case r.AutoLoad:
		// Loads on every tenant, so the zero config is the config.
	case r.Parent != "":
		// Loads with its parent, which registryModuleSpec checks, so the zero
		// config is the config.
	default:
		return nil, fmt.Errorf("%w: %q", modules.ErrDependencyNotConfigured, r.Name)
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("validation failed for module %s: %w", r.Name, err)
	}
	return cfg, nil
}

// registryModuleSpec adapts one registered constructor to the spec shape, so
// it goes through the same worker handling as a hand-written spec.
func registryModuleSpec(r modules.Registered) ModuleSpecConstructor {
	return newModuleSpec(r.Name, r.Builtin, r.AutoLoad, func(parsed *ParsedTOMLConfig, infra ModuleInfra, l *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		// A submodule loads with its parent even when it has a table of its
		// own. Validation still decodes that table, so this check stays out
		// of registryConfig.
		if _, parentPresent := parsed.modules[r.Parent]; r.Parent != "" && !parentPresent {
			return nil, fmt.Errorf("%w: %q", modules.ErrDependencyNotConfigured, r.Name)
		}
		cfg, err := registryConfig(parsed, r)
		if err != nil {
			return nil, err
		}
		// The gate follows registryConfig, so a tenant whose table is invalid
		// hears about the table and not about the loader mode.
		if r.SingleTenantOnly {
			if err := infra.RequireCore(r.Name); err != nil {
				return nil, err
			}
		}
		platform := infra.Infra
		platform.Config = parsed.moduleConfig
		return r.Construct(cfg, l, platform, w)
	})
}

// registrySpecs returns a spec per registered constructor, in registration
// order. A constructor from WithConstructorForTest replaces the registered one.
func registrySpecs(parsed *ParsedTOMLConfig, infra ModuleInfra) []modules.ModuleSpec {
	regs := modules.RegisteredConstructs()
	specs := make([]modules.ModuleSpec, 0, len(regs))
	for _, r := range regs {
		if construct, ok := infra.constructors[r.Name]; ok {
			r.Construct = construct
		}
		specs = append(specs, registryModuleSpec(r)(parsed, infra))
	}
	return specs
}

// errDefinedTwice is a sentinel so tests can tell a module defined in two
// places from any other load failure with errors.Is.
var errDefinedTwice = errors.New("registered through RegisterConstruct and still listed in the loader")

// mergeSpecs combines the hand-written specs with the registry's. A name
// present in both becomes a spec that fails to load naming both sources, so
// the collision surfaces in LoadAll and in the full-config test instead of
// one copy quietly winning.
func mergeSpecs(hand, registry []modules.ModuleSpec) []modules.ModuleSpec {
	byName := make(map[string]int, len(hand))
	out := make([]modules.ModuleSpec, 0, len(hand)+len(registry))
	for _, s := range hand {
		byName[s.Name] = len(out)
		out = append(out, s)
	}
	for _, s := range registry {
		if i, dup := byName[s.Name]; dup {
			name := s.Name
			out[i] = modules.ModuleSpec{Name: name, Load: func(*modules.Loader) (modules.ModuleFeatures, error) {
				return modules.ModuleFeatures{}, fmt.Errorf("module %q is %w; remove the hand-written spec", name, errDefinedTwice)
			}}
			continue
		}
		byName[s.Name] = len(out)
		out = append(out, s)
	}
	return out
}

// registeredFamilySpecs returns a spec per configured table that belongs to a
// registered family, in name order. A table with an exact spec is never a
// member, so a plain table such as llm keeps its own spec although its
// family's prefix matches it. WithConstructorForTest does not reach a member.
func registeredFamilySpecs(parsed *ParsedTOMLConfig, infra ModuleInfra, exact map[string]bool) []modules.ModuleSpec {
	names := make([]string, 0, len(parsed.modules))
	for name := range parsed.modules {
		if !exact[name] {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	var specs []modules.ModuleSpec
	for _, name := range names {
		if family, ok := familyFor(name); ok {
			specs = append(specs, registryModuleSpec(family.Instance(name))(parsed, infra))
		}
	}
	return specs
}

// familyFor returns the registered family whose prefix begins name.
// RegisterFamily refuses overlapping prefixes, so at most one family matches.
func familyFor(name string) (modules.Family, bool) {
	for _, family := range modules.RegisteredFamilies() {
		if strings.HasPrefix(name, family.Prefix) {
			return family, true
		}
	}
	return modules.Family{}, false
}
