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
	"fmt"
	"io"
	"path/filepath"
	"slices"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptprepare"
)

const preparedBundles = ".prepared-bundles"

func newPrepareCommand(stdout, stderr io.Writer) *ffcli.Command {
	flags := newFlagSet("maestroctl scripts prepare", stderr)
	root, pattern := repositoryFlags(flags)
	return &ffcli.Command{
		Name:       "prepare",
		ShortUsage: "maestroctl scripts prepare [-repository DIR] -deployments GLOB [tenant-manifest ...]",
		ShortHelp:  "Stage tenant bundles with their generated scripts in " + preparedBundles + ".",
		LongHelp: `EXAMPLES
  # One tenant
  maestroctl scripts prepare -deployments 'deployments/*/deployment.yaml' deployments/site/tenants/edge/maestro.yaml

  # Every tenant that discover selects
  maestroctl scripts prepare -deployments 'deployments/*/deployment.yaml' \
    $(maestroctl scripts discover -deployments 'deployments/*/deployment.yaml')`,
		FlagSet: flags,
		Exec: func(ctx context.Context, manifests []string) error {
			deployments, err := findDeployments(*root, *pattern)
			if err != nil {
				return err
			}
			matched := map[string]bool{}
			for _, deployment := range deployments {
				for _, manifest := range deployment.manifests {
					matched[manifest] = true
				}
			}
			slices.Sort(manifests)
			manifests = slices.Compact(manifests)
			for _, manifest := range manifests {
				if !matched[manifest] {
					return fmt.Errorf("manifest %q is not a tenant of a deployment that -deployments matches", manifest)
				}
			}
			if err = scriptprepare.Prepare(ctx, *root, filepath.Join(*root, preparedBundles), manifests, nil); err != nil {
				return err
			}
			_, err = fmt.Fprintf(stdout, "Prepared %d tenant bundle(s) in %s/\n", len(manifests), preparedBundles)
			return err
		},
	}
}
