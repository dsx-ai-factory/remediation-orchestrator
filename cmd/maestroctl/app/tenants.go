// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sync"
)

// tenant is one tenant directory of a matched deployment and the file that
// defines it: maestro.yaml for scripts, configuration.toml for config.
type tenant struct {
	deployment *deployment
	id         string
	file       string
}

// scriptTenants returns one tenant per script bundle manifest.
func scriptTenants(deployments []deployment) []tenant {
	return tenantsOf(deployments, func(deployment *deployment) []string { return deployment.manifests })
}

func tenantsOf(deployments []deployment, files func(*deployment) []string) []tenant {
	var tenants []tenant
	for i := range deployments {
		for _, file := range files(&deployments[i]) {
			tenants = append(tenants, tenant{deployment: &deployments[i], id: path.Base(path.Dir(file)), file: file})
		}
	}
	return tenants
}

// runTenants runs operation for every tenant in parallel, then prints each
// tenant's output in order. A failing tenant does not stop the others.
func runTenants(stdout, stderr io.Writer, tenants []tenant, operation string, run func(tenant, io.Writer) error) error {
	if len(tenants) == 0 {
		_, err := fmt.Fprintf(stdout, "No tenants to %s\n", operation)
		return err
	}

	outputs := make([]bytes.Buffer, len(tenants))
	errs := make([]error, len(tenants))
	var group sync.WaitGroup
	for i, tenant := range tenants {
		group.Go(func() { errs[i] = run(tenant, &outputs[i]) })
	}
	group.Wait()

	failed := 0
	for i, tenant := range tenants {
		if _, err := fmt.Fprintf(stdout, "%s: %s/%s\n%s", operation, tenant.deployment.name, tenant.id, outputs[i].Bytes()); err != nil {
			return err
		}
		if errs[i] != nil {
			failed++
			if _, err := fmt.Fprintf(stderr, "%s failed for %s/%s: %v\n", operation, tenant.deployment.name, tenant.id, errs[i]); err != nil {
				return err
			}
		}
	}
	if failed > 0 {
		return fmt.Errorf("%s failed for %d of %d tenants", operation, failed, len(tenants))
	}
	return nil
}

// writeResult writes value as results/<deployment>/<tenant>/name when results is set.
func (t tenant) writeResult(results, name string, value any) error {
	if results == "" {
		return nil
	}
	directory := filepath.Join(results, t.deployment.name, t.id)
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return err
	}
	var contents bytes.Buffer
	if err := writeIndentedJSON(&contents, value); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(directory, name), contents.Bytes(), 0o644)
}
