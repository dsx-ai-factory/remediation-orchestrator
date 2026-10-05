// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package testenv

import (
	"bytes"
	"fmt"

	"github.com/BurntSushi/toml"
)

// deepMerge recursively merges src into dst. Values in src overwrite non-map values in dst.
// Returns an error if one value is a map and the other is not.
func deepMerge(dst, src any) (any, error) {
	if dst == nil {
		return src, nil
	}
	if src == nil {
		return dst, nil
	}
	md, dstIsMap := dst.(map[string]any)
	ms, srcIsMap := src.(map[string]any)
	if !dstIsMap && !srcIsMap {
		return src, nil
	}
	if !dstIsMap || !srcIsMap {
		return nil, fmt.Errorf("cannot merge non-map value into map")
	}
	for k, v := range ms {
		var err error
		md[k], err = deepMerge(md[k], v)
		if err != nil {
			return nil, err
		}
	}
	return md, nil
}

// generateModuleConfig generates a modules.Config from the module configs
func (env *Environment) generateModuleConfig() (string, error) {
	// ensure no overlap between simulators and module configs
	for moduleName := range env.Config.ModuleConfigs {
		if _, ok := env.Config.Simulators[moduleName]; ok {
			return "", fmt.Errorf("simulator name %s overlaps with module name. do not provide config for simulators", moduleName)
		}
	}

	// Use a map-based approach to allow overriding module configs
	// This properly merges configs instead of duplicating TOML sections
	configMap := make(map[string]any)

	// Parse the raw TOML config if provided
	if env.Config.RawTOMLConfig != "" {
		if _, err := toml.Decode(env.Config.RawTOMLConfig, &configMap); err != nil {
			return "", fmt.Errorf("failed to parse raw TOML config: %w", err)
		}
	} else {
		// Set defaults
		configMap["csp"] = "test"
		configMap["datacenter"] = "integration-test-dc"
	}
	for _, override := range env.Config.RawTOMLOverrides {
		var overrideMap map[string]any
		if _, err := toml.Decode(override, &overrideMap); err != nil {
			return "", fmt.Errorf("failed to parse TOML override: %w", err)
		}
		if _, err := deepMerge(configMap, overrideMap); err != nil {
			return "", fmt.Errorf("failed to merge TOML override: %w", err)
		}
	}

	// Ensure modules map exists
	modulesMap, ok := configMap["modules"].(map[string]any)
	if !ok {
		modulesMap = make(map[string]any)
		configMap["modules"] = modulesMap
	}

	// Process simulators - add/override module configs
	for name, simInstance := range env.Config.Simulators {

		moduleBasename, configSnippet, cleanup, err := simInstance.Start(env.ctx)
		if cleanup != nil {
			env.cleanups = append(env.cleanups, cleanup)
		}
		if err != nil {
			return "", fmt.Errorf("start simulator %s: %w", name, err)
		}

		if moduleBasename == "*" && configSnippet != "" {
			// special case where we want to deep merge multiple configs
			// like in the case where we have more than one simulator
			// contributing to a module config.
			// the config snippet contains full [modules.xxx] headers
			// and should be merged directly into configMap
			var snippetMap map[string]any
			if _, err := toml.Decode(configSnippet, &snippetMap); err != nil {
				return "", fmt.Errorf("failed to parse simulator config for %s: %w", name, err)
			}

			// Merge the snippet's modules into our modulesMap
			if snippetModules, ok := snippetMap["modules"].(map[string]any); ok {
				for modName, modConfig := range snippetModules {
					var err error
					modulesMap[modName], err = deepMerge(modulesMap[modName], modConfig)
					if err != nil {
						return "", err
					}
				}
			}
		} else if moduleBasename != "" {
			if configSnippet == "" {
				modulesMap[moduleBasename] = make(map[string]any)
			} else {
				// Parse the config snippet and merge into module
				var snippetMap map[string]any
				if _, err := toml.Decode(configSnippet, &snippetMap); err != nil {
					return "", fmt.Errorf("failed to parse simulator config for %s: %w", name, err)
				}
				modulesMap[moduleBasename] = snippetMap
			}
		} else if configSnippet != "" {
			// When moduleBasename is empty, the config snippet contains full [modules.xxx] headers
			// and should be merged directly into configMap
			var snippetMap map[string]any
			if _, err := toml.Decode(configSnippet, &snippetMap); err != nil {
				return "", fmt.Errorf("failed to parse simulator config for %s: %w", name, err)
			}
			// Merge the snippet's modules into our modulesMap
			if snippetModules, ok := snippetMap["modules"].(map[string]any); ok {
				for modName, modConfig := range snippetModules {
					modulesMap[modName] = modConfig
				}
			}
		}
	}

	// Apply module config overrides - these replace existing module sections
	for moduleName, moduleConfig := range env.Config.ModuleConfigs {
		if moduleConfig == "" {
			// Just enable the module with empty config (but don't overwrite if exists)
			if _, exists := modulesMap[moduleName]; !exists {
				modulesMap[moduleName] = make(map[string]any)
			}
		} else {
			// Parse the config and replace the module section entirely
			var moduleMap map[string]any
			if _, err := toml.Decode(moduleConfig, &moduleMap); err != nil {
				return "", fmt.Errorf("failed to parse module config for %s: %w", moduleName, err)
			}
			modulesMap[moduleName] = moduleMap
		}
	}

	// Apply additional module configs - these are appended to existing module configs
	for moduleName, additionalConfig := range env.Config.AdditionalModuleConfigs {
		if additionalConfig == "" {
			continue
		}
		// Parse the additional config
		var additionalMap map[string]any
		if _, err := toml.Decode(additionalConfig, &additionalMap); err != nil {
			return "", fmt.Errorf("failed to parse additional config for %s: %w", moduleName, err)
		}
		// Deep-merge with existing module config so nested keys (e.g. connections.test.*)
		// are merged rather than replaced.
		merged, err := deepMerge(modulesMap[moduleName], additionalMap)
		if err != nil {
			return "", fmt.Errorf("failed to merge additional config for %s: %w", moduleName, err)
		}
		modulesMap[moduleName] = merged
	}

	// Handle secrets section
	if len(env.Config.Secrets) > 0 {
		secretsMap := make(map[string]any)
		for secretName, secretValue := range env.Config.Secrets {
			secretsMap[secretName] = secretValue
		}
		// Merge with existing secrets if any
		if existing, ok := configMap["secrets"].(map[string]any); ok {
			for k, v := range secretsMap {
				existing[k] = v
			}
		} else {
			configMap["secrets"] = secretsMap
		}
	}

	// Serialize back to TOML
	var buf bytes.Buffer
	encoder := toml.NewEncoder(&buf)
	if err := encoder.Encode(configMap); err != nil {
		return "", fmt.Errorf("failed to encode config to TOML: %w", err)
	}

	return buf.String(), nil
}
