// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package featureflags

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
)

type recordingMux struct {
	patterns []string
}

func (m *recordingMux) Handle(pattern string, _ http.Handler) {
	m.patterns = append(m.patterns, pattern)
}

func (m *recordingMux) HandleFunc(pattern string, _ func(http.ResponseWriter, *http.Request)) {
	m.patterns = append(m.patterns, pattern)
}

func TestModule_RegisterAuthorizedRoutes(t *testing.T) {
	module := &Module{}
	rec := &recordingMux{}
	authMux := authz.NewAuthorizedMux(rec, authz.NewAllowAllAuthorizer())
	module.RegisterAuthorizedRoutes(authMux)

	want := []string{
		"GET /system/feature-flags",
		"POST /api/v1/feature-flags",
		"PUT /api/v1/feature-flags/{flag_name}",
		"DELETE /api/v1/feature-flags/{flag_name}",
		"GET /api/v1/feature-flags/ambient-state/{workflow_id}",
	}
	if len(rec.patterns) != len(want) {
		t.Fatalf("registered %d routes, want %d: %v", len(rec.patterns), len(want), rec.patterns)
	}
	for i := range want {
		if rec.patterns[i] != want[i] {
			t.Errorf("route %d = %q, want %q", i, rec.patterns[i], want[i])
		}
	}
}

func TestFeatureFlagToggleTreatsNamesAsData(t *testing.T) {
	name := `"><img src=x onerror=alert(1)>/?&'`
	markup := formatFeatureFlagToggle(toggleData{FlagName: name, Enabled: true}, true)
	doc, err := html.Parse(strings.NewReader(string(markup)))
	if err != nil {
		t.Fatal(err)
	}
	var switches, inputs int
	var visit func(*html.Node)
	visit = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "html", "head", "body":
			case "nve-switch":
				switches++
				attrs := make(map[string]string)
				for _, attr := range n.Attr {
					attrs[attr.Key] = attr.Val
				}
				if attrs["data-flag-name"] != name {
					t.Errorf("name did not round trip: %q", attrs["data-flag-name"])
				}
				endpoint, err := url.Parse(attrs["data-endpoint"])
				if err != nil {
					t.Fatal(err)
				}
				if endpoint.RawQuery != "" || endpoint.Fragment != "" || endpoint.Path != "/api/v1/feature-flags/"+name {
					t.Errorf("name changed endpoint semantics: %q", endpoint)
				}
			case "input":
				inputs++
				if len(n.Attr) != 2 || n.Attr[0].Key != "type" || n.Attr[0].Val != "checkbox" || n.Attr[1].Key != "checked" {
					t.Errorf("unexpected checkbox attributes: %v", n.Attr)
				}
			default:
				t.Errorf("flag name injected element %q", n.Data)
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			visit(child)
		}
	}
	visit(doc)
	if switches != 1 || inputs != 1 {
		t.Errorf("got %d switches and %d inputs", switches, inputs)
	}
}
