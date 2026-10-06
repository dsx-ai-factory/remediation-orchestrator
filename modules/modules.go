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
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
)

// Environment represents a Remediation Orchestrator environment for the environment switcher
type Environment struct {
	Name        string
	URL         string
	Color       string
	Description string
}

// Config contains configuration values that are relevant for all Remediation Orchestrator modules
type Config struct {
	CSP                      string
	Datacenter               string
	DefaultTenantMetricLabel string
	EnvColor                 string
	TemporalUIBaseURL        string
	WorkflowLogsBaseURL      string
	MaestroHostname          string
	Environments             []Environment
}

// ModuleConfig is an interface that should be satisfied by the configuration that is defined
// per-module.
type ModuleConfig interface {
	Validate() error
}

// ModuleConfigEncoder is a ModuleConfig that can be encoded to TOML.
// Use AsEncodable(cfg) to get an encoder for any ModuleConfig.
type ModuleConfigEncoder interface {
	ModuleConfig
	EncodeTOML() (string, error)
}

// Loader is used when loading modules, and it internally keeps track of all the available
// module specs, as well as the modules that have already been loaded.
type Loader struct {
	specByName map[string]ModuleSpec

	loaded       map[string]ModuleFeatures
	loadingStack []string
}

func NewLoader(specs ...ModuleSpec) *Loader {
	l := &Loader{
		specByName: map[string]ModuleSpec{},
		loaded:     map[string]ModuleFeatures{},
	}
	for _, spec := range specs {
		l.specByName[spec.Name] = spec
	}
	return l
}

type Activities struct {
	a map[string]any
}

func NewActivities(activityMap map[string]any) Activities {
	return Activities{a: activityMap}
}

func (a Activities) Get(activityName string) (any, bool) {
	act, ok := a.a[activityName]
	return act, ok
}

type Workflows struct {
	w map[string]any
}

func NewWorkflows(workflowMap map[string]any) Workflows {
	return Workflows{w: workflowMap}
}

func (wfs Workflows) Get(workflowName string) (any, bool) {
	wf, ok := wfs.w[workflowName]
	return wf, ok
}

// Names returns the registered workflow names in unspecified order.
func (wfs Workflows) Names() []string {
	names := make([]string, 0, len(wfs.w))
	for name := range wfs.w {
		names = append(names, name)
	}
	return names
}

type ModuleFeatures struct {
	Name       string
	Module     scriptrt.Module
	Activities Activities
	Workflows  Workflows

	// IsBuiltin marks a module whose Starlark functions should be exposed at
	// the top level (e.g. register_workflow) rather than under the module name
	// (workflows.register_workflow). Consumers that build a *scriptrt.Runtime
	// from ModuleFeatures use WithBuiltin instead of WithModule when this is set.
	IsBuiltin bool

	// AutoLoaded marks a module that is loaded unconditionally regardless of
	// whether it appears in the tenant TOML config. Modules without this set
	// must be explicitly enabled in config before they are accessible to scripts.
	AutoLoaded bool
}

// ModuleSpec contains a definition for how a module is loaded. The Load
// function is given access to a *Loader, in order to allow a ModuleSpec
// to describe module dependencies. Anything needed to construct a module
// should be done within the ModuleSpec, including fetching the configuration
// and passing in Remediation Orchestrator infrastructure (workers, database pools, etc).
type ModuleSpec struct {
	Name string
	Load func(*Loader) (ModuleFeatures, error)
}

func (l *Loader) LoadByName(name string) (ModuleFeatures, error) {
	features, loaded, err := l.ensureLoaded(name, true)
	if err != nil {
		return ModuleFeatures{}, err
	}
	if !loaded {
		return ModuleFeatures{}, fmt.Errorf("%w: %q", ErrDependencyNotConfigured, name)
	}
	return features, nil
}

func (l *Loader) LoadAll() ([]ModuleFeatures, error) {
	results := make([]ModuleFeatures, 0, len(l.specByName))
	errs := make([]error, 0)
	for name := range l.specByName {
		features, loaded, err := l.ensureLoaded(name, false)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if loaded {
			results = append(results, features)
		}
	}
	return results, errors.Join(errs...)
}

// ensureLoaded is the low-level function that loads a module. If `required`
// is true, an error will be returned if the module that is specified cannot
// be loaded because it is not configured. The boolean return value specifies
// whether the module was successfully loaded.
func (l *Loader) ensureLoaded(name string, required bool) (ModuleFeatures, bool, error) {
	// first, check to see if we have already loaded this module. if so, just return it
	if features, ok := l.loaded[name]; ok {
		return features, true, nil
	}

	// get the module spec, which provides the function which can get us the ModuleFeatures
	spec, ok := l.specByName[name]
	if !ok {
		return ModuleFeatures{}, false, fmt.Errorf("module dependency was not found: %q", name)
	}

	// check the loading stack. if the module that we are currently trying is
	// in the loading stack, that means that there is a dependency cycle, so we
	// throw an error
	if cycleIdx := slices.Index(l.loadingStack, name); cycleIdx >= 0 {
		cycle := append(append([]string{}, l.loadingStack[cycleIdx:]...), name)
		return ModuleFeatures{}, false, fmt.Errorf("module dependency cycle detected: %s", strings.Join(cycle, " -> "))
	}

	// update the loading stack
	l.loadingStack = append(l.loadingStack, name)
	defer func() {
		l.loadingStack = l.loadingStack[:len(l.loadingStack)-1]
	}()

	// actually load the module
	features, err := spec.Load(l)
	if err != nil {
		if errors.Is(err, ErrDependencyNotConfigured) && !required {
			return ModuleFeatures{}, false, nil
		}
		return ModuleFeatures{}, false, fmt.Errorf("error loading module: %w", err)
	}

	// store the ModuleFeatures into the loader so it can be efficiently loaded
	// in the future
	l.loaded[name] = features

	return features, true, nil
}

// ErrDependencyNotConfigured indicates the dependency exists but is not configured in TOML.
var ErrDependencyNotConfigured = errors.New("dependency not configured")

func LoadDependency[M scriptrt.Module](l *Loader, name string) (M, error) {
	var zero M
	features, err := l.LoadByName(name)
	if err != nil {
		return zero, err
	}
	concrete, ok := features.Module.(M)
	if !ok {
		return zero, fmt.Errorf("dependency %q has unexpected type %T", name, features.Module)
	}
	return concrete, nil
}

func LoadOptionalDependency[M scriptrt.Module](l *Loader, name string) (M, bool, error) {
	dep, err := LoadDependency[M](l, name)
	if err != nil {
		var zero M
		if errors.Is(err, ErrDependencyNotConfigured) {
			return zero, false, nil
		}
		return zero, false, err
	}
	return dep, true, nil
}
