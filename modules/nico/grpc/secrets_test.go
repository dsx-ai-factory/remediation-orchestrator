// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nicogrpc

import (
	"slices"
	"strings"
	"testing"
)

func TestSecretNamesFromRequest(t *testing.T) {
	request := map[string]any{
		"password": "{secret:BMC_PASSWORD}",
		"nested": map[string]any{
			"authorization": "Bearer {secret:API_TOKEN}",
		},
		"items": []any{"{secret:BMC_PASSWORD}", "plain"},
	}
	names, err := secretNamesFromRequest(request)
	if err != nil {
		t.Fatalf("secretNamesFromRequest() error = %v", err)
	}
	if expected := []string{"API_TOKEN", "BMC_PASSWORD"}; !slices.Equal(names, expected) {
		t.Errorf("secretNamesFromRequest() = %v, expected %v", names, expected)
	}
}

func TestSecretNamesFromRequestRejectsMalformedPlaceholder(t *testing.T) {
	_, err := secretNamesFromRequest(map[string]any{"password": "{secret:NOT CLOSED"})
	if err == nil || !strings.Contains(err.Error(), "malformed secret placeholder") {
		t.Fatalf("secretNamesFromRequest() error = %v, expected malformed placeholder error", err)
	}
}
