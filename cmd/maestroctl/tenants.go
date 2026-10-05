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
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sync"
)

// tenant is one tenant manifest of a matched deployment.
type tenant struct {
	deployment *deployment
	id         string
	manifest   string
}

// runTenants runs operation for every tenant of the given deployments in
// parallel, then prints each tenant's output in order. A failing tenant does
// not stop the others.
func runTenants(stdout, stderr io.Writer, deployments []deployment, operation string, run func(tenant, io.Writer) error) error {
	var tenants []tenant
	for i := range deployments {
		for _, manifest := range deployments[i].manifests {
			tenants = append(tenants, tenant{deployment: &deployments[i], id: path.Base(path.Dir(manifest)), manifest: manifest})
		}
	}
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
