// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package theme

import "context"

// ColorScheme represents the user's selected color scheme.
type ColorScheme string

const (
	ColorSchemeAuto         ColorScheme = "auto"
	ColorSchemeLight        ColorScheme = "light"
	ColorSchemeDark         ColorScheme = "dark"
	ColorSchemeHighContrast ColorScheme = "high-contrast"
)

type contextKey struct{}

// ThemeContext holds theme preferences from the request.
type ThemeContext struct {
	ColorScheme ColorScheme
}

// IsDark returns true when the resolved theme should use dark mode styling.
func (tc *ThemeContext) IsDark() bool {
	return tc.ColorScheme == ColorSchemeDark
}

// NveThemeAttr returns the value for the nve-theme HTML attribute.
func (tc *ThemeContext) NveThemeAttr() string {
	switch tc.ColorScheme {
	case ColorSchemeHighContrast:
		return "high-contrast nvidia-sans"
	case ColorSchemeDark:
		return "dark nvidia-sans"
	default:
		return "light nvidia-sans"
	}
}

// NewContext returns a new context with the given ThemeContext injected.
func NewContext(parent context.Context, theme *ThemeContext) context.Context {
	return context.WithValue(parent, contextKey{}, theme)
}

// FromContext retrieves the ThemeContext from the context, if present.
func FromContext(ctx context.Context) *ThemeContext {
	val := ctx.Value(contextKey{})
	if val == nil {
		return nil
	}
	return val.(*ThemeContext)
}
