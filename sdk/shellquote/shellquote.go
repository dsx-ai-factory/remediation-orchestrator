// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package shellquote

import "strings"

// Quote is value as one single-quoted shell word, so the shell reads it as
// literal data.
func Quote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

// Join is the shell text command.execute sends: the command, then each arg as
// one quoted word after a space. With args, the command's trailing blanks and
// newlines are dropped, so a newline at its end cannot turn the args into a
// command of their own. A command that takes args cannot end in a comment.
func Join(command string, args []string) string {
	if len(args) == 0 {
		return command
	}
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = Quote(arg)
	}
	return strings.TrimRight(command, " \t\n") + " " + strings.Join(quoted, " ")
}
