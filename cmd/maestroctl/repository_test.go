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
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFindDeploymentsReadsDeploymentConfigs(t *testing.T) {
	tests := []struct {
		name   string
		config string
		want   string
	}{
		{name: "bearer", config: remoteDeployment("bearer", "https://maestro.example", "api://maestro/.default")},
		{name: "nvproxy", config: remoteDeployment("nvproxy", "https://maestro.example", "api://maestro/.default")},
		{name: "teleport", config: teleportDeployment("maestro-site")},
		{name: "unknown field", config: teleportDeployment("maestro-site") + "extra: true\n", want: "field extra not found"},
		{name: "trailing document", config: teleportDeployment("maestro-site") + "---\nauthentication: bearer\n", want: "must contain exactly one YAML document"},
		{name: "unsupported schema", config: strings.Replace(teleportDeployment("maestro-site"), "schema_version: 1", "schema_version: 2", 1), want: "unsupported schema_version 2"},
		{name: "unsupported authentication", config: remoteDeployment("basic", "https://maestro.example", "api://maestro/.default"), want: `unsupported authentication "basic"`},
		{name: "missing scope", config: "schema_version: 1\nauthentication: bearer\nmaestro_url: https://maestro.example\n", want: "needs maestro_url and maestro_api_scope"},
		{name: "remote with teleport app", config: remoteDeployment("nvproxy", "https://maestro.example", "api://maestro/.default") + "teleport_app: maestro-site\n", want: "no teleport_app"},
		{name: "teleport with URL", config: teleportDeployment("maestro-site") + "maestro_url: https://maestro.example\n", want: "no maestro_url"},
		{name: "invalid teleport app", config: teleportDeployment("Maestro_Site"), want: "lowercase teleport_app"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := writeTestRepository(t, map[string]string{"site": test.config}, "site/edge")
			deployments, err := findDeployments(root, testDeployments)
			if test.want != "" {
				if err == nil || !strings.Contains(err.Error(), test.want) {
					t.Fatalf("findDeployments() error = %v, want %q", err, test.want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(deployments) != 1 || deployments[0].name != "site" || deployments[0].file != "deployments/site/deployment.yaml" ||
				len(deployments[0].manifests) != 1 || deployments[0].manifests[0] != "deployments/site/tenants/edge/maestro.yaml" {
				t.Fatalf("deployments = %+v", deployments)
			}
		})
	}
}

func TestFindDeploymentsRejectsOtherLayouts(t *testing.T) {
	tests := []struct {
		name    string
		pattern string
		tenant  string
		want    string
	}{
		{name: "tenant file", pattern: "deployments/*/tenants/*/maestro.yaml", tenant: "site/edge", want: "must only match deployments/<deployment>/deployment.yaml"},
		{name: "invalid tenant name", pattern: testDeployments, tenant: "site/Edge", want: "must be deployments/<deployment>/tenants/<tenant>/maestro.yaml"},
		{name: "missing pattern", tenant: "site/edge", want: "-deployments is required"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := writeTestRepository(t, map[string]string{"site": teleportDeployment("maestro-site")}, test.tenant)
			if _, err := findDeployments(root, test.pattern); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("findDeployments() error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestFindDeploymentsRejectsDeploymentsOutsideRepository(t *testing.T) {
	deployments := map[string]string{"site": teleportDeployment("maestro-site")}
	root := writeTestRepository(t, deployments, "site/edge")
	outside, err := filepath.Rel(root, writeTestRepository(t, deployments, "site/edge"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = findDeployments(root, filepath.ToSlash(outside)+"/deployments/*/deployment.yaml")
	if err == nil || !strings.Contains(err.Error(), "must only match deployments/<deployment>/deployment.yaml") {
		t.Fatalf("findDeployments() error = %v", err)
	}
}

func TestFindDeploymentsRequiresTenantManifests(t *testing.T) {
	root := writeTestRepository(t, map[string]string{"site": teleportDeployment("maestro-site")}, "site/edge")
	tenants := filepath.Join(root, "deployments", "site", "tenants")
	if err := os.WriteFile(filepath.Join(tenants, "README.md"), []byte("Tenants\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	deployments, err := findDeployments(root, testDeployments)
	if err != nil || len(deployments) != 1 || len(deployments[0].manifests) != 1 {
		t.Fatalf("findDeployments() = %+v, %v; want one tenant", deployments, err)
	}

	if err = os.MkdirAll(filepath.Join(tenants, "typo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(tenants, "typo", "maestro.yml"), []byte("schema_version: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = findDeployments(root, testDeployments)
	if err == nil || err.Error() != "tenant directory deployments/site/tenants/typo has no maestro.yaml" {
		t.Fatalf("findDeployments() error = %v", err)
	}
}

func TestFindDeploymentsRejectsSymlinkedTenants(t *testing.T) {
	for _, target := range []string{"edge", "edge/maestro.yaml"} {
		root := writeTestRepository(t, map[string]string{"site": teleportDeployment("maestro-site")}, "site/edge")
		tenants := filepath.Join(root, "deployments", "site", "tenants")
		if err := os.Symlink(filepath.Join(tenants, filepath.FromSlash(target)), filepath.Join(tenants, "linked")); err != nil {
			t.Fatal(err)
		}
		_, err := findDeployments(root, testDeployments)
		if err == nil || err.Error() != "source symlink is not supported: deployments/site/tenants/linked" {
			t.Fatalf("findDeployments() with a tenant link to %s error = %v", target, err)
		}
	}
}
