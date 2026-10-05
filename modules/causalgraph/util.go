// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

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
