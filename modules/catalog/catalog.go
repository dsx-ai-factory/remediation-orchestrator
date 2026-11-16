// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package catalog describes external setup requirements without constructing
// modules or contacting their services. It does not change module loading.
package catalog

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
)

//go:embed metadata.json
var metadata []byte

// Entry describes one exact configuration name or operator-named family.
// ExternalSetup describes documentation and prerequisites, not QA or support.
type Entry struct {
	Name          string `json:"name"`
	Kind          string `json:"kind"`
	Source        string `json:"source"`
	ExternalSetup string `json:"external_setup"`
	Reason        string `json:"reason"`
	Prerequisites string `json:"prerequisites"`
	Guide         string `json:"guide"`
}

var entries = mustDecode(metadata)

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
		switch e.ExternalSetup {
		case "documented_setup", "adaptation_required", "no_external_setup":
		default:
			panic(fmt.Errorf("module catalog: invalid external setup for %q", key))
		}
		if e.Source == "" || e.Reason == "" || e.Prerequisites == "" || e.Guide == "" {
			panic(fmt.Errorf("module catalog: incomplete entry %q", key))
		}
	}
	return out
}

// Entries returns a copy of the documentation inventory.
func Entries() []Entry { return append([]Entry(nil), entries...) }

// Lookup resolves an exact module before applying family defaults. The caller
// must still check the requirements of the configured backend and dependencies.
func Lookup(name string) (Entry, bool) {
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
	return Entry{}, false
}

// Label is the user-facing external setup status.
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
