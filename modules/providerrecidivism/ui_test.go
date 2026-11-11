// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package providerrecidivism

import (
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/staticurl"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

// TestQueryFormKeepsTheTenant pins the hidden tenant field. A GET form
// replaces the page's query string, so the tenant has to be a form field.
func TestQueryFormKeepsTheTenant(t *testing.T) {
	render := func(tc *tenant.TenantContext) string {
		t.Helper()
		ctx := tenant.NewContext(staticurl.NewContext(t.Context(), staticurl.NoopProvider()), tc)
		out, err := htmlutil.RenderTemplateBytes(ctx, uiTemplateFS, "templates/provider_recidivism.html", htmlutil.MapPage{
			"Title":       "Provider Recidivism",
			"LastUpdated": time.Time{},
			"Days":        10,
			"BaseURL":     "local-db",
		})
		if err != nil {
			t.Fatalf("render provider recidivism page: %v", err)
		}
		return string(out)
	}

	field := `name="tenant"`
	withTenant := render(&tenant.TenantContext{TenantID: "tenant&one"})
	if !strings.Contains(withTenant, field) || !strings.Contains(withTenant, `value="tenant&amp;one"`) {
		t.Errorf("query form has no tenant field for tenant&one:\n%s", withTenant)
	}
	if out := render(&tenant.TenantContext{}); strings.Contains(out, field) {
		t.Error("query form has a tenant field with no tenant selected")
	}
}
