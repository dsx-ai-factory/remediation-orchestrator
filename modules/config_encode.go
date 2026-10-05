// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package modules

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/BurntSushi/toml"
)

// encodableConfig wraps a ModuleConfig and implements ModuleConfigEncoder.
type encodableConfig struct {
	ModuleConfig
}

func (e encodableConfig) EncodeTOML() (string, error) {
	return EncodeModuleConfigToTOML(e.ModuleConfig)
}

// AsEncodable returns a ModuleConfigEncoder for the given config.
// Any ModuleConfig can be encoded to TOML via enc.EncodeTOML().
func AsEncodable(c ModuleConfig) ModuleConfigEncoder {
	return encodableConfig{ModuleConfig: c}
}

// EncodeModuleConfigToTOML encodes a module config to a TOML string.
// Returns only the key-value body; use EncodeModuleConfigSectionToTOML to include the [modules.xxx] header.
func EncodeModuleConfigToTOML(v ModuleConfig) (string, error) {
	if v == nil {
		return "", fmt.Errorf("config value is nil")
	}
	var buf bytes.Buffer
	enc := toml.NewEncoder(&buf)
	enc.Indent = ""
	if err := enc.Encode(v); err != nil {
		return "", fmt.Errorf("encode config to TOML: %w", err)
	}
	return strings.TrimSpace(buf.String()), nil
}

// EncodeModuleConfigSectionToTOML encodes a module config to a TOML section
// suitable for inclusion in a full config file, e.g. [modules.<moduleName>]
// followed by the body and any sub-tables.
//
// The config is encoded nested under modules.<moduleName> rather than encoded
// standalone with a prepended header, so BurntSushi writes fully-qualified
// headers for sub-tables (e.g. [modules.ssh.teleport],
// [modules.ssh.client_options.default]). Prepending a header only labels the
// top-level table; its sub-tables would otherwise be written with root-relative
// headers like [teleport] and land outside the module when concatenated.
func EncodeModuleConfigSectionToTOML(moduleName string, v ModuleConfig) (string, error) {
	if v == nil {
		return "", fmt.Errorf("config value is nil")
	}
	wrapper := map[string]map[string]ModuleConfig{"modules": {moduleName: v}}
	var buf bytes.Buffer
	enc := toml.NewEncoder(&buf)
	enc.Indent = ""
	if err := enc.Encode(wrapper); err != nil {
		return "", fmt.Errorf("encode config section to TOML: %w", err)
	}
	out := strings.TrimSpace(buf.String())
	// Drop the bare parent "[modules]" header BurntSushi emits for the wrapper
	// map so sections concatenate without redefining the modules table. Match
	// only the full header line so "[modules.<name>]" is never truncated.
	if rest, ok := strings.CutPrefix(out, "[modules]\n"); ok {
		out = strings.TrimSpace(rest)
	}
	return out, nil
}
