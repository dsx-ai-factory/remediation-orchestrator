// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/dsx-ai-factory/remediation-orchestrator/rules/go/private/openapi_generator/internal"
)

func main() {
	var (
		dir    = flag.String("dir", "", "Directory containing Go files to concatenate")
		output = flag.String("output", "", "Output file path")
	)

	flag.Parse()

	if *dir == "" {
		log.Fatal("Error: -dir flag is required")
	}

	if *output == "" {
		log.Fatal("Error: -output flag is required")
	}

	result, err := internal.ParseGoFiles(*dir)
	if err != nil {
		log.Fatalf("Error parsing Go files: %v", err)
	}

	file, err := os.Create(*output)
	if err != nil {
		log.Fatalf("Error creating output file: %v", err)
	}
	defer file.Close()

	if err := internal.WriteConcatenated(file, result); err != nil {
		log.Fatalf("Error writing output: %v", err)
	}

	fmt.Printf("Successfully concatenated Go files from %s to %s\n", *dir, *output)
}
