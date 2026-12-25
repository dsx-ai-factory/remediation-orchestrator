// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package breakfixui

import (
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// TicketSettings configures ticket links for the history pages.
type TicketSettings struct {
	Prefix     string
	BaseURL    string
	IsProvider bool
}

var (
	// Explicit-prefix mappings accept project-number IDs such as OPS-42 as well
	// as provider IDs such as 123456 and 123e4567-e89b-12d3-a456-426614174000.
	supportedTicketKeyPattern = regexp.MustCompile(`^(?:[A-Za-z0-9_]+-[0-9]+|[0-9]+|[A-Fa-f0-9]{8}-[A-Fa-f0-9]{4}-[A-Fa-f0-9]{4}-[A-Fa-f0-9]{4}-[A-Fa-f0-9]{12})$`)
	// An empty-prefix mapping accepts 123456 and canonical UUIDs, but not OPS-42,
	// so it cannot claim tickets intended for an explicit project prefix.
	unprefixedTicketKeyPattern = regexp.MustCompile(`^(?:[0-9]+|[A-Fa-f0-9]{8}-[A-Fa-f0-9]{4}-[A-Fa-f0-9]{4}-[A-Fa-f0-9]{4}-[A-Fa-f0-9]{12})$`)
)

// TicketURLResolver resolves ticket IDs against prefixes sorted at construction.
type TicketURLResolver struct {
	ticketMap map[string]TicketSettings
	prefixes  []string
}

// NewTicketURLResolver prepares ticket settings for repeated lookups.
func NewTicketURLResolver(ticketMap map[string]TicketSettings) TicketURLResolver {
	prefixes := make([]string, 0, len(ticketMap))
	for prefix := range ticketMap {
		prefixes = append(prefixes, prefix)
	}
	sort.Slice(prefixes, func(i, j int) bool {
		return len(prefixes[i]) > len(prefixes[j])
	})
	return TicketURLResolver{ticketMap: ticketMap, prefixes: prefixes}
}

// URL returns the URL from the longest matching configured prefix. An empty
// prefix is a fallback only for numeric and UUID ticket IDs.
func (r TicketURLResolver) URL(key string) string {
	for _, prefix := range r.prefixes {
		if prefix == "" && !unprefixedTicketKeyPattern.MatchString(key) {
			continue
		}
		if strings.HasPrefix(key, prefix) {
			return ticketURL(r.ticketMap[prefix].BaseURL, key)
		}
	}
	return ""
}

// ticketURL returns a link for a prefixed, numeric, or UUID ticket ID, or an
// empty string for invalid IDs or base URLs. Restricting accepted IDs prevents
// path, query, and fragment injection before HTML rendering.
func ticketURL(baseURL, key string) string {
	if baseURL == "" || key == "" {
		return ""
	}
	if !supportedTicketKeyPattern.MatchString(key) {
		return ""
	}
	base, err := url.Parse(baseURL)
	if err != nil || (base.Scheme != "https" && base.Scheme != "http") || base.Host == "" {
		return ""
	}
	return baseURL + url.PathEscape(key)
}
