// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package modules

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"

	"github.com/BurntSushi/toml"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

// ModuleInputParser parses module-specific JSON into a ModuleConfig.
type ModuleInputParser func(raw json.RawMessage) (ModuleConfig, error)

// DependencyDeclarer is an optional interface a ModuleConfig may implement to
// declare other modules that must be configured whenever this one is.
// The returned names must match the registration key of the depended-on module.
type DependencyDeclarer interface {
	Dependencies() []string
}

// ModuleDependencies returns the dependency names declared by the named
// module's ModuleConfig, or nil if the module is not registered or its config
// does not implement DependencyDeclarer.
func ModuleDependencies(name string) []string {
	reg, ok := moduleRegistry[name]
	if !ok || reg.ParseConfig == nil {
		return nil
	}
	cfg, err := reg.ParseConfig(json.RawMessage("null"))
	if err != nil || cfg == nil {
		return nil
	}
	dep, ok := cfg.(DependencyDeclarer)
	if !ok {
		return nil
	}
	return dep.Dependencies()
}

// ModuleRegistration bundles what a module registers: an onboarding parser and
// form descriptor, and a constructor for the loaders. Each part is optional.
type ModuleRegistration struct {
	// ParseConfig decodes the module's config for tenant onboarding. A module
	// without one is unknown to onboarding, even when it registered a
	// constructor.
	ParseConfig      ModuleInputParser
	ConfigDescriptor *ModuleConfigDescriptor // nil for modules without an onboarding form

	// GlobalPersistentWorkflows are process resources that do not depend on
	// tenant configuration. They start even when this module is tenant-only.
	GlobalPersistentWorkflows []temporalutil.PersistentWorkflowSpec

	// construct builds the module for both loaders, and newConfig returns the
	// empty config they decode its table into. Only RegisterConstruct sets
	// them, together, so the config type is checked.
	construct Constructor
	newConfig func() ModuleConfig
}

var (
	moduleRegistry = map[string]ModuleRegistration{}
	// moduleOrder preserves the order in which modules were registered, so callers
	// that want to iterate the registry (e.g. the onboarding form) get a deterministic
	// order that mirrors package import order rather than Go's randomized map iteration.
	moduleOrder []string
)

// RegisterModuleDescriptor registers a module's config parser and optional form descriptor.
// Each module calls this in its init() function. A constructor already
// registered for the name is kept, so RegisterConstruct and this call can
// appear in either order within a module's init.
func RegisterModuleDescriptor(name string, reg ModuleRegistration) {
	existing, exists := moduleRegistry[name]
	if !exists {
		moduleOrder = append(moduleOrder, name)
	}
	if reg.construct == nil {
		reg.construct, reg.newConfig = existing.construct, existing.newConfig
	}
	moduleRegistry[name] = reg
}

// ParseModuleInput dispatches to the registered parser for the named module.
func ParseModuleInput(name string, raw json.RawMessage) (ModuleConfig, error) {
	reg, ok := moduleRegistry[name]
	if !ok || reg.ParseConfig == nil {
		return nil, fmt.Errorf("unknown module: %s", name)
	}
	return reg.ParseConfig(raw)
}

// ParseModuleTOMLInput decodes a module's TOML table body into the same
// concrete config type registered for JSON input. This keeps TOML-native
// values such as time.Duration strings typed correctly instead of routing
// them through JSON, where a value like "5s" cannot unmarshal into an int64.
func ParseModuleTOMLInput(name, raw string) (ModuleConfig, error) {
	reg, ok := moduleRegistry[name]
	if !ok || reg.ParseConfig == nil {
		return nil, fmt.Errorf("unknown module: %s", name)
	}
	prototype, err := reg.ParseConfig(json.RawMessage(`{}`))
	if err != nil {
		return nil, fmt.Errorf("create module config %s: %w", name, err)
	}
	if prototype == nil {
		return nil, fmt.Errorf("module config parser %s returned nil", name)
	}

	value := reflect.ValueOf(prototype)
	var target any
	if value.Kind() == reflect.Pointer {
		if value.IsNil() {
			return nil, fmt.Errorf("module config parser %s returned a nil pointer", name)
		}
		target = prototype
	} else {
		pointer := reflect.New(value.Type())
		pointer.Elem().Set(value)
		target = pointer.Interface()
	}
	if _, err := toml.Decode(raw, target); err != nil {
		return nil, fmt.Errorf("decode module config %s from TOML: %w", name, err)
	}
	if config, ok := target.(ModuleConfig); ok {
		return config, nil
	}
	if config, ok := reflect.ValueOf(target).Elem().Interface().(ModuleConfig); ok {
		return config, nil
	}
	return nil, fmt.Errorf("decoded module config %s does not implement ModuleConfig", name)
}

