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
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrepareStagesNamedManifestsWithTheirDeployments(t *testing.T) {
	root := writeTestRepository(t, map[string]string{
		"site-a": teleportDeployment("maestro-a"),
		"site-b": teleportDeployment("maestro-b"),
	}, "site-a/one", "site-a/two", "site-b/three")
	var stdout, stderr bytes.Buffer
	if err := run(t.Context(), []string{
		"scripts", "prepare", "-repository", root, "-deployments", testDeployments,
		"deployments/site-a/tenants/two/maestro.yaml", "deployments/site-a/tenants/one/maestro.yaml",
	}, &stdout, &stderr); err != nil {
		t.Fatalf("%v\n%s", err, stderr.String())
	}
	if stdout.String() != "Prepared 2 tenant bundle(s) in .prepared-bundles/\n" {
		t.Fatalf("unexpected output %q", stdout.String())
	}
	prepared := filepath.Join(root, ".prepared-bundles")
	for _, name := range []string{"maestro-repository.yaml", "deployments/site-a/deployment.yaml", "deployments/site-a/tenants/one/maestro.yaml", "deployments/site-a/tenants/two/scripts/example.star"} {
		if _, err := os.Stat(filepath.Join(prepared, filepath.FromSlash(name))); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(prepared, "deployments", "site-b")); !os.IsNotExist(err) {
		t.Fatalf("deployment without selected tenants was prepared: %v", err)
	}
}

func TestPrepareRejectsManifestOutsideMatchedDeployments(t *testing.T) {
	root := writeTestRepository(t, map[string]string{
		"site-a": teleportDeployment("maestro-a"),
		"site-b": teleportDeployment("maestro-b"),
	}, "site-a/one", "site-b/two")
	err := run(t.Context(), []string{
		"scripts", "prepare", "-repository", root, "-deployments", "deployments/site-a/deployment.yaml",
		"deployments/site-b/tenants/two/maestro.yaml",
	}, &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "is not a tenant of a deployment that -deployments matches") {
		t.Fatalf("run(prepare) error = %v", err)
	}
}
