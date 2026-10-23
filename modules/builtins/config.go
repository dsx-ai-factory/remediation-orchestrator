// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package builtins

// ModuleConfig is empty because the builtins module has no settings of its own.
// Every module declares one, which is how the module audit finds it.
// BuiltinModuleConfig carries the cluster ID getter the loader wires in,
// which is not a tenant setting.
type ModuleConfig struct{}

// Validate implements modules.ModuleConfig on the value type, as every module
// config does.
func (ModuleConfig) Validate() error { return nil }
