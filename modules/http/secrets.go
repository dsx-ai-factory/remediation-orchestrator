// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package http

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/secrets"
)

// secretSubRE matches `{secret:NAME}` placeholders anywhere in a header value (e.g. `Bearer {secret:TOKEN}`).
// Secret names may contain letters, digits, underscores, and hyphens.
var secretSubRE = regexp.MustCompile(`\{secret:([A-Za-z0-9_-]+)\}`)

func secretNamesFromHeaderValues(headers map[string]string) ([]string, error) {
	seen := make(map[string]struct{})
	var names []string
	for _, k := range workflow.DeterministicKeys(headers) {
		v := headers[k]
		if err := validateSecretPlaceholders(v); err != nil {
			return nil, fmt.Errorf("header %q: %w", k, err)
		}
		for _, m := range secretSubRE.FindAllStringSubmatch(v, -1) {
			if len(m) < 2 {
				continue
			}
			n := m[1]
			if _, dup := seen[n]; dup {
				continue
			}
			seen[n] = struct{}{}
			names = append(names, n)
		}
	}
	return names, nil
}

func validateSecretPlaceholders(s string) error {
	const prefix = "{secret:"
	searchFrom := 0
	for {
		idx := strings.Index(s[searchFrom:], prefix)
		if idx == -1 {
			return nil
		}
		start := searchFrom + idx
		if loc := secretSubRE.FindStringIndex(s[start:]); loc != nil && loc[0] == 0 {
			searchFrom = start + loc[1]
			continue
		}
		return fmt.Errorf("malformed secret placeholder; expected {secret:NAME}")
	}
}

func expandSecretPlaceholders(ctx context.Context, s string) (string, error) {
	if err := validateSecretPlaceholders(s); err != nil {
		return "", err
	}

	var out strings.Builder
	last := 0
	for _, loc := range secretSubRE.FindAllStringSubmatchIndex(s, -1) {
		out.WriteString(s[last:loc[0]])
		name := s[loc[2]:loc[3]]
		plain, err := secrets.Get(ctx, name)
		if err != nil {
			return "", fmt.Errorf("secret %q: %w", name, err)
		}
		out.WriteString(plain)
		last = loc[1]
	}
	out.WriteString(s[last:])
	return out.String(), nil
}
