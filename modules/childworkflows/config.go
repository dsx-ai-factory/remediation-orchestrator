// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package childworkflows

// ModuleConfig is empty because the childworkflow module has no settings of its
// own. Every module declares one, which is how the module audit finds it.
type ModuleConfig struct{}

// Validate implements modules.ModuleConfig on the value type, as every module
// config does.
func (ModuleConfig) Validate() error { return nil }
