// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package kubernetes

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

func TestKubernetesNodeTableProvider_GetData(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	ctx := context.Background()
	const tenantA = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	const tenantB = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	ctxA := tenantcontext.WithTenantUUIDInContext(ctx, tenantA)
	ctxB := tenantcontext.WithTenantUUIDInContext(ctx, tenantB)

	// Create activities with real DB
	a := &Activities{p: pool}

	// Insert test data
	now := time.Now().UTC()
	_, err := pool.Exec(ctx, `
		INSERT INTO kubernetes_nodes (tenant_uuid, name, cluster_name, uid, provider_id, boot_id, ready_status, taints, unschedulable, domain_label, updated_at)
		VALUES 
			($1, 'node-001', 'cluster1', 'uid-node-001', NULL, NULL, NULL, '[]', false, 'rack-a', $4),
			($1, 'node-002', 'cluster1', 'uid-node-002', 'oci://ocid1.instance.test-node-002', 'boot-node-002', 'False', '[{"key": "node.kubernetes.io/unschedulable", "value": "", "effect": "NoSchedule"}]', true, 'rack-a', $5),
			($1, 'gpu-node-001', 'cluster2', 'uid-gpu-node-001', NULL, NULL, NULL, '[{"key": "nvidia.com/gpu", "value": "true", "effect": "NoSchedule"}]', false, 'rack-gpu', $6),
			($2, 'tenant-b-node', 'cluster1', 'uid-tenant-b-node', NULL, NULL, NULL, '[]', false, 'rack-b', $7),
			($3, 'default-node', 'cluster1', 'uid-default-node', NULL, NULL, NULL, '[]', false, 'rack-default', $8)
	`, tenantA, tenantB, tenant.DefaultTenantUUID, now, now.Add(-1*time.Hour), now.Add(-2*time.Hour), now, now)
	if err != nil {
		t.Fatalf("Failed to insert test data: %v", err)
	}

	// Create the provider with real activities
	provider := &kubernetesNodeTableProvider{activities: a}

	// Test: Get all nodes
	t.Run("get all nodes", func(t *testing.T) {
		result, err := provider.GetData(ctxA, htmlutil.TableRequest{
			Page:     1,
			PageSize: 10,
		})
		if err != nil {
			t.Fatalf("GetData() error = %v", err)
		}

		if result.TotalItems != 3 {
			t.Errorf("Expected TotalItems = 3, got %d", result.TotalItems)
		}

		if len(result.Rows) != 3 {
			t.Errorf("Expected 3 rows, got %d", len(result.Rows))
		}
	})

	// Test: Filter by cluster
	t.Run("filter by cluster", func(t *testing.T) {
		result, err := provider.GetData(ctxA, htmlutil.TableRequest{
			Page:     1,
			PageSize: 10,
			Filters:  map[string]string{"cluster": "cluster1"},
		})
		if err != nil {
			t.Fatalf("GetData() error = %v", err)
		}

		if result.TotalItems != 2 {
			t.Errorf("Expected TotalItems = 2, got %d", result.TotalItems)
		}
	})

	// Test: Filter by node name
	t.Run("filter by node name", func(t *testing.T) {
		result, err := provider.GetData(ctxA, htmlutil.TableRequest{
			Page:     1,
			PageSize: 10,
			Filters:  map[string]string{"name": "gpu"},
		})
		if err != nil {
			t.Fatalf("GetData() error = %v", err)
		}

		if result.TotalItems != 1 {
			t.Errorf("Expected TotalItems = 1, got %d", result.TotalItems)
		}
	})

	// Test: Pagination
	t.Run("pagination", func(t *testing.T) {
		result, err := provider.GetData(ctxA, htmlutil.TableRequest{
			Page:     1,
			PageSize: 2,
		})
		if err != nil {
			t.Fatalf("GetData() error = %v", err)
		}

		if result.TotalItems != 3 {
			t.Errorf("Expected TotalItems = 3, got %d", result.TotalItems)
		}

		if len(result.Rows) != 2 {
			t.Errorf("Expected 2 rows on first page, got %d", len(result.Rows))
		}
	})

	// Test: Verify row data structure
	t.Run("verify row data", func(t *testing.T) {
		result, err := provider.GetData(ctxA, htmlutil.TableRequest{
			Page:     1,
			PageSize: 10,
			Filters:  map[string]string{"name": "node-002"},
		})
		if err != nil {
			t.Fatalf("GetData() error = %v", err)
		}

		if len(result.Rows) != 1 {
			t.Fatalf("Expected 1 row, got %d", len(result.Rows))
		}

		row, ok := result.Rows[0].(map[string]any)
		if !ok {
			t.Fatalf("Expected row to be map[string]any, got %T", result.Rows[0])
		}

		if row["cluster"] != "cluster1" {
			t.Errorf("Expected cluster 'cluster1', got %v", row["cluster"])
		}
		if row["name"] != "node-002" {
			t.Errorf("Expected name 'node-002', got %v", row["name"])
		}
		if row["provider_id"] != "oci://ocid1.instance.test-node-002" {
			t.Errorf("Expected provider ID 'oci://ocid1.instance.test-node-002', got %v", row["provider_id"])
		}
		if row["boot_id"] != "boot-node-002" {
			t.Errorf("Expected boot ID 'boot-node-002', got %v", row["boot_id"])
		}
		if row["ready_status"] != "False" {
			t.Errorf("Expected ready status 'False', got %v", row["ready_status"])
		}
		if row["status"] != "Cordoned" {
			t.Errorf("Expected status 'Cordoned', got %v", row["status"])
		}
	})

	t.Run("render runtime fields", func(t *testing.T) {
		table, err := newKubernetesUI(a, "").createKubernetesNodeTable()
		if err != nil {
			t.Fatalf("createKubernetesNodeTable() error = %v", err)
		}

		req := httptest.NewRequest("GET", "/kubernetes/nodes?name=node-002&page_size=10", nil).WithContext(ctxA)
		rendered, err := table.RenderWithRequest(req)
		if err != nil {
			t.Fatalf("RenderWithRequest() error = %v", err)
		}

		html := string(rendered)
		for _, expected := range []string{
			"Provider ID",
			"Boot ID",
			"Ready Status",
			"oci://ocid1.instance.test-node-002",
			"boot-node-002",
			`<nve-badge color="red-cardinal">False</nve-badge>`,
		} {
			if !strings.Contains(html, expected) {
				t.Errorf("rendered table does not contain %q", expected)
			}
		}
	})

	t.Run("tenant isolation", func(t *testing.T) {
		result, err := provider.GetData(ctxB, htmlutil.TableRequest{
			Page:     1,
			PageSize: 10,
		})
		if err != nil {
			t.Fatalf("GetData() error = %v", err)
		}
		if result.TotalItems != 1 {
			t.Fatalf("Expected TotalItems = 1, got %d", result.TotalItems)
		}
		row, ok := result.Rows[0].(map[string]any)
		if !ok {
			t.Fatalf("Expected row to be map[string]any, got %T", result.Rows[0])
		}
		if row["name"] != "tenant-b-node" {
			t.Fatalf("Expected tenant B node, got %v", row["name"])
		}
	})
}

