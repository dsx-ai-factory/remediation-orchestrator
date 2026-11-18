// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package modulecatalog describes module lifecycle and prerequisites without
// constructing modules, validating tenant configuration, or contacting services.
package modulecatalog

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
)

type Lifecycle string

const (
	Experimental Lifecycle = "Experimental"
	Stable       Lifecycle = "Stable"
	Deprecated   Lifecycle = "Deprecated"
)

func (l Lifecycle) Description() string {
	switch l {
	case Experimental:
		return "For evaluation. Interfaces, configuration, and behavior may change incompatibly."
	case Stable:
		return "Maintainer-recommended for the documented conditions and guarantees. Review prerequisites before deployment."
	case Deprecated:
		return "Avoid new adoption. Follow the module's replacement and retirement guidance."
	default:
		return ""
	}
}

type Entry struct {
	Name          string    `json:"name"`
	Family        bool      `json:"family,omitempty"`
	Lifecycle     Lifecycle `json:"lifecycle,omitempty"`
	Prerequisites string    `json:"prerequisites,omitempty"`
	Guidance      string    `json:"guidance,omitempty"`
	Setup         string    `json:"setup,omitempty"`
}

//go:embed metadata.json
var metadata []byte

// Load joins sparse metadata with linked registrations. Modules and families
// without a lifecycle override inherit the Experimental project default.
// Import modules/all in the public generator to include the complete inventory.
func Load() ([]Entry, error) {
	families := make([]string, 0)
	for _, family := range modules.RegisteredFamilies() {
		families = append(families, family.Prefix)
	}
	return Parse(metadata, modules.RegisteredNames(), families)
}

// Parse returns every registered module and family, applying sparse overrides.
// A family's designation describes its configured instances, never its siblings.
func Parse(data []byte, names, families []string) ([]Entry, error) {
	var overrides []Entry
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&overrides); err != nil {
		return nil, fmt.Errorf("decode module metadata: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, fmt.Errorf("module metadata must contain one JSON array")
	}
	type key struct {
		name   string
		family bool
	}
	inventory := make(map[key]Entry)
	for _, name := range names {
		inventory[key{name, false}] = Entry{Name: name, Lifecycle: Experimental}
	}
	for _, name := range families {
		inventory[key{name, true}] = Entry{Name: name, Family: true, Lifecycle: Experimental}
	}
	seen := make(map[key]bool)
	for _, entry := range overrides {
		k := key{entry.Name, entry.Family}
		if _, ok := inventory[k]; !ok {
			return nil, fmt.Errorf("metadata for unknown registration %q (family=%t)", entry.Name, entry.Family)
		}
		if seen[k] {
			return nil, fmt.Errorf("duplicate metadata for %q (family=%t)", entry.Name, entry.Family)
		}
		if entry.Lifecycle == "" {
			entry.Lifecycle = Experimental
		}
		if entry.Lifecycle.Description() == "" {
			return nil, fmt.Errorf("invalid lifecycle %q for %q", entry.Lifecycle, entry.Name)
		}
		if entry.Lifecycle == Deprecated && strings.TrimSpace(entry.Guidance) == "" {
			return nil, fmt.Errorf("deprecated module %q needs replacement and retirement guidance", entry.Name)
		}
		seen[k] = true
		inventory[k] = entry
	}
	entries := make([]Entry, 0, len(inventory))
	for _, entry := range inventory {
		entries = append(entries, entry)
	}
	slices.SortFunc(entries, func(a, b Entry) int {
		if n := strings.Compare(a.Name, b.Name); n != 0 {
			return n
		}
		if a.Family == b.Family {
			return 0
		}
		if a.Family {
			return 1
		}
		return -1
	})
	return entries, nil
}

// Lookup uses the same exact-registration precedence as module loading.
// An exact registration never inherits another registration's family override.
func Lookup(entries []Entry, name string) (Entry, bool) {
	return lookup(entries, name, modules.RegisteredNames())
}

func lookup(entries []Entry, name string, exactRegistrations []string) (Entry, bool) {
	for _, entry := range entries {
		if !entry.Family && entry.Name == name {
			return entry, true
		}
	}
	if slices.Contains(exactRegistrations, name) {
		return Entry{}, false
	}
	for _, entry := range entries {
		if entry.Family && strings.HasPrefix(name, entry.Name) {
			return entry, true
		}
	}
	return Entry{}, false
}

func Notice(entry Entry) string {
	text := "**" + string(entry.Lifecycle) + ".** " + entry.Lifecycle.Description()
	if entry.Guidance != "" {
		text += "\n\n" + entry.Guidance
	}
	if entry.Prerequisites != "" {
		text += "\n\n### Prerequisites\n\n" + entry.Prerequisites
	}
	if entry.Setup != "" {
		text += "\n\n### Setup\n\n" + entry.Setup
	}
	return text + "\n\n"
}

// Markdown generates the checked-in catalog from the registration inventory.
func Markdown(entries []Entry) string {
	var b strings.Builder
	b.WriteString("# Module catalog\n\n<!-- Generated by docs/cmd/genstarlarkreference using module registrations and docs/internal/modulecatalog/metadata.json. -->\n\n")
	b.WriteString("Modules and named families inherit the Experimental project default unless they declare a lifecycle override. The inventory below shows each effective lifecycle. Inclusion here does not establish that external prerequisites are available or that the module has been validated for your environment.\n\n")
	b.WriteString("| Lifecycle | Meaning |\n| --- | --- |\n")
	for _, lifecycle := range []Lifecycle{Experimental, Stable, Deprecated} {
		fmt.Fprintf(&b, "| %s | %s |\n", lifecycle, lifecycle.Description())
	}
	b.WriteString("\n## Registered modules\n\n| Configuration name | Lifecycle |\n| --- | --- |\n")
	for _, entry := range entries {
		name := entry.Name
		if entry.Family {
			name += "<name> (named family)"
		}
		fmt.Fprintf(&b, "| `%s` | %s |\n", name, entry.Lifecycle)
	}
	b.WriteString("\nNames are configuration registrations, which can differ from Go package names. Named families accept operator-chosen suffixes; their effective lifecycle applies to those instances. Exact registrations use their own overrides or the project default. Builtins and auto-loaded registrations also appear in this inventory.\n\n## Module guidance\n\n")
	for _, entry := range entries {
		if entry.Prerequisites == "" && entry.Guidance == "" && entry.Setup == "" {
			continue
		}
		name := entry.Name
		if entry.Family {
			name += " (named instances)"
		}
		fmt.Fprintf(&b, "## %s\n\n%s", name, Notice(entry))
	}
	return b.String()
}
