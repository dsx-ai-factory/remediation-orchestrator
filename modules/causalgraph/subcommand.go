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

import (
	"encoding/json"
	"strings"
	"unicode"
)

func cacheSubcommand(t *CallTreeNode) (string, bool) {
	command, ok := rawCarrierCommand(t)
	if !ok {
		return "", false
	}
	subcommand := normalizeSubcommand(command)
	return subcommand, subcommand != ""
}

func promptSubcommand(t *CallTreeNode) (string, bool) {
	command, ok := rawCarrierCommand(t)
	if !ok {
		return "", false
	}
	command = strings.TrimSpace(command)
	if command == "" {
		return "", false
	}
	return truncStr(command, maxArgSnippetBytes), true
}

func isCommandCarrierFunction(functionName string) bool {
	switch functionName {
	case "ssh.bash", "ssh.execute", "command.execute":
		return true
	default:
		return false
	}
}

func rawCarrierCommand(t *CallTreeNode) (string, bool) {
	if t == nil || !isCommandCarrierFunction(t.FunctionName) {
		return "", false
	}
	args := extractRawArgs(t.CallEventData)
	if len(args) < 2 {
		return "", false
	}
	if command, ok := rawStringArg(args[1]); ok {
		return command, true
	}
	for _, arg := range args[2:] {
		if command, ok := rawStringArg(arg); ok {
			return command, true
		}
	}
	return "", false
}

func extractRawArgs(data json.RawMessage) []json.RawMessage {
	if len(data) == 0 {
		return nil
	}
	var envelope struct {
		Details struct {
			Args []json.RawMessage `json:"args"`
		} `json:"details"`
	}
	if json.Unmarshal(data, &envelope) != nil {
		return nil
	}
	return envelope.Details.Args
}

func rawStringArg(raw json.RawMessage) (string, bool) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, true
	}
	return "", false
}

func normalizeSubcommand(command string) string {
	fields := strings.FieldsFunc(strings.ToLower(command), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_' && r != '.'
	})
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		token := strings.Trim(field, "-_.")
		if token == "" || volatileCommandToken(token) {
			continue
		}
		out = append(out, token)
		if len(out) >= 12 {
			break
		}
	}
	return strings.Join(out, " ")
}

func volatileCommandToken(token string) bool {
	if len(token) > 64 {
		return true
	}
	if strings.Contains(token, "..") {
		return true
	}
	digits := 0
	for _, r := range token {
		if unicode.IsDigit(r) {
			digits++
		}
	}
	return digits == len(token) || (len(token) >= 8 && digits*2 >= len(token))
}
