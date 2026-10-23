// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package causalgraph

import "unicode/utf8"

func truncStr(s string, max int) string {
	if len(s) <= max {
		return s
	}
	const ellipsis = "..."
	cut := max - len(ellipsis)
	if cut < 0 {
		cut = 0
	}
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + ellipsis
}

func truncMiddleStr(s string, max int) string {
	if len(s) <= max {
		return s
	}
	const omission = "\n... omitted ...\n"
	if max <= len(omission) {
		return truncStr(s, max)
	}
	keep := max - len(omission)
	head := keep / 2
	tail := keep - head
	for head > 0 && !utf8.RuneStart(s[head]) {
		head--
	}
	startTail := len(s) - tail
	for startTail < len(s) && !utf8.RuneStart(s[startTail]) {
		startTail++
	}
	return s[:head] + omission + s[startTail:]
}
