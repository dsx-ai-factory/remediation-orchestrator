// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/secrets"
)

var secretPlaceholderPattern = regexp.MustCompile(`\{secret:([A-Za-z0-9_-]+)\}`)

// ProvideRequestSecrets propagates only referenced secrets to the activity,
// keeping their plaintext values out of the workflow's serialized request.
func ProvideRequestSecrets(ctx workflow.Context, request map[string]any) (workflow.Context, error) {
	names, err := SecretNamesFromRequest(request)
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return ctx, nil
	}

	return secrets.Provide(ctx, names), nil
}

// SecretNamesFromRequest validates placeholders and returns sorted, unique names
// so workflow secret propagation is deterministic.
func SecretNamesFromRequest(request map[string]any) ([]string, error) {
	names := make(map[string]struct{})
	if err := collectSecretNames(request, names); err != nil {
		return nil, err
	}

	return workflow.DeterministicKeys(names), nil
}

// ExpandSecretPlaceholders resolves placeholders from activity secrets in a copy
// of the request, keeping plaintext values out of workflow inputs.
func ExpandSecretPlaceholders(ctx context.Context, request map[string]any) (map[string]any, error) {
	if request == nil {
		return nil, nil
	}
	expanded, err := expandSecretValue(ctx, request)
	if err != nil {
		return nil, err
	}

	return expanded.(map[string]any), nil
}

func collectSecretNames(value any, names map[string]struct{}) error {
	switch value := value.(type) {
	case string:
		if err := validateSecretPlaceholders(value); err != nil {
			return err
		}
		for _, match := range secretPlaceholderPattern.FindAllStringSubmatch(value, -1) {
			names[match[1]] = struct{}{}
		}
	case map[string]any:
		for _, key := range workflow.DeterministicKeys(value) {
			if err := collectSecretNames(value[key], names); err != nil {
				return fmt.Errorf("field %q: %w", key, err)
			}
		}
	case []any:
		for i, item := range value {
			if err := collectSecretNames(item, names); err != nil {
				return fmt.Errorf("item %d: %w", i, err)
			}
		}
	}

	return nil
}

func expandSecretValue(ctx context.Context, value any) (any, error) {
	switch value := value.(type) {
	case string:
		return expandSecretString(ctx, value)
	case map[string]any:
		expanded := make(map[string]any, len(value))
		for key, item := range value {
			resolved, err := expandSecretValue(ctx, item)
			if err != nil {
				return nil, fmt.Errorf("field %q: %w", key, err)
			}
			expanded[key] = resolved
		}
		return expanded, nil
	case []any:
		expanded := make([]any, len(value))
		for i, item := range value {
			resolved, err := expandSecretValue(ctx, item)
			if err != nil {
				return nil, fmt.Errorf("item %d: %w", i, err)
			}
			expanded[i] = resolved
		}
		return expanded, nil
	default:
		return value, nil
	}
}

func expandSecretString(ctx context.Context, value string) (string, error) {
	if err := validateSecretPlaceholders(value); err != nil {
		return "", err
	}

	var expanded strings.Builder
	last := 0
	for _, location := range secretPlaceholderPattern.FindAllStringSubmatchIndex(value, -1) {
		expanded.WriteString(value[last:location[0]])
		name := value[location[2]:location[3]]

		plain, err := secrets.Get(ctx, name)
		if err != nil {
			return "", fmt.Errorf("secret %q: %w", name, err)
		}

		expanded.WriteString(plain)
		last = location[1]
	}

	expanded.WriteString(value[last:])
	return expanded.String(), nil
}

func validateSecretPlaceholders(value string) error {
	const prefix = "{secret:"
	searchFrom := 0
	for {
		index := strings.Index(value[searchFrom:], prefix)
		if index == -1 {
			return nil
		}

		start := searchFrom + index
		location := secretPlaceholderPattern.FindStringIndex(value[start:])
		if location == nil || location[0] != 0 {
			return fmt.Errorf("malformed secret placeholder; expected {secret:NAME}")
		}

		searchFrom = start + location[1]
	}
}
