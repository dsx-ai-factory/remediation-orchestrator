// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package childworkflows

// ModuleConfig is empty because the childworkflow module has no settings of its
// own. Every module declares one, which is how the module audit finds it.
type ModuleConfig struct{}

// Validate implements modules.ModuleConfig on the value type, as every module
// config does.
func (ModuleConfig) Validate() error { return nil }

// AutoLoad builds childworkflow on every tenant: it has no settings, so no
// table would turn it on.
func (ModuleConfig) AutoLoad() bool { return true }
