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
	"log/slog"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
)

type moduleBase struct{}

func (moduleBase) Doc() string { return "test module" }

func (moduleBase) ToStarDict(*scriptrt.Session, *slog.Logger) scriptrt.StarDict {
	return nil
}

type depTestModule struct {
	moduleBase
}

type rootRequiredModule struct {
	moduleBase
	dep *depTestModule
}

type rootOptionalModule struct {
	moduleBase
	dep    *depTestModule
	hasDep bool
}

type cycleAModule struct {
	moduleBase
}

type cycleBModule struct {
	moduleBase
}

func unconfiguredSpec(name string) ModuleSpec {
	return ModuleSpec{
		Name: name,
		Load: func(*Loader) (ModuleFeatures, error) {
			return ModuleFeatures{}, ErrDependencyNotConfigured
		},
	}
}

func depSpec() ModuleSpec {
	return ModuleSpec{
		Name: "dep",
		Load: func(l *Loader) (ModuleFeatures, error) {
			m := &depTestModule{}
			return ModuleFeatures{Name: "dep", Module: m}, nil
		},
	}
}

func rootRequiredSpec() ModuleSpec {
	return ModuleSpec{
		Name: "root",
		Load: func(l *Loader) (ModuleFeatures, error) {
			depFeatures, err := l.LoadByName("dep")
			if err != nil {
				return ModuleFeatures{}, err
			}
			dep := depFeatures.Module.(*depTestModule)
			m := &rootRequiredModule{dep: dep}
			return ModuleFeatures{Name: "root", Module: m}, nil
		},
	}
}

func rootOptionalSpec() ModuleSpec {
	return ModuleSpec{
		Name: "root",
		Load: func(l *Loader) (ModuleFeatures, error) {
			depFeatures, _, err := l.ensureLoaded("missing", false)
			if err != nil {
				return ModuleFeatures{}, err
			}
			m := &rootOptionalModule{}
			if depFeatures.Module != nil {
				m.dep = depFeatures.Module.(*depTestModule)
				m.hasDep = true
			}
			return ModuleFeatures{Name: "root", Module: m}, nil
		},
	}
}

func cycleASpec() ModuleSpec {
	return ModuleSpec{
		Name: "a",
		Load: func(l *Loader) (ModuleFeatures, error) {
			if _, err := l.LoadByName("b"); err != nil {
				return ModuleFeatures{}, err
			}
			return ModuleFeatures{Name: "a", Module: &cycleAModule{}}, nil
		},
	}
}

func cycleBSpec() ModuleSpec {
	return ModuleSpec{
		Name: "b",
		Load: func(l *Loader) (ModuleFeatures, error) {
			if _, err := l.LoadByName("a"); err != nil {
				return ModuleFeatures{}, err
			}
			return ModuleFeatures{Name: "b", Module: &cycleBModule{}}, nil
		},
	}
}

func TestLoaderGetDependencyLazyLoad(t *testing.T) {
	l := NewLoader(
		rootRequiredSpec(),
		depSpec(),
	)

	loaded, err := l.LoadByName("root")
	if err != nil {
		t.Fatalf("LoadByName(root) returned error: %v", err)
	}

	root, ok := loaded.Module.(*rootRequiredModule)
	if !ok {
		t.Fatalf("loaded module has unexpected type %T", loaded.Module)
	}
	if root.dep == nil {
		t.Fatalf("expected root dependency to be loaded")
	}
	if _, ok := l.loaded["dep"]; !ok {
		t.Fatalf("expected dep module to be loaded")
	}
}

func TestGetOptionalDependencyNotConfiguredReturnsNotFound(t *testing.T) {
	l := NewLoader(
		rootOptionalSpec(),
		unconfiguredSpec("missing"),
	)

	loaded, err := l.LoadByName("root")
	if err != nil {
		t.Fatalf("LoadByName(root) returned error: %v", err)
	}

	root, ok := loaded.Module.(*rootOptionalModule)
	if !ok {
		t.Fatalf("loaded module has unexpected type %T", loaded.Module)
	}
	if root.hasDep {
		t.Fatalf("expected optional dependency to be absent")
	}
	if root.dep != nil {
		t.Fatalf("expected optional dependency pointer to be nil")
	}
}

func TestLoaderDependencyCycle(t *testing.T) {
	l := NewLoader(
		cycleASpec(),
		cycleBSpec(),
	)

	_, err := l.LoadByName("a")
	if err == nil {
		t.Fatalf("expected error for cycle, got nil")
	}
	if !strings.Contains(err.Error(), "module dependency cycle detected") {
		t.Fatalf("expected cycle error, got %v", err)
	}
}
