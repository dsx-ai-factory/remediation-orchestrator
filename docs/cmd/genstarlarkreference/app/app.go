// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package app

import (
	"flag"
	"fmt"
	"os"

	"github.com/dsx-ai-factory/remediation-orchestrator/docs/internal/starlarkreference"
)

// Run generates the Starlark reference from os.Args and exits the process on
// failure. extraModuleConfig is appended to the -module-config file, so a
// binary that links more modules can document their tables too.
func Run(extraModuleConfig string) {
	outJSON := flag.String("out-json", "", "output JSON file")
	outDocsDir := flag.String("out-docs-dir", "", "output directory for generated MDX pages")
	starlarkSpec := flag.String("starlark-spec", "", "vendored Starlark spec.md file")
	moduleConfig := flag.String("module-config", "", "Remediation Orchestrator module TOML config for static module docs")
	flag.Parse()

	if *outJSON == "" {
		exitf("-out-json is required")
	}
	if *outDocsDir == "" {
		exitf("-out-docs-dir is required")
	}
	if *starlarkSpec == "" {
		exitf("-starlark-spec is required")
	}

	specData, err := os.ReadFile(*starlarkSpec)
	if err != nil {
		exitf("read Starlark spec: %v", err)
	}

	var moduleConfigData []byte
	if *moduleConfig != "" {
		moduleConfigData, err = os.ReadFile(*moduleConfig)
		if err != nil {
			exitf("read module config: %v", err)
		}
	}

	ref, err := starlarkreference.Generate(starlarkreference.ParseSpecDocs(specData), string(moduleConfigData)+"\n"+extraModuleConfig)
	if err != nil {
		exitf("%v", err)
	}

	if err := starlarkreference.WriteJSON(*outJSON, ref); err != nil {
		exitf("%v", err)
	}
	if err := starlarkreference.WritePages(*outDocsDir, ref); err != nil {
		exitf("%v", err)
	}
}

func exitf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "genstarlarkreference: "+format+"\n", args...)
	os.Exit(1)
}
