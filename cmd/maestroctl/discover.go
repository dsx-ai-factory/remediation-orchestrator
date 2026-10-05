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
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptprepare"
)

func newDiscoverCommand(stdout, stderr io.Writer) *ffcli.Command {
	flags := newFlagSet("maestroctl scripts discover", stderr)
	root, pattern := repositoryFlags(flags)
	changedFiles := flags.String("changed-files", "", "file of NUL-separated changed paths, as git diff --name-only -z writes, or - for standard input; without it every tenant is selected")
	return &ffcli.Command{
		Name:       "discover",
		ShortUsage: "maestroctl scripts discover [-repository DIR] -deployments GLOB [-changed-files FILE|-]",
		ShortHelp:  "List the tenant manifests that changed files affect.",
		LongHelp: `EXAMPLES
  # Every tenant
  maestroctl scripts discover -deployments 'deployments/*/deployment.yaml'

  # Tenants that changes since origin/main affect
  git diff --no-renames --name-only -z origin/main HEAD |
    maestroctl scripts discover -deployments 'deployments/*/deployment.yaml' -changed-files -`,
		FlagSet: flags,
		Exec: func(_ context.Context, args []string) error {
			if len(args) > 0 {
				return errors.New("scripts discover accepts no arguments")
			}
			deployments, err := findDeployments(*root, *pattern)
			if err != nil {
				return err
			}
			if len(deployments) == 0 {
				return fmt.Errorf("-deployments %q matched no deployment.yaml", *pattern)
			}
			var changed []string
			if *changedFiles != "" {
				var contents []byte
				if *changedFiles == "-" {
					contents, err = io.ReadAll(os.Stdin)
				} else {
					contents, err = os.ReadFile(*changedFiles)
				}
				if err != nil {
					return fmt.Errorf("read changed files: %w", err)
				}
				changed = strings.Split(strings.TrimSuffix(string(contents), "\x00"), "\x00")
			}
			for _, deployment := range deployments {
				for _, manifest := range deployment.manifests {
					if *changedFiles == "" || affected(changed, deployment, manifest) {
						if _, err := fmt.Fprintln(stdout, manifest); err != nil {
							return err
						}
					}
				}
			}
			return nil
		},
	}
}

// affected reports whether a changed file is one maestroctl reads for the tenant.
func affected(changed []string, deployment deployment, manifest string) bool {
	for _, file := range changed {
		if scriptprepare.ReadForEveryTenant(file) || file == deployment.file || strings.HasPrefix(file, path.Dir(manifest)+"/") {
			return true
		}
	}
	return false
}
