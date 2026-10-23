// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/dsx-ai-factory/remediation-orchestrator/docs/internal/helmdocs"
)

func main() {
	inventory := flag.String("inventory", "", "Helm document inventory JSON")
	root := flag.String("helm-root", "", "canonical Helm source directory")
	output := flag.String("out-docs-dir", "", "generated CommonMark directory")
	flag.Parse()
	if err := generate(*inventory, *root, *output); err != nil {
		fmt.Fprintln(os.Stderr, "genhelmdocs:", err)
		os.Exit(1)
	}
}

func generate(inventory, root, output string) error {
	if inventory == "" || root == "" || output == "" {
		return fmt.Errorf("-inventory, -helm-root and -out-docs-dir are required")
	}
	data, err := os.ReadFile(inventory)
	if err != nil {
		return err
	}
	docs, err := helmdocs.Load(data)
	if err != nil {
		return err
	}
	return helmdocs.WritePages(root, output, docs)
}
