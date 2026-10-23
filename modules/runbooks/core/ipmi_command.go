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
	"fmt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

// IPMIArguments constructs the standard authenticated command prefix; OEM arguments remain caller supplied.
func IPMIArguments(address, user string, args ...string) []string {
	return append([]string{"ipmitool", "-H", address, "-U", user, "-P", "$REDFISH_PASSWORD", "-L", "OPERATOR"}, args...)
}

func IPMICommand(nodeID, address, user, password string, args ...string) command.ExecuteCommandArgs {
	return command.ExecuteCommandArgs{NodeID: nodeID, Command: "sudo", Args: IPMIArguments(address, user, args...), Environment: map[string]string{"REDFISH_PASSWORD": password}}
}

func BMCUserQuery(nodeID, user string, shellMode ...ShellArgumentMode) command.ExecuteCommandArgs {
	return command.ExecuteCommandArgs{NodeID: nodeID, Command: fmt.Sprintf(`sudo ipmitool -L OPERATOR user list 1 | awk '{print $1 " " $2}' | grep %s | awk '{print $1}'`, shellArgument(user, shellMode)), Args: []string{}}
}

func BMCSetPassword(nodeID, id, password string, shellMode ...ShellArgumentMode) command.ExecuteCommandArgs {
	passwordArgument := "$REDFISH_PASSWORD"
	if len(shellMode) > 0 && shellMode[0] == LiteralShellArguments {
		passwordArgument = `"$REDFISH_PASSWORD"`
	}
	return command.ExecuteCommandArgs{NodeID: nodeID, Command: "sudo", Args: []string{"ipmitool", "-L", "OPERATOR", "user", "set", "password", shellArgument(id, shellMode), passwordArgument}, Environment: map[string]string{"REDFISH_PASSWORD": password}}
}

func BMCEnableUser(nodeID, id string, shellMode ...ShellArgumentMode) command.ExecuteCommandArgs {
	return command.ExecuteCommandArgs{NodeID: nodeID, Command: "sudo", Args: []string{"ipmitool", "-L", "OPERATOR", "user", "enable", shellArgument(id, shellMode)}}
}

// ConfiguredIPMICommand quotes operator values and preserves the password as one
// environment-expanded argument. Historical IPMICommand payloads stay unchanged.
func ConfiguredIPMICommand(nodeID, address, user, password string, args ...string) command.ExecuteCommandArgs {
	invocation := IPMICommand(nodeID, address, user, password, args...)
	for index, arg := range invocation.Args {
		invocation.Args[index] = LiteralShellWord(arg)
	}
	invocation.Args[6] = `"$REDFISH_PASSWORD"`
	return invocation
}
