// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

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