func TestKubernetesDomainsTableProvider_GetDataTenantScoped(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	ctx := context.Background()
	const tenantA = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	const tenantB = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	ctxA := tenantcontext.WithTenantUUIDInContext(ctx, tenantA)
	ctxB := tenantcontext.WithTenantUUIDInContext(ctx, tenantB)

	a := &Activities{p: pool}

	now := time.Now().UTC()
	_, err := pool.Exec(ctx, `
		INSERT INTO kubernetes_nodes (tenant_uuid, name, cluster_name, uid, taints, unschedulable, domain_label, updated_at)
		VALUES
			($1, 'node-001', 'cluster1', 'uid-domain-001', '[]', false, 'rack-a', $4),
			($1, 'node-002', 'cluster1', 'uid-domain-002', '[]', false, 'rack-a', $5),
			($1, 'gpu-node-001', 'cluster2', 'uid-domain-gpu', '[]', false, 'rack-gpu', $6),
			($2, 'tenant-b-node', 'cluster1', 'uid-domain-b', '[]', false, 'rack-b', $7),
			($3, 'default-node', 'cluster1', 'uid-domain-default', '[]', false, 'rack-default', $8)
	`, tenantA, tenantB, tenant.DefaultTenantUUID, now, now, now, now, now)
	if err != nil {
		t.Fatalf("Failed to insert test data: %v", err)
	}

	provider := &kubernetesDomainsTableProvider{activities: a}

	resultA, err := provider.GetData(ctxA, htmlutil.TableRequest{Page: 1, PageSize: 10})
	if err != nil {
		t.Fatalf("GetData(ctxA) error = %v", err)
	}
	if resultA.TotalItems != 2 {
		t.Fatalf("tenant A TotalItems = %d, want 2", resultA.TotalItems)
	}

	resultB, err := provider.GetData(ctxB, htmlutil.TableRequest{Page: 1, PageSize: 10})
	if err != nil {
		t.Fatalf("GetData(ctxB) error = %v", err)
	}
	if resultB.TotalItems != 1 {
		t.Fatalf("tenant B TotalItems = %d, want 1", resultB.TotalItems)
	}
	row, ok := resultB.Rows[0].(map[string]any)
	if !ok {
		t.Fatalf("Expected row to be map[string]any, got %T", resultB.Rows[0])
	}
	if row["domain"] != "rack-b" {
		t.Fatalf("tenant B domain = %v, want rack-b", row["domain"])
	}
}
