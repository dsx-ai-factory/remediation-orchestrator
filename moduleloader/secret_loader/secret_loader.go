// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package secret_loader

import (
	"fmt"
	"regexp"
)

var (
	// {env:ENV_VAR}
	envPattern = regexp.MustCompile(`^\{env:([A-Z_][A-Z0-9_]*)\}$`)
	// {file:FILE_PATH}
	filePattern = regexp.MustCompile(`^\{file:([^\}]+)\}$`)
	// {tenantvault:SUBPATH:KEY}
	tenantVaultPattern = regexp.MustCompile(`^\{tenantvault:([^:]+):([^\}]+)\}$`)
)

func ResolveSecret(value string) (string, error) {
	// TODO: Uncomment this when we move the logic for replacement from config_toml.go to here
	// // Check for env pattern: {env:VAR_NAME}
	// if matches := envPattern.FindStringSubmatch(value); matches != nil {
	// 	envVar := matches[1]
	// 	envVal, ok := os.LookupEnv(envVar)
	// 	if !ok {
	// 		return nil, fmt.Errorf("environment variable %s is not set", envVar)
	// 	}
	// 	return NewStaticSecret(envVal), nil
	// }

	// // Check for file pattern: {file:FILE_PATH}
	// if matches := filePattern.FindStringSubmatch(value); matches != nil {
	// 	filePath := matches[1]
	// 	content, err := os.ReadFile(filePath)
	// 	if err != nil {
	// 		return nil, fmt.Errorf("failed to read file %s: %w", filePath, err)
	// 	}
	// 	return NewStaticSecret(strings.TrimSpace(string(content))), nil
	// }

	// Check for tenantvault pattern: {tenantvault:SUBPATH:KEY}
	if matches := tenantVaultPattern.FindStringSubmatch(value); matches != nil {
		subpath := matches[1]
		key := matches[2]
		if subpath == "" || key == "" {
			return "", fmt.Errorf("invalid tenantvault pattern: subpath and key cannot be empty")
		}

		// TODO: Implement tenantvault actual get logic
		return "", fmt.Errorf("tenantvault pattern not implemented")
	}

	// Return the original value as a string
	return value, nil
}
