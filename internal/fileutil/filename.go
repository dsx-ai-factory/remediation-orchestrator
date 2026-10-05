// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package fileutil holds small helpers for handling file names that arrive
// from outside the process.
package fileutil

import (
	"path"
	"strings"
	"unicode"
)

// SafeFilename reduces an untrusted file name, such as one supplied by a
// remote producer, to a bare base name fit for a Content-Disposition value, an
// archive entry or a download target. Path separators of either flavour are
// stripped down to the last element. A result that is empty, "." or "..", or
// that carries control characters, yields "" so the caller can substitute a
// fallback of its own rather than receive a repaired guess.
func SafeFilename(name string) string {
	base := strings.TrimSpace(path.Base(strings.ReplaceAll(name, `\`, "/")))
	if base == "" || base == "." || base == ".." || base == "/" {
		return ""
	}
	if strings.IndexFunc(base, unicode.IsControl) >= 0 {
		return ""
	}
	return base
}
