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
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptprepare"
)

func newDiscoverCommand(stdout, stderr io.Writer) *ffcli.Command {
	flags := newFlagSet("maestroctl scripts discover", stderr)
	root, pattern := repositoryFlags(flags)
	changedFiles := flags.String("changed-files", "", "file of NUL-separated changed paths, as git diff --name-only -z writes, or - for standard input; without it every tenant is selected")
	baseRegistry := flags.String("base-registry", "", "file holding template_registry.bzl before the changes; without it a registry change selects every tenant")
	skip := skipFlag{}
	flags.Var(skip, "skip", "deployment or deployment/tenant to leave out; repeat for each")
	return &ffcli.Command{
		Name:       "discover",
		ShortUsage: "maestroctl scripts discover [-repository DIR] -deployments GLOB [-changed-files FILE|-] [-base-registry FILE] [-skip DEPLOYMENT[/TENANT] ...]",
		ShortHelp:  "List the tenant manifests that changed files affect.",
		LongHelp: `EXAMPLES
  # Every tenant
  maestroctl scripts discover -deployments 'deployments/*/deployment.yaml'

  # Tenants that changes since origin/main affect
  git diff --no-renames --name-only -z origin/main HEAD |
    maestroctl scripts discover -deployments 'deployments/*/deployment.yaml' -changed-files -

  # The same, narrowing a template registry change to the tenants it moves
  git show origin/main:template_registry.bzl > base-registry
  git diff --no-renames --name-only -z origin/main HEAD |
    maestroctl scripts discover -deployments 'deployments/*/deployment.yaml' -changed-files - -base-registry base-registry

  # Every tenant except those of site-b and the tenant one of site-a
  maestroctl scripts discover -deployments 'deployments/*/deployment.yaml' -skip site-b -skip site-a/one`,
		FlagSet: flags,
		Exec: func(ctx context.Context, args []string) error {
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
			entries := map[string]bool{}
			for _, deployment := range deployments {
				entries[deployment.name] = true
				for _, manifest := range deployment.manifests {
					entries[tenantEntry(deployment, manifest)] = true
				}
			}
			for _, entry := range slices.Sorted(maps.Keys(skip)) {
				if !entries[entry] {
					return fmt.Errorf("-skip %q matched no deployment or tenant", entry)
				}
			}
			var changed []string
			var reached map[string]bool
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
				var base []byte
				if *baseRegistry != "" {
					if base, err = os.ReadFile(*baseRegistry); err != nil {
						return fmt.Errorf("read base registry: %w", err)
					}
				}
				var manifests []string
				for _, deployment := range deployments {
					manifests = append(manifests, deployment.manifests...)
				}
				if reached, err = scriptprepare.Changed(ctx, *root, manifests, changed, base); err != nil {
					return err
				}
			}
			for _, deployment := range deployments {
				for _, manifest := range deployment.manifests {
					if *changedFiles != "" && !reached[manifest] && !affected(changed, deployment, manifest) {
						continue
					}
					if skip[deployment.name] || skip[tenantEntry(deployment, manifest)] {
						if _, err := fmt.Fprintln(stderr, "skipping", manifest); err != nil {
							return err
						}
						continue
					}
					if _, err := fmt.Fprintln(stdout, manifest); err != nil {
						return err
					}
				}
			}
			return nil
		},
	}
}

// affected reports whether a changed file is the tenant's own or its deployment's.
func affected(changed []string, deployment deployment, manifest string) bool {
	for _, file := range changed {
		if file == deployment.file || strings.HasPrefix(file, path.Dir(manifest)+"/") {
			return true
		}
	}
	return false
}

// tenantEntry is the -skip entry that names one tenant of a deployment.
func tenantEntry(deployment deployment, manifest string) string {
	return deployment.name + "/" + path.Base(path.Dir(manifest))
}

// skipFlag collects repeated -skip entries.
type skipFlag map[string]bool

func (skip skipFlag) String() string {
	return ""
}

func (skip skipFlag) Set(value string) error {
	skip[value] = true
	return nil
}