// GetModuleConfigDescriptor returns the onboarding form descriptor for the named module.
func GetModuleConfigDescriptor(name string) (ModuleConfigDescriptor, bool) {
	reg, ok := moduleRegistry[name]
	if !ok || reg.ConfigDescriptor == nil {
		return ModuleConfigDescriptor{}, false
	}
	desc := *reg.ConfigDescriptor
	desc.ModuleName = name
	if deps := ModuleDependencies(name); len(deps) > 0 {
		desc.Dependencies = append([]string(nil), deps...)
	}
	return desc, true
}

// ListModuleConfigDescriptors returns all registered onboarding form descriptors
// in registration order. Modules that did not supply a ConfigDescriptor are skipped.
func ListModuleConfigDescriptors() []ModuleConfigDescriptor {
	descriptors := make([]ModuleConfigDescriptor, 0, len(moduleOrder))
	for _, name := range moduleOrder {
		desc, ok := GetModuleConfigDescriptor(name)
		if !ok {
			continue
		}
		descriptors = append(descriptors, desc)
	}
	return descriptors
}

// ListModuleConfigDescriptorsTopo returns the same descriptors as
// ListModuleConfigDescriptors but sorted so that every module declared
// dependency appears before the modules that depend on it. The onboarding
// wizard uses this so that, by the time a module's smoke tests fire, every
// dependency it declared has already produced a tenant_configs row containing
// its TOML.
//
// Algorithm: Kahn's, with ties broken by registration order so that a
// dependency-free graph produces an identical result to ListModuleConfigDescriptors.
// Dependency edges that point at modules without their own form descriptor
// (or at completely unregistered modules) are treated as no-ops rather than
// errors. A true cycle would be a programming bug; we log a warning and fall
// back to registration order rather than panicking, so the wizard still loads.
func ListModuleConfigDescriptorsTopo() []ModuleConfigDescriptor {
	nodes := make([]string, 0, len(moduleOrder))
	descByName := make(map[string]ModuleConfigDescriptor, len(moduleOrder))
	rank := make(map[string]int, len(moduleOrder))
	for _, name := range moduleOrder {
		desc, ok := GetModuleConfigDescriptor(name)
		if !ok {
			continue
		}
		rank[name] = len(nodes)
		nodes = append(nodes, name)
		descByName[name] = desc
	}

	inDegree := make(map[string]int, len(nodes))
	children := make(map[string][]string, len(nodes))
	for _, name := range nodes {
		inDegree[name] = 0
	}
	for _, name := range nodes {
		for _, dep := range ModuleDependencies(name) {
			if _, ok := descByName[dep]; !ok {
				continue
			}
			children[dep] = append(children[dep], name)
			inDegree[name]++
		}
	}

	ready := make([]string, 0, len(nodes))
	for _, name := range nodes {
		if inDegree[name] == 0 {
			ready = append(ready, name)
		}
	}

	out := make([]ModuleConfigDescriptor, 0, len(nodes))
	for len(ready) > 0 {
		// Pick the ready node with the smallest registration rank so the
		// tie-break is deterministic and matches registration order in the
		// degenerate (no-edges) case.
		pickIdx := 0
		for i := 1; i < len(ready); i++ {
			if rank[ready[i]] < rank[ready[pickIdx]] {
				pickIdx = i
			}
		}
		name := ready[pickIdx]
		ready = append(ready[:pickIdx], ready[pickIdx+1:]...)

		out = append(out, descByName[name])
		// Stable child order: walk children in registration order so that the
		// queue stays deterministic for downstream tie-breaks too.
		kids := children[name]
		for _, c := range kids {
			inDegree[c]--
			if inDegree[c] == 0 {
				ready = append(ready, c)
			}
		}
	}

	if len(out) != len(nodes) {
		slog.Warn("module dependency cycle detected; falling back to registration order",
			"resolved", len(out), "total", len(nodes))
		return ListModuleConfigDescriptors()
	}
	return out
}
