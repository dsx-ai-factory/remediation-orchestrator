// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package secrets

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestResolveEnvironment(t *testing.T) {
	// Transporting these bytes to the host literally is sshexec's contract and
	// is covered there; this only pins the resolution itself.
	t.Run("only placeholders resolve, and the input is left alone", func(t *testing.T) {
		const placeholder = "{secret:placeholder_name}"
		const unchangedValue = "prefix {secret:not_a_placeholder} suffix"
		const resolvedValue = "single' double\"\n"
		input := map[string]string{
			"SECRET":    placeholder,
			"UNCHANGED": unchangedValue,
		}

		getterCalls := 0
		resolved, err := ResolveEnvironment(t.Context(), input, func(_ context.Context, secretName string) (string, error) {
			getterCalls++
			if secretName != "placeholder_name" {
				t.Errorf("secret name = %q, want placeholder_name", secretName)
			}
			return resolvedValue, nil
		})
		if err != nil {
			t.Fatalf("ResolveEnvironment() error = %v", err)
		}
		if getterCalls != 1 {
			t.Errorf("secret getter calls = %d, want 1", getterCalls)
		}
		if input["SECRET"] != placeholder || input["UNCHANGED"] != unchangedValue {
			t.Error("ResolveEnvironment() mutated its input")
		}
		if resolved["SECRET"] != resolvedValue {
			t.Error("ResolveEnvironment() did not resolve the placeholder")
		}
		if resolved["UNCHANGED"] != unchangedValue {
			t.Error("ResolveEnvironment() changed a non-placeholder value")
		}
	})

	t.Run("getter error is deterministic and value-free", func(t *testing.T) {
		const sensitiveValue = "sensitive-non-placeholder-value"
		input := map[string]string{
			"ZED":       "{secret:zed_secret}",
			"UNCHANGED": sensitiveValue,
			"ALPHA":     "{secret:alpha_secret}",
		}
		getterErr := errors.New("secret getter failed")
		getterCalls := 0

		resolved, err := ResolveEnvironment(t.Context(), input, func(_ context.Context, secretName string) (string, error) {
			getterCalls++
			if secretName != "alpha_secret" {
				t.Errorf("first secret name = %q, want alpha_secret", secretName)
			}
			return "", getterErr
		})
		if !errors.Is(err, getterErr) {
			t.Errorf("ResolveEnvironment() error = %v, want getter error", err)
		}
		if resolved != nil {
			t.Error("ResolveEnvironment() returned a partial environment")
		}
		if getterCalls != 1 {
			t.Errorf("secret getter calls = %d, want 1", getterCalls)
		}
		if input["ALPHA"] != "{secret:alpha_secret}" || input["UNCHANGED"] != sensitiveValue || input["ZED"] != "{secret:zed_secret}" {
			t.Error("ResolveEnvironment() mutated its input after a getter error")
		}
		for _, value := range input {
			if strings.Contains(err.Error(), value) {
				t.Error("ResolveEnvironment() error included an environment value")
			}
		}
	})
}

func TestNamesFromEnvironment(t *testing.T) {
	names := NamesFromEnvironment(map[string]string{
		"B_SECRET": "{secret:beta}",
		"PLAIN":    "literal",
		"A_SECRET": "{secret:alpha}",
		"PARTIAL":  "prefix {secret:not_a_reference}",
	})
	// Deterministic key order makes the collected names safe to use from
	// workflow code.
	if len(names) != 2 || names[0] != "alpha" || names[1] != "beta" {
		t.Errorf("NamesFromEnvironment() = %v, want [alpha beta]", names)
	}
}
