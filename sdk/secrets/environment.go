// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package secrets

import (
	"context"
	"regexp"

	"go.temporal.io/sdk/workflow"
)

// Environment values of the exact form "{secret:name}" are references to a
// provided secret. The whole value must match: a placeholder embedded in a
// longer string is passed through literally.
var secretPlaceholderRegex = regexp.MustCompile(`^\{secret:(\w+)\}$`)

// ResolveEnvironment returns a copy of input with every secret reference
// replaced by its value from getSecret (typically Get). Activities call it so
// a reference is never exported literally onto a remote host; a failed lookup
// aborts the whole resolution rather than producing a partial environment.
func ResolveEnvironment(ctx context.Context, input map[string]string, getSecret func(context.Context, string) (string, error)) (map[string]string, error) {
	environment := make(map[string]string, len(input))
	for _, envVarName := range workflow.DeterministicKeys(input) {
		value := input[envVarName]
		if secretName, ok := nameIfValueIsSecret(value); ok {
			resolved, err := getSecret(ctx, secretName)
			if err != nil {
				return nil, err
			}
			value = resolved
		}
		environment[envVarName] = value
	}
	return environment, nil
}

// NamesFromEnvironment collects the secret names an environment references so
// a workflow can Provide them before invoking the activity that resolves them.
func NamesFromEnvironment(env map[string]string) []string {
	secretNames := []string{}
	for _, envVarName := range workflow.DeterministicKeys(env) {
		secretName, ok := nameIfValueIsSecret(env[envVarName])
		if ok {
			secretNames = append(secretNames, secretName)
		}
	}
	return secretNames
}

func nameIfValueIsSecret(value string) (string, bool) {
	matches := secretPlaceholderRegex.FindStringSubmatch(value)
	if len(matches) == 0 {
		return "", false
	}
	return matches[1], true
}
