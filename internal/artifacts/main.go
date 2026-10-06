// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Small utility to see what binaries are available from Remediation Orchestrator's registry and run them.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/artifacts/registry"
)

func main() {
	if len(os.Args) < 2 || os.Args[1] == "--help" || os.Args[1] == "-h" {
		fmt.Println("Usage: binaries <binary> [args...]")
		fmt.Println()
		fmt.Println("Run registered binaries by name.")
		fmt.Println()
		fmt.Println("Available binaries:")
		listBinaries()
		return
	}

	path, _, err := registry.Default.GetBinary(os.Args[1], currentPlatform())
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	cmd := exec.Command(path, os.Args[2:]...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin

	if err := cmd.Run(); err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			os.Exit(exitErr.ExitCode())
		}
		os.Exit(1)
	}
}

func listBinaries() {
	names := registry.Default.ListBinaries()
	for _, name := range names {
		fmt.Println(name)
	}
}

func currentPlatform() string {
	goos := runtime.GOOS
	goarch := runtime.GOARCH

	os := goos
	if goos == "darwin" {
		os = "macos"
	}

	arch := goarch
	if goarch == "amd64" {
		arch = "x86_64"
	}

	return os + "_" + arch
}
