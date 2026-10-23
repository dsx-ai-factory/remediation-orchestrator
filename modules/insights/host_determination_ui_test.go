// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package insights

import (
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
)

func TestHostDeterminationTicketMarkupIsText(t *testing.T) {
	baseURL := `https://tickets.example.com/view?id=`
	for _, tc := range []struct {
		name, ticket string
		linked       bool
	}{
		{"markup", `ISSUE-1"><img src=x onerror="alert(1)"> & 'quoted'`, false},
		{"path traversal", "ISSUE-1/../../other", false},
		{"ordinary ticket", "ISSUE-42", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ticket := tc.ticket
			page := &hostDeterminationPage{determinationData: []*HostDetermination{{Hostname: "example-node", Ticket: ticket}}}
			ticketMap := make(map[string]history.TicketSettings)
			ticketMap["ISSUE-"] = history.TicketSettings{BaseURL: baseURL}
			table, err := page.getHostDeterminationTable(ticketMap)
			if err != nil {
				t.Fatal(err)
			}
			rendered, err := table.RenderWithRequest(httptest.NewRequest("GET", "/insights/host-determination", nil))
			if err != nil {
				t.Fatal(err)
			}
			doc, err := html.Parse(strings.NewReader(string(rendered)))
			if err != nil {
				t.Fatal(err)
			}
			foundText, foundLink := false, false
			var visit func(*html.Node)
			visit = func(n *html.Node) {
				if n.Type == html.TextNode && strings.TrimSpace(n.Data) == ticket {
					foundText = true
				}
				if n.Type == html.ElementNode {
					if n.Data == "img" {
						t.Error("ticket injected an image element")
					}
					for _, attr := range n.Attr {
						if attr.Key == "onerror" {
							t.Error("ticket injected an event handler")
						}
						if n.Data == "a" && attr.Key == "href" && attr.Val == baseURL+ticket {
							foundLink = true
						}
					}
				}
				for child := n.FirstChild; child != nil; child = child.NextSibling {
					visit(child)
				}
			}
			visit(doc)
			if !foundText {
				t.Error("literal ticket text was not preserved")
			}
			if foundLink != tc.linked {
				t.Errorf("ticket link present = %v, want %v", foundLink, tc.linked)
			}
		})
	}
}
