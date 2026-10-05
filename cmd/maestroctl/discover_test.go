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

func TestDiscoverMapsChangedFilesToTenants(t *testing.T) {
	root := writeTestRepository(t, map[string]string{
		"site-a": teleportDeployment("maestro-a"),
		"site-b": teleportDeployment("maestro-b"),
		"site-c": teleportDeployment("maestro-c"),
	}, "site-a/one", "site-a/two", "site-b/three", "site-c/four")
	const (
		one   = "deployments/site-a/tenants/one/maestro.yaml"
		two   = "deployments/site-a/tenants/two/maestro.yaml"
		three = "deployments/site-b/tenants/three/maestro.yaml"
	)
	tests := []struct {
		name    string
		changed []string
		want    []string
	}{
		{name: "every tenant without changed files", want: []string{one, two, three}},
		{name: "tenant file", changed: []string{"deployments/site-a/tenants/two/scripts/example.star"}, want: []string{two}},
		{name: "deployment file", changed: []string{"deployments/site-a/deployment.yaml"}, want: []string{one, two}},
		{name: "repository manifest", changed: []string{"maestro-repository.yaml"}, want: []string{one, two, three}},
		{name: "shared script", changed: []string{"_shared/shared_value.star"}, want: []string{one, two, three}},
		{name: "template", changed: []string{"_templates/value.template.star"}, want: []string{one, two, three}},
		{name: "config", changed: []string{"_configs/value-default.config.star"}, want: []string{one, two, three}},
		{name: "registry", changed: []string{"template_registry.bzl"}, want: []string{one, two, three}},
		{name: "unmatched deployment", changed: []string{"deployments/site-c/tenants/four/scripts/example.star"}},
		{name: "removed tenant", changed: []string{"deployments/site-a/tenants/gone/maestro.yaml"}},
		{name: "other file", changed: []string{"README.md", "ci/with-teleport-app.sh"}},
		{name: "tenant name prefix", changed: []string{"deployments/site-a/tenants/one-more/maestro.yaml"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			args := []string{"scripts", "discover", "-repository", root, "-deployments", "deployments/site-[ab]/deployment.yaml"}
			if test.changed != nil {
				changedFiles := filepath.Join(t.TempDir(), "changed")
				if err := os.WriteFile(changedFiles, []byte(strings.Join(test.changed, "\x00")+"\x00"), 0o644); err != nil {
					t.Fatal(err)
				}
				args = append(args, "-changed-files", changedFiles)
			}
			var stdout bytes.Buffer
			if err := run(t.Context(), args, &stdout, &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
			want := ""
			if len(test.want) > 0 {
				want = strings.Join(test.want, "\n") + "\n"
			}
			if stdout.String() != want {
				t.Fatalf("discover output = %q, want %q", stdout.String(), want)
			}
		})
	}
}

func TestDiscoverRejectsDeploymentsMatchingNothing(t *testing.T) {
	root := writeTestRepository(t, map[string]string{"site": teleportDeployment("maestro-site")}, "site/edge")
	err := run(t.Context(), []string{"scripts", "discover", "-repository", root, "-deployments", "deployments/typo/deployment.yaml"}, &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "matched no deployment.yaml") {
		t.Fatalf("run(discover) error = %v", err)
	}
}
