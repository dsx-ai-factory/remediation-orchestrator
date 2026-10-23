// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package causalgraph

import "strings"

func isAgentExecuteFunction(function string) bool {
	return function == "agent.execute"
}

func isAgentToolFunction(function string) bool {
	return strings.HasPrefix(function, "agent.tool.")
}

func isAgentChooseFunction(function string) bool {
	return function == "agent.tool.choose"
}
