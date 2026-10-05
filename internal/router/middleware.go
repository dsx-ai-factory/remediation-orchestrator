// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package router

import (
	"net/http"
	"net/url"
	"strings"
)

// demangleNVProxyPath is middleware that corrects a specific URL mangling issue
// observed with NVProxy during initial auth
// These proxies can incorrectly percent-encode the '?' query separator into the path
// (e.g., /path%3Fquery), causing standard Go URL parsing to fail by putting the
// intended query into RawPath and leaving RawQuery empty.
// This middleware detects this pattern (empty RawQuery + path unescaping to contain '?')
// and issues a 307 Temporary Redirect to the correctly formed URL.
func demangleNVProxyPath(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// If RawQuery is non-empty, the standard parser successfully found a query string,
		// so the proxy issue didn't occur or doesn't apply. Skip the check.
		if r.URL.RawQuery != "" {
			next.ServeHTTP(w, r)
			return
		}

		// Try unescaping the path. If it reveals a '?', it indicates the separator
		// was likely encoded into the path.
		unescapedPath, err := url.PathUnescape(r.URL.RawPath)
		if err != nil || !strings.Contains(unescapedPath, "?") {
			// Unescaping failed or didn't reveal a '?', proceed normally.
			next.ServeHTTP(w, r)
			return
		}

		// Split the unescaped path at the first '?' to recover the intended path and query.
		parts := strings.SplitN(unescapedPath, "?", 2)
		if len(parts) != 2 {
			// This should be unreachable if strings.Contains found '?', but handle defensively.
			next.ServeHTTP(w, r)
			return
		}

		originalParts := strings.SplitN(r.URL.RawPath, `%3F`, 2)
		if len(originalParts) != 2 {
			// This should be unreachable if strings.Contains found '?', but handle defensively.
			next.ServeHTTP(w, r)
			return
		}

		actualPath := parts[0]

		// use the original raw query, but replace the encoded separator with the unencoded one
		// we don't want to replace `%20` with ` ` because that'll break the escaping
		actualRawQuery := originalParts[1]
		actualRawQuery = strings.Replace(actualRawQuery, `%26`, `&`, 1)

		// Reconstruct the target URL using the recovered components.
		targetURL := url.URL{
			Scheme:   r.URL.Scheme,
			Host:     r.Host, // r.Host is the 'Host:' header from the original request
			Path:     actualPath,
			RawQuery: actualRawQuery,
		}

		// Infer scheme if missing (common case)
		if targetURL.Scheme == "" {
			if r.TLS != nil {
				targetURL.Scheme = "https"
			} else {
				targetURL.Scheme = "http"
			}
		}

		// Redirect using 307 Temporary Redirect to preserve the original request method and body.
		http.Redirect(w, r, targetURL.String(), http.StatusTemporaryRedirect)
	})
}
