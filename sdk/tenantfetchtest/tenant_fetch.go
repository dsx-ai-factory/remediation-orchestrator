// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package tenantfetchtest guards embedded browser requests against losing tenant context.
package tenantfetchtest

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// AssertFS checks templates which are not covered by the JavaScript linter.
func AssertFS(t *testing.T, sources fs.FS) {
	t.Helper()
	err := fs.WalkDir(sources, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		source, err := fs.ReadFile(sources, path)
		if err != nil {
			return err
		}
		AssertSource(t, path, string(source))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// AssertSource checks generated handlers as well as embedded templates.
// This conservative text guard also flags examples in comments and strings;
// it is not a JavaScript parser and cannot detect arbitrary aliases.
func AssertSource(t *testing.T, name, source string) {
	t.Helper()
	for _, line := range rawFetchLines(source) {
		t.Errorf("%s:%d uses raw fetch; use window.maestro.fetch to retain tenant context", name, line)
	}
}

func rawFetchLines(source string) []int {
	fetchCall := regexp.MustCompile(`\bfetch[[:space:]]*\(`)
	tenantPrefix := regexp.MustCompile(`(?:^|[^[:alnum:]_.$])(?:window[[:space:]]*\.[[:space:]]*)?maestro[[:space:]]*\.[[:space:]]*$`)
	var lines []int
	for _, location := range fetchCall.FindAllStringIndex(source, -1) {
		if !tenantPrefix.MatchString(source[:location[0]]) {
			lines = append(lines, strings.Count(source[:location[0]], "\n")+1)
		}
	}
	return lines
}
