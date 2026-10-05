// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptbundle

import (
	"context"
	"fmt"
	"slices"
)

// PreserveOmitted retains visible names absent from an already validated upload.
// Revalidating the combined set keeps its identity and dependency closure aligned
// with the scripts that activation will expose.
func PreserveOmitted(ctx context.Context, upload *Bundle, current []CurrentScript) (*Bundle, error) {
	payload := upload.Payload
	payload.Files = slices.Clone(payload.Files)
	supplied := make(map[string]struct{}, len(upload.Scripts))
	for _, script := range upload.Scripts {
		supplied[script.Name] = struct{}{}
	}
	for _, script := range current {
		if _, exists := supplied[script.Name]; exists {
			continue
		}
		// Validate before forming a path, which would otherwise flatten legacy names.
		if err := validateLogicalName(script.Name); err != nil {
			return nil, fmt.Errorf("cannot retain script %q: %w", script.Name, err)
		}
		payload.Files = append(payload.Files, ScriptBundleFile{
			Path: payload.Manifest.Scripts.Root + "/" + script.Name, Content: script.Content,
		})
	}
	return Validate(ctx, payload)
}
