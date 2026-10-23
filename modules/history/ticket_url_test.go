// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package history

import (
	"strings"
	"testing"

	"golang.org/x/net/html"
)

func TestTicketURLRejectsNonIssueKeys(t *testing.T) {
	base := "https://tickets.example.com/browse/"
	for _, key := range []string{"", "ISSUE-1/../../other", "ISSUE-1?admin=1", "ISSUE-1#other", "ISSUE-1%2f..", `ISSUE-1" onmouseover="alert(1)`, "../other", "ISSUE-"} {
		if got := TicketURL(base, key); got != "" {
			t.Errorf("TicketURL(%q) = %q, want no link", key, got)
		}
	}
	if got := TicketURL(base, "ISSUE-42"); got != base+"ISSUE-42" {
		t.Errorf("ordinary ticket URL = %q", got)
	}
	if got := TicketURL("javascript:alert(1)", "ISSUE-42"); got != "" {
		t.Error("unsafe configured scheme became a link")
	}
}

func TestHistoryTicketLinksAreEscapedOnce(t *testing.T) {
	base := "https://tickets.example.com/view?source=history&key="
	formatter := CreateTagsSubRowFormatter(map[string]TicketSettings{"ISSUE": {BaseURL: base}})
	for _, key := range []string{"ISSUE-42", "ISSUE-1/../../other", `ISSUE-1"><img src=x onerror=alert(1)>`} {
		rendered := formatter(map[string]any{"tags": map[string]string{"ticket": key}})
		doc, err := html.Parse(strings.NewReader(string(rendered)))
		if err != nil {
			t.Fatal(err)
		}
		var hrefs []string
		var visit func(*html.Node)
		visit = func(n *html.Node) {
			if n.Type == html.ElementNode {
				if n.Data == "img" {
					t.Error("ticket injected markup")
				}
				for _, attr := range n.Attr {
					if strings.HasPrefix(attr.Key, "on") && n.Data != "nve-copy-button" {
						t.Error("ticket injected an event handler")
					}
					if n.Data == "a" && attr.Key == "href" {
						hrefs = append(hrefs, attr.Val)
					}
				}
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				visit(c)
			}
		}
		visit(doc)
		if key == "ISSUE-42" {
			if len(hrefs) != 1 || hrefs[0] != base+key {
				t.Errorf("decoded ticket hrefs = %q", hrefs)
			}
		} else if len(hrefs) != 0 {
			t.Errorf("invalid ticket became a link: %q", hrefs)
		}
	}
}
