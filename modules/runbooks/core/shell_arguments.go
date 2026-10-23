// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package core

import (
	"regexp"
	"strings"
)

// ShellArgumentMode distinguishes persisted command payloads from new configured
// operator inputs. Omitting the mode retains historical command bytes.
type ShellArgumentMode int

const (
	HistoricalShellArguments ShellArgumentMode = iota
	LiteralShellArguments
)

var literalShellWordPattern = regexp.MustCompile(`^[a-zA-Z0-9_@%+=:,./-]+$`)

// LiteralShellWord renders one executable or argument for the command executor's
// shell interface. Shell programs must be supplied explicitly as sh -c arguments.
func LiteralShellWord(value string) string {
	if literalShellWordPattern.MatchString(value) {
		return value
	}
	return QuoteSSHArgument(value)
}

func shellArgument(value string, modes []ShellArgumentMode) string {
	if len(modes) > 0 && modes[0] == LiteralShellArguments {
		return LiteralShellWord(value)
	}
	return value
}

// QuoteSSHArgument quotes one argument for a remote shell command.
func QuoteSSHArgument(argument string) string {
	return "'" + strings.ReplaceAll(argument, "'", "'\"'\"'") + "'"
}
