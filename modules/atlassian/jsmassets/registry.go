// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package jsmassets

// moduleRegistry maps module names to module instances. When an Object is
// passed to a temporal activity, it will be serialized. The anonymous
// functions that we use as activity definitions aren't serializable.
// So, this mapping allows us to look up the module by name so that we
// can reattach the activity funcs.
var moduleRegistry = make(map[string]*module)
