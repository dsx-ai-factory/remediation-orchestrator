// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// The inventory imports registrations without initializing module services.
package main

import (
	"encoding/json"
	"fmt"
	"os"

	_ "github.com/dsx-ai-factory/remediation-orchestrator/modules/all"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/catalog"
)

func main() {
	entries := catalog.Entries()
	registered := map[string]bool{}
	for _, e := range entries {
		registered[e.Kind+":"+e.Name] = true
	}
	for _, e := range catalog.Overrides() {
		if !registered[e.Kind+":"+e.Name] {
			fmt.Fprintf(os.Stderr, "module catalog: override for unregistered %s %q\n", e.Kind, e.Name)
			os.Exit(1)
		}
	}
	if err := json.NewEncoder(os.Stdout).Encode(entries); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
