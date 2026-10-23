// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"net/url"
	"regexp"
)

var ticketKeyPattern = regexp.MustCompile(`^[A-Za-z0-9_]+-[0-9]+$`)

// TicketURL returns a link for an issue key, or an empty string for invalid keys
// or base URLs. Keeping keys to their project-number format prevents path,
// query, and fragment injection before the URL is escaped for HTML rendering.
func TicketURL(baseURL, key string) string {
	if !ticketKeyPattern.MatchString(key) {
		return ""
	}
	base, err := url.Parse(baseURL)
	if err != nil || (base.Scheme != "https" && base.Scheme != "http") || base.Host == "" {
		return ""
	}
	return baseURL + url.PathEscape(key)
}
