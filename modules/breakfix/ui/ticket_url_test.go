// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package breakfixui

import "testing"

func TestTicketURLRejectsNonIssueKeys(t *testing.T) {
	base := "https://tickets.example.com/browse/"
	for _, key := range []string{"", "ISSUE-1/../../other", "ISSUE-1?admin=1", "ISSUE-1#other", "ISSUE-1%2f..", `ISSUE-1" onmouseover="alert(1)`, "../other", "ISSUE-"} {
		if got := ticketURL(base, key); got != "" {
			t.Errorf("ticketURL(%q) = %q, want no link", key, got)
		}
	}
	for _, key := range []string{"ISSUE-42", "123456", "123e4567-e89b-12d3-a456-426614174000"} {
		if got := ticketURL(base, key); got != base+key {
			t.Errorf("ticketURL(%q) = %q", key, got)
		}
	}
	if got := ticketURL("javascript:alert(1)", "ISSUE-42"); got != "" {
		t.Error("unsafe configured scheme became a link")
	}
}

func TestTicketURLRequiresBaseURLAndTicketID(t *testing.T) {
	if got := ticketURL("", "123456"); got != "" {
		t.Errorf("missing base URL produced %q", got)
	}
	if got := ticketURL("https://tickets.example.com/browse/", ""); got != "" {
		t.Errorf("missing ticket ID produced %q", got)
	}
}

func TestTicketURLResolverUsesConfiguredPrefixes(t *testing.T) {
	ticketMap := map[string]TicketSettings{
		"":        {BaseURL: "https://provider.example.com/tickets/", IsProvider: true},
		"ISSUE":   {BaseURL: "https://jira.example.com/browse/"},
		"VENDOR-": {BaseURL: "https://support.example.com/tickets/", Prefix: "VENDOR-", IsProvider: true},
	}

	resolver := NewTicketURLResolver(ticketMap)
	for _, test := range []struct {
		key  string
		want string
	}{
		{key: "ISSUE-42", want: "https://jira.example.com/browse/ISSUE-42"},
		{key: "VENDOR-42", want: "https://support.example.com/tickets/VENDOR-42"},
		{key: "123456", want: "https://provider.example.com/tickets/123456"},
		{key: "123e4567-e89b-12d3-a456-426614174000", want: "https://provider.example.com/tickets/123e4567-e89b-12d3-a456-426614174000"},
		{key: "OTHER-42", want: ""},
		{key: "unrecognized", want: ""},
	} {
		if got := resolver.URL(test.key); got != test.want {
			t.Errorf("TicketURLResolver.URL(%q) = %q, want %q", test.key, got, test.want)
		}
	}
}

func TestHistoryTicketHrefFormatter(t *testing.T) {
	base := "https://tickets.example.com/view?source=history&key="
	formatter := makeTicketHrefFormatter(map[string]TicketSettings{"ISSUE": {BaseURL: base}})
	for _, test := range []struct {
		name string
		row  any
		want string
	}{
		{name: "ticket", row: map[string]any{"tag_ticket": "ISSUE-42"}, want: base + "ISSUE-42"},
		{name: "missing ticket", row: map[string]any{}},
		{name: "wrong ticket type", row: map[string]any{"tag_ticket": 42}},
		{name: "wrong row type", row: "ISSUE-42"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := formatter(test.row); got != test.want {
				t.Errorf("ticket href = %q, want %q", got, test.want)
			}
		})
	}
}
