// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package catalog joins module registrations with documentation metadata without
// constructing modules or contacting their services. It does not affect loading.
package catalog

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
)

// DefaultLifecycle applies to registrations without a lifecycle override.
const DefaultLifecycle = "experimental"

//go:embed metadata.json
var metadata []byte

// Entry describes one exact configuration name or operator-named family.
// Lifecycle is independent of setup requirements and loading permission.
type Entry struct {
	Name          string `json:"name"`
	Kind          string `json:"kind"`
	Source        string `json:"source,omitempty"`
	Lifecycle     string `json:"lifecycle,omitempty"`
	ExternalSetup string `json:"external_setup,omitempty"`
	Reason        string `json:"reason,omitempty"`
	Prerequisites string `json:"prerequisites,omitempty"`
	Guide         string `json:"guide,omitempty"`
}

var overrides = mustDecode(metadata)

func mustDecode(data []byte) []Entry {
	var out []Entry
	if err := json.Unmarshal(data, &out); err != nil {
		panic(fmt.Errorf("module catalog: %w", err))
	}
	seen := map[string]bool{}
	for _, e := range out {
		key := e.Kind + ":" + e.Name
		if e.Name == "" || (e.Kind != "module" && e.Kind != "family") || seen[key] {
			panic(fmt.Errorf("module catalog: invalid or duplicate entry %q", key))
		}
		seen[key] = true
		switch e.Lifecycle {
		case "", "experimental", "production", "deprecated":
		default:
			panic(fmt.Errorf("module catalog: invalid lifecycle for %q", key))
		}
		if e.Lifecycle == "production" || e.Lifecycle == "deprecated" {
			if e.Reason == "" || e.Guide == "" {
				panic(fmt.Errorf("module catalog: lifecycle override requires reason and guide for %q", key))
			}
		}
		switch e.ExternalSetup {
		case "", "documented_setup", "adaptation_required", "no_external_setup":
		default:
			panic(fmt.Errorf("module catalog: invalid external setup for %q", key))
		}
	}
	return out
}

// Overrides returns a copy so documentation checks can reject stale overrides.
func Overrides() []Entry { return append([]Entry(nil), overrides...) }

// Entries discovers the modules linked into the caller. Import modules/all in
// public documentation tools to describe the public binary's registrations.
func Entries() []Entry {
	var out []Entry
	for _, r := range modules.RegisteredConstructs() {
		out = append(out, registrationEntry(r.Name, "module", r.NewConfig()))
	}
	for _, f := range modules.RegisteredFamilies() {
		out = append(out, registrationEntry(f.Prefix, "family", f.Instance(f.Prefix+"example").NewConfig()))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name == out[j].Name {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func registrationEntry(name, kind string, cfg modules.ModuleConfig) Entry {
	source := strings.TrimPrefix(reflect.TypeOf(cfg).Elem().PkgPath(), "github.com/dsx-ai-factory/remediation-orchestrator/")
	e := Entry{
		Name: name, Kind: kind, Source: source, Lifecycle: DefaultLifecycle,
		ExternalSetup: "no_external_setup", Reason: "Setup requirements have not been recorded.",
		Prerequisites: "Review the implementation and supply and validate its dependencies before use.", Guide: source,
	}
	for _, o := range overrides {
		if o.Name != name || o.Kind != kind {
			continue
		}
		if o.Source != "" {
			e.Source = o.Source
			e.Guide = o.Source
		}
		if o.Lifecycle != "" {
			e.Lifecycle = o.Lifecycle
		}
		if o.ExternalSetup != "" {
			e.ExternalSetup = o.ExternalSetup
		}
		if o.Reason != "" {
			e.Reason = o.Reason
		}
		if o.Prerequisites != "" {
			e.Prerequisites = o.Prerequisites
		}
		if o.Guide != "" {
			e.Guide = o.Guide
		}
	}
	return e
}

// Lookup gives exact registrations precedence over named families, matching
// the loader. Extensions without documentation still inherit Experimental.
func Lookup(name string) (Entry, bool) {
	entries := Entries()
	for _, e := range entries {
		if e.Kind == "module" && e.Name == name {
			return e, true
		}
	}
	for _, e := range entries {
		if e.Kind == "family" && strings.HasPrefix(name, e.Name) {
			return e, true
		}
	}
	return Entry{Name: name, Lifecycle: DefaultLifecycle}, false
}

// LifecycleLabel is the designation shown in documentation.
func (e Entry) LifecycleLabel() string {
	switch e.Lifecycle {
	case "production":
		return "Production"
	case "deprecated":
		return "Deprecated"
	default:
		return "Experimental"
	}
}

// Label describes setup documentation independently of lifecycle.
func (e Entry) Label() string {
	switch e.ExternalSetup {
	case "documented_setup":
		return "Documented setup"
	case "adaptation_required":
		return "Adaptation required"
	default:
		return "No external setup documented"
	}
}
