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
